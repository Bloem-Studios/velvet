package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

type performerCastCredit struct {
	ID, Namespace, Name string
	Aliases             json.RawMessage
}

type performerCastObservation struct {
	providerID, providerKey, claimID, observedAt string
	credits                                      []performerCastCredit
	valid                                        bool
}

func decodePerformerCast(providerID, providerKey, claimID, value string) performerCastObservation {
	observation := performerCastObservation{providerID: providerID, providerKey: providerKey, claimID: claimID}
	var cast []struct {
		Performer performerCastCredit
	}
	if json.Unmarshal([]byte(value), &cast) != nil || cast == nil {
		return observation
	}
	observation.valid = true
	for _, credit := range cast {
		if credit.Performer.Namespace == "" {
			credit.Performer.Namespace = providerKey
		}
		observation.credits = append(observation.credits, credit.Performer)
	}
	return observation
}

func (observation performerCastObservation) matchesNamespace(namespace string) bool {
	return PerformerIDProvider(observation.providerKey) == PerformerIDProvider(namespace) ||
		namespace == observation.providerKey+":person"
}

func (observation performerCastObservation) heldIDs(held splitHeldIDs) []string {
	var names []string
	for _, credit := range observation.credits {
		if key, found := held.find(credit.Namespace, credit.ID); found && !slices.Contains(names, key) {
			names = append(names, key)
		}
	}
	return names
}

func (database *Database) performerCastObservationsTx(ctx context.Context, tx *sql.Tx, entityID string) (map[string][]performerCastObservation, error) {
	return database.readPerformerCastTx(ctx, tx, database.claimResolutionNow(),
		`SELECT scene_id FROM scene_entity_relationships WHERE entity_id = ?`, entityID)
}

// performerLibraryCastObservationsTx is performerCastObservationsTx over the record's scenes of
// libraryID only: a scene of another library linked to the record is no evidence about it.
func (database *Database) performerLibraryCastObservationsTx(ctx context.Context, tx *sql.Tx, libraryID,
	entityID string) (map[string][]performerCastObservation, error) {
	return database.readPerformerCastTx(ctx, tx, database.claimResolutionNow(), `SELECT link.scene_id
		FROM scene_entity_relationships link JOIN scenes scene ON scene.id = link.scene_id
		WHERE link.entity_id = ? AND scene.library_id = ?`, entityID, libraryID)
}

// readPerformerCastTx reads the latest observation per provider and scene if it
// is unexpired, including an empty cast. An expired latest cast hides its history.
func (database *Database) readPerformerCastTx(ctx context.Context, tx *sql.Tx, now time.Time,
	scenesSQL string, args ...any) (map[string][]performerCastObservation, error) {
	unexpired, expiryArgs := unexpiredClaimSQL(sceneProviderClaimExpiry, "p", "c", now)
	return database.readPerformerCastQueryTx(ctx, tx, performerCastQuery(scenesSQL, unexpired), append(args, expiryArgs...)...)
}

func performerCastQuery(scenesSQL, unexpired string) string {
	return `SELECT c.scene_id, p.id, p.provider_key, c.id, c.value_json, c.observed_at
		FROM (` + scenesSQL + `) relevant
		JOIN scene_provider_metadata_claims c ON c.scene_id = relevant.scene_id AND c.field_name = 'performers'
		JOIN metadata_providers p ON p.id = c.provider_id
		WHERE ` + latestSceneProviderObservationSQL + ` AND ` + unexpired + ` ORDER BY c.scene_id, c.provider_id`
}

func (database *Database) readPerformerCastQueryTx(ctx context.Context, tx *sql.Tx, query string,
	args ...any) (map[string][]performerCastObservation, error) {
	rows, err := tx.QueryContext(ctx, database.bind(query), args...)
	if err != nil {
		return nil, fmt.Errorf("read latest performer cast observations: %w", err)
	}
	defer rows.Close()
	casts := map[string][]performerCastObservation{}
	for rows.Next() {
		var scene, providerID, providerKey, claimID, value, observedAt string
		if err := rows.Scan(&scene, &providerID, &providerKey, &claimID, &value, &observedAt); err != nil {
			return nil, err
		}
		observation := decodePerformerCast(providerID, providerKey, claimID, value)
		observation.observedAt = observedAt
		casts[scene] = append(casts[scene], observation)
	}
	return casts, rows.Err()
}

// performerCastJSONSQL is shared with the cast index and follows pg_get_indexdef's
// rendering. Legacy invalid JSON cannot be a credit.
func performerCastJSONSQL(column string) string {
	return fmt.Sprintf(`
CASE
    WHEN (%[1]s IS JSON ARRAY) THEN (%[1]s)::jsonb
    ELSE '[]'::jsonb
END`, column)
}

// providerIDCastObservationsTx finds all currently credited scenes, including scenes on which a
// manual removal or a split left no local relationship to the ID's holder.
func (database *Database) providerIDCastObservationsTx(ctx context.Context, tx *sql.Tx, libraryID string,
	alias catalogMergeAlias) (map[string][]performerCastObservation, error) {
	needle, err := json.Marshal([]map[string]any{{"performer": map[string]string{"id": alias.ExternalID}}})
	if err != nil {
		return nil, err
	}
	now := database.claimResolutionNow()
	unexpired, expiryArgs := unexpiredClaimSQL(sceneProviderClaimExpiry, "p", "c", now)
	return database.readPerformerCastTx(ctx, tx, now, `SELECT DISTINCT c.scene_id
		FROM scene_provider_metadata_claims c JOIN scenes scene ON scene.id = c.scene_id
		JOIN metadata_providers p ON p.id = c.provider_id
		WHERE scene.library_id = ? AND c.field_name = 'performers'
		AND (`+performerCastJSONSQL("c.value_json")+`) @> CAST(? AS jsonb)
		AND `+latestSceneProviderObservationSQL+` AND `+unexpired, append([]any{libraryID, string(needle)}, expiryArgs...)...)
}
