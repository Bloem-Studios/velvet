package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

type nameOnlyEvidence struct {
	casts            map[string][]performerCastObservation
	scenesByID       map[string][]string
	moved            map[catalogMergeAlias]bool
	manualOrRejected map[string]map[string]bool
}

func (database *Database) nameOnlyAliasesTx(ctx context.Context, tx *sql.Tx, library, entity string) (map[string][]splitAlias, error) {
	condition := `e.id IN (SELECT entity_id FROM catalog_entity_aliases WHERE library_id = ? AND retired_into = ''
		GROUP BY entity_id HAVING COUNT(*) > 1)`
	args := []any{library, library}
	if entity != "" {
		condition = "e.id = ?"
		args[1] = entity
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT e.id, a.namespace, a.external_id
		FROM catalog_entities e JOIN catalog_entity_aliases a ON a.entity_id = e.id
		WHERE e.library_id = ? AND e.kind = 'performer' AND `+condition+`
		ORDER BY a.namespace COLLATE "C", a.external_id COLLATE "C"`), args...)
	if err != nil {
		return nil, fmt.Errorf("read name-only performer aliases: %w", err)
	}
	defer rows.Close()
	aliases := map[string][]splitAlias{}
	for rows.Next() {
		var id string
		var alias splitAlias
		if err := rows.Scan(&id, &alias.namespace, &alias.externalID); err != nil {
			return nil, err
		}
		aliases[id] = append(aliases[id], alias)
	}
	return aliases, rows.Err()
}

func (database *Database) nameOnlyEvidenceTx(ctx context.Context, tx *sql.Tx, library, entity string,
	aliases map[string][]splitAlias) (nameOnlyEvidence, error) {
	evidence := nameOnlyEvidence{moved: map[catalogMergeAlias]bool{}, manualOrRejected: map[string]map[string]bool{}}
	ids := map[string]bool{}
	for _, aliases := range aliases {
		for _, alias := range aliases {
			ids[alias.externalID] = true
		}
	}
	if err := database.readNameOnlyCastsTx(ctx, tx, &evidence, library, entity, ids); err != nil {
		return evidence, err
	}

	moved, err := tx.QueryContext(ctx, database.bind(`SELECT a->>'namespace', a->>'externalId'
		FROM performer_identity_corrections c CROSS JOIN LATERAL jsonb_array_elements(c.evidence_json::jsonb -> 'aliases') a
		WHERE c.library_id = ? AND c.reversed_at = '' AND c.evidence_json::jsonb ->> 'rule' = ?`), library, performerOperatorMoveRule)
	if err != nil {
		return evidence, fmt.Errorf("read operator-moved performer IDs: %w", err)
	}
	for moved.Next() {
		var alias catalogMergeAlias
		if err := moved.Scan(&alias.Namespace, &alias.ExternalID); err != nil {
			_ = moved.Close()
			return evidence, err
		}
		evidence.moved[alias] = true
	}
	_ = moved.Close()
	if err := moved.Err(); err != nil {
		return evidence, err
	}

	condition := ""
	args := []any{sceneLinkTarget, sceneLinkTarget, library}
	if entity != "" {
		condition = " AND e.id = ?"
		args = append(args, entity)
	}
	credits, err := tx.QueryContext(ctx, database.bind(`SELECT c.entity_id, c.target_id FROM (
		SELECT entity_id, target_id FROM catalog_manual_relationship_authority WHERE target_kind = ?
		UNION ALL SELECT entity_id, target_id FROM catalog_manual_relationship_rejections WHERE target_kind = ?
		) c JOIN catalog_entities e ON e.id = c.entity_id
		WHERE e.library_id = ? AND e.kind = 'performer'`+condition), args...)
	if err != nil {
		return evidence, fmt.Errorf("read operator performer scene credits: %w", err)
	}
	defer credits.Close()
	for credits.Next() {
		var id, scene string
		if err := credits.Scan(&id, &scene); err != nil {
			return evidence, err
		}
		if evidence.manualOrRejected[id] == nil {
			evidence.manualOrRejected[id] = map[string]bool{}
		}
		evidence.manualOrRejected[id][scene] = true
	}
	return evidence, credits.Err()
}

func (database *Database) readNameOnlyCastsTx(ctx context.Context, tx *sql.Tx, evidence *nameOnlyEvidence,
	library, entity string, ids map[string]bool) error {
	now := database.claimResolutionNow()
	unexpired, expiryArgs := unexpiredClaimSQL(sceneProviderClaimExpiry, "p", "c", now)
	scenes := `SELECT id AS scene_id FROM scenes WHERE library_id = ?`
	args := []any{library}
	if entity != "" {
		// Apply re-plans one record at a time. Probe the cast ID index for
		// its aliases and read every current provider cast on those scenes.
		scenes = `SELECT DISTINCT c.scene_id
			FROM unnest(CAST(? AS text[])) AS ids(external_id)
			JOIN scene_provider_metadata_claims c ON (` + performerCastJSONSQL("c.value_json") + `)
				@> jsonb_build_array(jsonb_build_object('performer', jsonb_build_object('id', external_id)))
			JOIN scenes scene ON scene.id = c.scene_id JOIN metadata_providers p ON p.id = c.provider_id
			WHERE scene.library_id = ? AND c.field_name = 'performers'
			AND ` + latestSceneProviderObservationSQL + ` AND ` + unexpired
		args = append([]any{slices.Sorted(maps.Keys(ids)), library}, expiryArgs...)
	}
	// Seed the same raw ID lookups as the cast index. Cast attribution still
	// checks the decoded provider namespace, including imported aliases.
	query := `SELECT casts.*, COALESCE((
		SELECT jsonb_agg(entry->'performer'->'id')
		FROM jsonb_array_elements(` + performerCastJSONSQL("casts.value_json") + `) entry
		WHERE jsonb_typeof(entry->'performer'->'id') = 'string'
	), '[]'::jsonb)::text
	FROM (` + performerCastQuery(scenes, unexpired) + `) casts(scene_id, provider_id, provider_key, claim_id, value_json, observed_at)
	ORDER BY casts.scene_id, casts.provider_id`
	rows, err := tx.QueryContext(ctx, database.bind(query), append(args, expiryArgs...)...)
	if err != nil {
		return fmt.Errorf("read name-only performer casts: %w", err)
	}
	defer rows.Close()
	evidence.casts = map[string][]performerCastObservation{}
	evidence.scenesByID = map[string][]string{}
	for rows.Next() {
		var scene, providerID, providerKey, claimID, value, observedAt, rawIDs string
		if err := rows.Scan(&scene, &providerID, &providerKey, &claimID, &value, &observedAt, &rawIDs); err != nil {
			return err
		}
		cast := decodePerformerCast(providerID, providerKey, claimID, value)
		cast.observedAt = observedAt
		evidence.casts[scene] = append(evidence.casts[scene], cast)
		var externalIDs []string
		if err := json.Unmarshal([]byte(rawIDs), &externalIDs); err != nil {
			return fmt.Errorf("decode name-only performer cast IDs: %w", err)
		}
		for _, id := range externalIDs {
			scenes := evidence.scenesByID[id]
			if ids[id] && (len(scenes) == 0 || scenes[len(scenes)-1] != scene) {
				evidence.scenesByID[id] = append(scenes, scene)
			}
		}
	}
	return rows.Err()
}
