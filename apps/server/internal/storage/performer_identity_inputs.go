package storage

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// performerIdentityInputParts are what the identity check and the backfill read about a library's
// performers, each a query of one text column per row. The backfill's
// dry run fingerprints them, and an apply runs only while they are unchanged.
var performerIdentityInputParts = []struct{ name, query string }{
	{"performers", `SELECT concat_ws('|', id, name, match_key) FROM catalog_entities WHERE library_id = ? AND kind = 'performer'`},
	{"provider IDs", `SELECT concat_ws('|', alias.namespace, alias.external_id, alias.entity_id) FROM catalog_entity_aliases alias
		JOIN catalog_entities entity ON entity.id = alias.entity_id
		WHERE entity.library_id = ? AND entity.kind = 'performer'`},
	{"claims", `SELECT concat_ws('|', claim.id, claim.entity_id, claim.field_name, claim.provider, claim.value_json,
			CASE WHEN claim.field_name = 'external_alias' OR claim.evidence_json LIKE '%mergedIntoId%' THEN claim.evidence_json END)
		FROM relational_metadata_claims claim JOIN catalog_entities entity ON entity.id = claim.entity_id
		WHERE entity.library_id = ? AND entity.kind = 'performer' AND (claim.field_name IN
			('name','aliases','urls','gender','birth_date','country','disambiguation','external_alias')
			OR claim.evidence_json LIKE '%mergedIntoId%')`},
	{"overrides", `SELECT concat_ws('|', override.id, override.entity_id, override.field_name, override.value_json, override.active_key)
		FROM metadata_overrides override JOIN catalog_entities entity ON entity.id = override.entity_id
		WHERE entity.library_id = ? AND entity.kind = 'performer' AND override.active_key = 'active'`},
	{"scene links", `SELECT concat_ws('|', link.scene_id, link.entity_id) FROM scene_entity_relationships link
		JOIN catalog_entities entity ON entity.id = link.entity_id WHERE entity.library_id = ? AND entity.kind = 'performer'`},
	{"merges", `SELECT concat_ws('|', id, destination_id, source_id, reversed_at) FROM catalog_entity_merge_events
		WHERE library_id = ? AND kind = 'performer'`},
	{"decisions", `SELECT concat_ws('|', id, entity_id, external_id, review_status) FROM metadata_provider_match_candidates
		WHERE library_id = ? AND entity_kind = 'performer' AND review_status <> 'pending'`},
	// Splits and their unsplits.
	{"splits", `SELECT concat_ws('|', id, entity_id, new_entity_id, reversed_at) FROM catalog_entity_split_events
		WHERE library_id = ?`},
}

// PerformerIdentityInputs fingerprints what the identity check reads about a library's performers:
// one "name=rows:digest" part per input, the digest an order-free sum of the rows' hashes. Two
// equal fingerprints mean the inputs did not change between them.
func (database *Database) PerformerIdentityInputs(ctx context.Context, libraryID string) (string, error) {
	return database.performerIdentityInputs(ctx, database.sql, libraryID)
}

// performerIdentityRowQueryer reads one row, from the pool or in a transaction.
type performerIdentityRowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// performerIdentityInputs is PerformerIdentityInputs read through query: an apply reads it in its
// first transaction, holding the library's identity lock, right before it changes anything.
func (database *Database) performerIdentityInputs(ctx context.Context, query performerIdentityRowQueryer, libraryID string) (string, error) {
	return database.performerIdentityInputDigest(ctx, query, libraryID, performerIdentityInputParts)
}

func (database *Database) performerIdentityInputDigest(ctx context.Context, query performerIdentityRowQueryer, libraryID string,
	inputParts []struct{ name, query string }) (string, error) {
	parts := []string{}
	for _, part := range inputParts {
		digest, err := database.performerIdentityInputPartDigest(ctx, query, part.name, part.query, libraryID)
		if err != nil {
			return "", err
		}
		parts = append(parts, digest)
	}
	return strings.Join(parts, ";"), nil
}

func (database *Database) performerIdentityInputPartDigest(ctx context.Context, query performerIdentityRowQueryer,
	name, statement string, args ...any) (string, error) {
	var rows int64
	var digest string
	if err := query.QueryRowContext(ctx, database.bind(`SELECT COUNT(*), COALESCE(SUM(hashtextextended(row, 0)), 0)::text
		FROM (`+statement+`) input(row)`), args...).Scan(&rows, &digest); err != nil {
		return "", fmt.Errorf("fingerprint performer identity %s: %w", name, err)
	}
	return fmt.Sprintf("%s=%d:%s", name, rows, digest), nil
}

// ChangedPerformerIdentityInputs names the inputs that differ between two fingerprints.
func ChangedPerformerIdentityInputs(earlier, later string) []string {
	before := map[string]string{}
	for _, part := range strings.Split(earlier, ";") {
		name, value, _ := strings.Cut(part, "=")
		before[name] = value
	}
	changed := []string{}
	for _, part := range strings.Split(later, ";") {
		name, value, _ := strings.Cut(part, "=")
		if before[name] != value {
			changed = append(changed, name)
		}
		delete(before, name)
	}
	for name := range before {
		changed = append(changed, name)
	}
	slices.Sort(changed)
	return changed
}
