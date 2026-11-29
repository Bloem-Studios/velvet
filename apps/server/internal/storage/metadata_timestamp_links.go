package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type timestampTradeSceneLinks struct {
	URLs      []string `json:"urls"`
	Galleries []struct {
		MD5s []string `json:"md5s"`
	} `json:"galleries"`
	Movies []struct {
		ExternalID, Title, Description, ReleaseDate string
		SceneIndex                                  *int64   `json:"sceneIndex"`
		URLs                                        []string `json:"urls"`
	} `json:"movies"`
	Funscripts []struct {
		MD5 string `json:"md5"`
	} `json:"funscripts"`
}

func (database *Database) applyTimestampTradeSceneLinksTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	libraryID, sceneID string, values []ProviderMetadataClaim, now time.Time) error {
	if provider.claimAdapter() != metadataClaimsTimestampTrade {
		return nil
	}
	var encoded json.RawMessage
	var observedAt time.Time
	var evidence json.RawMessage
	hasURLClaim := false
	for _, value := range values {
		if value.Field == "urls" {
			hasURLClaim = true
		}
		if value.Field != "marker_set" {
			continue
		}
		encoded, observedAt, evidence = value.ValueJSON, value.ObservedAt, value.EvidenceJSON
	}
	if len(encoded) == 0 {
		return nil
	}
	var links timestampTradeSceneLinks
	if err := json.Unmarshal(encoded, &links); err != nil {
		return nil
	}
	if err := database.linkTimestampTradeGalleriesTx(ctx, tx, libraryID, sceneID, links, now); err != nil {
		return err
	}
	linkedGroup, err := database.linkTimestampTradeMoviesTx(ctx, tx, provider, libraryID, sceneID, links, now)
	if err != nil {
		return err
	}
	if linkedGroup {
		if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.groups", json.RawMessage(`{"operation":"scene_membership"}`)); err != nil {
			return err
		}
	}
	bound, err := database.bindTimestampTradeFunscriptsTx(ctx, tx, libraryID, sceneID, links, now)
	if err != nil {
		return err
	}
	if bound {
		if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.timed_action", json.RawMessage(`{"operation":"bind"}`)); err != nil {
			return err
		}
	}
	if hasURLClaim || len(links.URLs) == 0 {
		return nil
	}
	return database.insertTimestampTradeURLClaimTx(ctx, tx, provider, sceneID, links.URLs, evidence, observedAt, now)
}

func (database *Database) linkTimestampTradeGalleriesTx(ctx context.Context, tx *sql.Tx, libraryID, sceneID string,
	links timestampTradeSceneLinks, now time.Time) error {
	seen := map[string]struct{}{}
	linked := 0
	for _, gallery := range links.Galleries {
		for _, digest := range gallery.MD5s {
			if linked >= 40 {
				return nil
			}
			normalized, ok := timestampTradeMD5(digest)
			if !ok {
				continue
			}
			if _, duplicate := seen[normalized]; duplicate {
				continue
			}
			seen[normalized] = struct{}{}
			rows, err := tx.QueryContext(ctx, database.bind(`SELECT DISTINCT g.id FROM media_fingerprints mf
				JOIN catalog_images i ON i.blob_id=mf.blob_id AND i.library_id=?
				JOIN gallery_items gi ON gi.image_id=i.id
				JOIN catalog_galleries g ON g.id=gi.gallery_id AND g.library_id=?
				WHERE mf.algorithm=? AND mf.algorithm_version=? AND mf.fingerprint_value=?
				ORDER BY g.id LIMIT 20`), libraryID, libraryID, FingerprintMD5, FingerprintMD5Version, normalized)
			if err != nil {
				return fmt.Errorf("match timestamp trade gallery hash: %w", err)
			}
			galleryIDs := []string{}
			for rows.Next() {
				var galleryID string
				if err := rows.Scan(&galleryID); err != nil {
					_ = rows.Close()
					return fmt.Errorf("scan timestamp trade gallery hash: %w", err)
				}
				galleryIDs = append(galleryIDs, galleryID)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return fmt.Errorf("iterate timestamp trade gallery hash: %w", err)
			}
			if err := rows.Close(); err != nil {
				return fmt.Errorf("close timestamp trade gallery hash: %w", err)
			}
			for _, galleryID := range galleryIDs {
				if linked >= 40 {
					return nil
				}
				var existing int
				if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM catalog_gallery_scenes
					WHERE gallery_id=? AND scene_id=?`), galleryID, sceneID).Scan(&existing); err != nil {
					return fmt.Errorf("check timestamp trade gallery scene: %w", err)
				}
				if existing > 0 {
					continue
				}
				if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO catalog_gallery_scenes
					(gallery_id,scene_id,created_at) VALUES (?,?,?)`), galleryID, sceneID, formatTime(now)); err != nil {
					return fmt.Errorf("link timestamp trade gallery scene: %w", err)
				}
				linked++
			}
		}
	}
	return nil
}

func (database *Database) linkTimestampTradeMoviesTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	libraryID, sceneID string, links timestampTradeSceneLinks, now time.Time) (bool, error) {
	linked := false
	seen := map[string]struct{}{}
	for _, movie := range links.Movies {
		externalID := strings.TrimSpace(movie.ExternalID)
		title := strings.TrimSpace(movie.Title)
		if externalID == "" || len(externalID) > 191 || title == "" || len(title) > 240 {
			continue
		}
		if _, duplicate := seen[externalID]; duplicate {
			continue
		}
		seen[externalID] = struct{}{}
		namespace := provider.Key + ":movie"
		if len(namespace) > 120 {
			continue
		}
		var groupID, kind string
		err := tx.QueryRowContext(ctx, database.bind(`SELECT e.id,e.kind FROM catalog_entities e
			JOIN catalog_entity_aliases a ON a.entity_id=e.id AND a.library_id=e.library_id
			WHERE e.library_id=? AND a.namespace=? AND a.external_id=?`), libraryID, namespace, externalID).
			Scan(&groupID, &kind)
		if errors.Is(err, sql.ErrNoRows) {
			description := strings.TrimSpace(movie.Description)
			if len(description) > 16_384 {
				description = description[:16_384]
			}
			created, createErr := database.createCatalogEntityTx(ctx, tx, CreateCatalogEntityParams{
				LibraryID: libraryID, Kind: CatalogEntityGroup, Name: title, Description: description,
				Aliases: []CreateCatalogEntityAliasParams{{Namespace: namespace, ExternalID: externalID}},
				Claims:  timestampTradeMovieClaims(provider, movie, now),
			})
			if createErr != nil {
				return false, createErr
			}
			groupID = created.ID
		} else if err != nil {
			return false, fmt.Errorf("find timestamp trade movie: %w", err)
		} else if kind != string(CatalogEntityGroup) {
			continue
		}
		var member string
		err = tx.QueryRowContext(ctx, database.bind(`SELECT scene_id FROM group_scene_memberships
			WHERE group_id=? AND scene_id=?`), groupID, sceneID).Scan(&member)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("check timestamp trade movie membership: %w", err)
		}
		position, err := timestampTradeMoviePositionTx(ctx, tx, database, groupID, movie.SceneIndex)
		if err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO group_scene_memberships
			(group_id,scene_id,position) VALUES (?,?,?)`), groupID, sceneID, position); err != nil {
			return false, fmt.Errorf("attach timestamp trade movie: %w", err)
		}
		linked = true
	}
	return linked, nil
}

func timestampTradeMoviePositionTx(ctx context.Context, tx *sql.Tx, database *Database, groupID string,
	sceneIndex *int64) (int64, error) {
	if sceneIndex != nil && *sceneIndex >= 0 && *sceneIndex <= 100000 {
		var occupant string
		err := tx.QueryRowContext(ctx, database.bind(`SELECT scene_id FROM group_scene_memberships
			WHERE group_id=? AND position=?`), groupID, *sceneIndex).Scan(&occupant)
		if errors.Is(err, sql.ErrNoRows) {
			return *sceneIndex, nil
		}
		if err != nil {
			return 0, fmt.Errorf("check timestamp trade movie position: %w", err)
		}
	}
	var position int64
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COALESCE(MAX(position),-1)+1
		FROM group_scene_memberships WHERE group_id=?`), groupID).Scan(&position); err != nil {
		return 0, fmt.Errorf("resolve timestamp trade movie position: %w", err)
	}
	return position, nil
}

