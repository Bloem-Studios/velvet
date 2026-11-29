package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// IdentityURLExternalID returns the provider ID raw names under pattern, an
// https URL ending in /{id}: the unescaped final path segment. Hosts match
// with or without "www."; the path prefix matches case-insensitively. Wiki
// page names treat spaces and underscores alike, so spaces become "_".
func IdentityURLExternalID(pattern, raw string) (string, bool) {
	prefix, ok := strings.CutSuffix(pattern, "{id}")
	if !ok {
		return "", false
	}
	base, err := url.Parse(prefix)
	if err != nil {
		return "", false
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.User != nil || !strings.EqualFold(parsed.Scheme, "https") ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	host, want := strings.ToLower(parsed.Hostname()), strings.ToLower(base.Hostname())
	if host != want && "www."+host != want && host != "www."+want {
		return "", false
	}
	path, basePath := strings.TrimSuffix(parsed.EscapedPath(), "/"), base.EscapedPath()
	if len(path) <= len(basePath) || !strings.EqualFold(path[:len(basePath)], basePath) {
		return "", false
	}
	rest := path[len(basePath):]
	if strings.Contains(rest, "/") {
		return "", false
	}
	id, err := url.PathUnescape(rest)
	id = strings.ReplaceAll(strings.TrimSpace(id), " ", "_")
	if err != nil || id == "" || len(id) > 180 || strings.Contains(id, "/") || strings.Contains(id, "..") {
		return "", false
	}
	return id, true
}

// LinkMetadataIdentityAlias records externalID as the performer's alias in
// the provider's namespace. It adds nothing when the operator rejected that
// match, the performer already has an alias there, or another entity owns
// the ID, and reports whether it added the alias.
func (database *Database) LinkMetadataIdentityAlias(ctx context.Context, providerID, entityID, externalID string) (bool, error) {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin identity alias: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	added, err := database.linkMetadataIdentityAliasTx(ctx, tx, providerID, entityID, externalID)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit identity alias: %w", err)
	}
	return added, nil
}

func (database *Database) linkMetadataIdentityAliasTx(ctx context.Context, tx *sql.Tx, providerID, entityID, externalID string) (bool, error) {
	if strings.TrimSpace(externalID) == "" || len(externalID) > 191 {
		return false, nil
	}
	var libraryID, namespace string
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT library_id,provider_key FROM metadata_providers WHERE id=?`),
		providerID).Scan(&libraryID, &namespace); errors.Is(err, sql.ErrNoRows) {
		return false, ErrMetadataProviderInvalid
	} else if err != nil {
		return false, fmt.Errorf("find identity alias provider: %w", err)
	}
	var status string
	err := tx.QueryRowContext(ctx, database.bind(`SELECT review_status FROM metadata_provider_match_candidates
		WHERE provider_id=? AND entity_id=? AND external_id=?`+database.metadataMatchWriteLock()),
		providerID, entityID, externalID).Scan(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read identity alias decision: %w", err)
	}
	if err == nil && (status == MetadataMatchUnmatched || status == MetadataMatchKeepSeparate) {
		return false, nil
	}
	var exists int
	err = tx.QueryRowContext(ctx, database.bind(`SELECT 1 FROM catalog_entities e WHERE e.id=? AND e.library_id=? AND e.kind=?
		AND NOT EXISTS (SELECT 1 FROM catalog_entity_aliases a WHERE a.entity_id=e.id AND a.namespace=?)`),
		entityID, libraryID, CatalogEntityPerformer, namespace).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("check identity alias performer: %w", err)
	}
	result, err := tx.ExecContext(ctx, database.bind(metadataAliasInsertStatement("catalog_entity_aliases",
		"library_id,namespace,external_id,entity_id,created_at")), libraryID, namespace, externalID, entityID,
		formatTime(time.Now().UTC()))
	if err != nil {
		return false, fmt.Errorf("insert identity alias: %w", err)
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

// backfillMetadataIdentityAliasesTx links every performer in the provider's
// library whose stored urls claims match one of patterns.
func (database *Database) backfillMetadataIdentityAliasesTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	patterns []string) error {
	if len(patterns) == 0 {
		return nil
	}
	conditions, arguments := []string{}, []any{provider.LibraryID, CatalogEntityPerformer}
	for _, pattern := range patterns {
		parsed, err := url.Parse(strings.TrimSuffix(pattern, "{id}"))
		if err != nil || parsed.Hostname() == "" {
			return ErrMetadataProviderInvalid
		}
		conditions = append(conditions, "c.value_json LIKE ?")
		arguments = append(arguments, "%"+strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")+"%")
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT c.entity_id,c.value_json FROM relational_metadata_claims c
		JOIN catalog_entities e ON e.id=c.entity_id WHERE e.library_id=? AND e.kind=? AND c.field_name='urls'
		AND (`+strings.Join(conditions, " OR ")+`) ORDER BY c.entity_id,c.observed_at DESC`), arguments...)
	if err != nil {
		return fmt.Errorf("list identity URL claims: %w", err)
	}
	links := map[string]string{}
	order := []string{}
	for rows.Next() {
		var entityID, encoded string
		if err := rows.Scan(&entityID, &encoded); err != nil {
			rows.Close()
			return fmt.Errorf("scan identity URL claim: %w", err)
		}
		if _, linked := links[entityID]; linked {
			continue
		}
		var values []struct {
			URL string `json:"url"`
		}
		if json.Unmarshal([]byte(encoded), &values) != nil {
			continue
		}
		for _, value := range values {
			if id, ok := firstIdentityID(patterns, value.URL); ok {
				links[entityID] = id
				order = append(order, entityID)
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate identity URL claims: %w", err)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, entityID := range order {
		if _, err := database.linkMetadataIdentityAliasTx(ctx, tx, provider.ID, entityID, links[entityID]); err != nil {
			return err
		}
	}
	return nil
}

// firstIdentityID returns the ID the first matching pattern reads from raw.
func firstIdentityID(patterns []string, raw string) (string, bool) {
	for _, pattern := range patterns {
		if id, ok := IdentityURLExternalID(pattern, raw); ok {
			return id, true
		}
	}
	return "", false
}