func timestampTradeMovieClaims(provider MetadataProvider, movie struct {
	ExternalID, Title, Description, ReleaseDate string
	SceneIndex                                  *int64   `json:"sceneIndex"`
	URLs                                        []string `json:"urls"`
}, now time.Time) []CreateMetadataClaimParams {
	evidence := json.RawMessage(`{"adapter":"timestamp_trade","pullOnly":true,"submittedLocalData":false}`)
	claims := []CreateMetadataClaimParams{}
	urls := make([]map[string]string, 0, len(movie.URLs))
	for _, value := range movie.URLs {
		value = strings.TrimSpace(value)
		if !validSceneURL(value) || len(urls) >= 20 {
			continue
		}
		duplicate := false
		for _, existing := range urls {
			if existing["url"] == value {
				duplicate = true
				break
			}
		}
		if !duplicate {
			urls = append(urls, map[string]string{"url": value})
		}
	}
	if len(urls) > 0 {
		encoded, err := json.Marshal(urls)
		if err == nil {
			claims = append(claims, CreateMetadataClaimParams{Field: "urls", Provider: provider.Key,
				ProviderVersion: provider.Version, ValueJSON: encoded, EvidenceJSON: evidence, Confidence: 1,
				Authority: 50, ObservedAt: now})
		}
	}
	release := strings.TrimSpace(movie.ReleaseDate)
	if _, err := time.Parse("2006-01-02", release); err == nil {
		encoded, marshalErr := json.Marshal(release)
		if marshalErr == nil {
			claims = append(claims, CreateMetadataClaimParams{Field: "release_date", Provider: provider.Key,
				ProviderVersion: provider.Version, ValueJSON: encoded, EvidenceJSON: evidence, Confidence: 1,
				Authority: 50, ObservedAt: now})
		}
	}
	return claims
}

func (database *Database) bindTimestampTradeFunscriptsTx(ctx context.Context, tx *sql.Tx, libraryID, sceneID string,
	links timestampTradeSceneLinks, now time.Time) (bool, error) {
	var existing int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM media_timed_action_bindings b
		JOIN renditions r ON r.id=b.rendition_id
		JOIN presentations p ON p.id=r.presentation_id
		JOIN editions e ON e.id=p.edition_id
		WHERE e.scene_id=?`), sceneID).Scan(&existing); err != nil {
		return false, fmt.Errorf("count scene timed actions: %w", err)
	}
	if existing > 0 {
		return false, nil
	}
	var renditionID string
	err := tx.QueryRowContext(ctx, database.bind(`SELECT r.id FROM renditions r
		JOIN presentations p ON p.id=r.presentation_id
		JOIN editions e ON e.id=p.edition_id
		WHERE e.scene_id=? ORDER BY e.position,p.position,r.position,r.id LIMIT 1`), sceneID).Scan(&renditionID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find scene rendition for timestamp trade funscript: %w", err)
	}
	bound := false
	seen := map[string]struct{}{}
	for _, script := range links.Funscripts {
		digest, ok := timestampTradeMD5(script.MD5)
		if !ok {
			continue
		}
		if _, duplicate := seen[digest]; duplicate {
			continue
		}
		seen[digest] = struct{}{}
		rows, err := tx.QueryContext(ctx, database.bind(`SELECT taa.id,tal.axis FROM media_fingerprints mf
			JOIN timed_action_assets taa ON taa.blob_id=mf.blob_id AND taa.parse_status='playable'
			JOIN timed_action_locations tal ON tal.asset_id=taa.id AND tal.library_id=? AND tal.available=?
			WHERE mf.algorithm=? AND mf.algorithm_version=? AND mf.fingerprint_value=?
			ORDER BY tal.axis,taa.id LIMIT 8`), libraryID, true, FingerprintMD5, FingerprintMD5Version, digest)
		if err != nil {
			return false, fmt.Errorf("match timestamp trade funscript hash: %w", err)
		}
		type match struct{ assetID, axis string }
		matches := []match{}
		for rows.Next() {
			var item match
			if err := rows.Scan(&item.assetID, &item.axis); err != nil {
				_ = rows.Close()
				return false, fmt.Errorf("scan timestamp trade funscript hash: %w", err)
			}
			matches = append(matches, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return false, fmt.Errorf("iterate timestamp trade funscript hash: %w", err)
		}
		if err := rows.Close(); err != nil {
			return false, fmt.Errorf("close timestamp trade funscript hash: %w", err)
		}
		for _, item := range matches {
			if !validTimedActionAxis(item.axis) {
				continue
			}
			var occupant string
			err := tx.QueryRowContext(ctx, database.bind(`SELECT asset_id FROM media_timed_action_bindings
				WHERE rendition_id=? AND axis=?`), renditionID, item.axis).Scan(&occupant)
			if err == nil {
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return false, fmt.Errorf("check timestamp trade funscript binding: %w", err)
			}
			if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO media_timed_action_bindings
				(rendition_id,asset_id,axis,binding_offset_ms,association_method,confidence,enabled,created_at,updated_at)
				VALUES (?,?,?,?,?,?,?,?,?)`), renditionID, item.assetID, item.axis, 0, "timestamp-trade", 1.0, true,
				formatTime(now), formatTime(now)); err != nil {
				return false, fmt.Errorf("bind timestamp trade funscript: %w", err)
			}
			bound = true
		}
	}
	return bound, nil
}

func (database *Database) insertTimestampTradeURLClaimTx(ctx context.Context, tx *sql.Tx, provider MetadataProvider,
	sceneID string, urls []string, evidence json.RawMessage, observedAt, now time.Time) error {
	cleaned := make([]map[string]string, 0, len(urls))
	for _, value := range urls {
		value = strings.TrimSpace(value)
		if !validSceneURL(value) || len(cleaned) >= 50 {
			continue
		}
		duplicate := false
		for _, existing := range cleaned {
			if existing["url"] == value {
				duplicate = true
				break
			}
		}
		if !duplicate {
			cleaned = append(cleaned, map[string]string{"url": value})
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return nil
	}
	if len(evidence) == 0 || !json.Valid(evidence) {
		evidence = json.RawMessage(`{"adapter":"timestamp_trade","pullOnly":true,"submittedLocalData":false}`)
	}
	if observedAt.IsZero() {
		observedAt = now
	}
	claim := ProviderMetadataClaim{Field: "urls", ValueJSON: encoded, EvidenceJSON: evidence, Confidence: 1,
		Authority: 50, ObservedAt: observedAt}
	if !validProviderClaim(claim) {
		return nil
	}
	id, err := newUUIDv7()
	if err != nil {
		return err
	}
	digest := sha256.New()
	_, _ = digest.Write(claim.ValueJSON)
	_, _ = digest.Write([]byte{0})
	_, _ = digest.Write(claim.EvidenceJSON)
	sum := fmt.Sprintf("%x", digest.Sum(nil))
	statement := `INSERT INTO scene_provider_metadata_claims
		(id, scene_id, provider_id, field_name, value_json, evidence_json, evidence_digest,
		confidence, authority, observed_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (scene_id,provider_id,field_name,evidence_digest) DO UPDATE SET
		confidence=excluded.confidence,authority=excluded.authority,observed_at=excluded.observed_at
		WHERE ` + newerObservationSQL("excluded.observed_at", "scene_provider_metadata_claims.observed_at")
	if _, err := tx.ExecContext(ctx, database.bind(statement), id, sceneID, provider.ID, claim.Field,
		string(claim.ValueJSON), string(claim.EvidenceJSON), sum, claim.Confidence, claim.Authority,
		formatTime(claim.ObservedAt), formatTime(now)); err != nil {
		return fmt.Errorf("store timestamp trade scene urls: %w", err)
	}
	return nil
}

func timestampTradeMD5(value string) (string, bool) {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) != 32 {
		return "", false
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", false
	}
	return value, true
}
