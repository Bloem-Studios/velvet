package storage

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

type performerStaleID struct {
	Namespace  string                 `json:"namespace"`
	ExternalID string                 `json:"externalId"`
	CreatedAt  string                 `json:"createdAt"`
	Evidence   []performerRehomeScene `json:"evidence"`
}

// staleSplitIDsTx finds a local attachment from an older cast that was replaced by a
// different held StashDB ID. A current appearance anywhere in the library or a provider
// join keeps the ID. Older claims supply audit evidence of replacement, never cast votes.
func (database *Database) staleSplitIDsTx(ctx context.Context, tx *sql.Tx, entity CatalogEntity,
	aliases []splitAlias, joins []storedProviderRedirect, held splitHeldIDs,
	casts map[string][]performerCastObservation) ([]performerStaleID, bool, error) {
	current := map[string]bool{}
	for _, observations := range casts {
		for _, cast := range observations {
			if IsStashDBNamespace(cast.providerKey) {
				for _, id := range cast.heldIDs(held) {
					current[id] = true
				}
			}
		}
	}
	if len(current) == 0 {
		return nil, false, nil
	}
	var candidates []splitAlias
	for _, alias := range aliases {
		if !IsStashDBNamespace(alias.namespace) || alias.retiredInto != "" || current[alias.key()] ||
			slices.ContainsFunc(joins, func(join storedProviderRedirect) bool {
				return IsStashDBNamespace(join.namespace) && (join.from == alias.externalID || join.to == alias.externalID)
			}) {
			continue
		}
		candidates = append(candidates, alias)
	}
	if len(candidates) == 0 {
		return nil, false, nil
	}
	unexpired, expiryArgs := unexpiredClaimSQL(sceneProviderClaimExpiry, "p", "c", database.claimResolutionNow())
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT c.scene_id, p.id, p.provider_key, c.id, c.value_json
		FROM scene_entity_relationships link JOIN scene_provider_metadata_claims c ON c.scene_id = link.scene_id
		JOIN metadata_providers p ON p.id = c.provider_id
		WHERE link.entity_id = ? AND c.field_name = 'performers'
		AND (p.provider_key = 'stashdb' OR p.provider_key LIKE 'stash-box:stashdb.org:%')
		AND `+unexpired+` ORDER BY c.scene_id, c.id`), append([]any{entity.ID}, expiryArgs...)...)
	if err != nil {
		return nil, false, err
	}
	evidence := map[string][]performerRehomeScene{}
	for rows.Next() {
		var scene, providerID, providerKey, claimID, value string
		if err := rows.Scan(&scene, &providerID, &providerKey, &claimID, &value); err != nil {
			_ = rows.Close()
			return nil, false, err
		}
		older := decodePerformerCast(providerID, providerKey, claimID, value)
		for _, newer := range casts[scene] {
			if newer.providerID != providerID || newer.claimID == claimID {
				continue
			}
			olderIDs := older.heldIDs(held)
			if !slices.ContainsFunc(newer.heldIDs(held), func(id string) bool { return !slices.Contains(olderIDs, id) }) {
				continue
			}
			for _, oldID := range olderIDs {
				if !current[oldID] {
					evidence[oldID] = append(evidence[oldID], performerRehomeScene{
						SceneID: scene, ClaimIDs: []string{claimID, newer.claimID}})
				}
			}
		}
	}
	if err := rows.Close(); err != nil {
		return nil, false, err
	}
	var dropped []performerStaleID
	for _, alias := range candidates {
		key, _ := held.find(alias.namespace, alias.externalID)
		if len(evidence[key]) == 0 {
			continue
		}
		casts, err := database.providerIDCastObservationsTx(ctx, tx, entity.LibraryID,
			catalogMergeAlias{Namespace: alias.namespace, ExternalID: alias.externalID})
		if err != nil {
			return nil, false, err
		}
		credited := false
		for _, observations := range casts {
			if slices.ContainsFunc(observations, func(cast performerCastObservation) bool {
				return IsStashDBNamespace(cast.providerKey) && slices.Contains(cast.heldIDs(held), key)
			}) {
				credited = true
				break
			}
		}
		if credited {
			continue
		}
		stale := performerStaleID{Namespace: alias.namespace, ExternalID: alias.externalID, CreatedAt: alias.createdAt, Evidence: evidence[key]}
		var kept bool
		if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM performer_identity_corrections
			WHERE library_id = ? AND source_id = ? AND destination_id = ? AND reversed_at <> ''
			AND (evidence_json::jsonb -> 'staleIds') @> CAST(? AS jsonb))`), entity.LibraryID, entity.ID, entity.ID,
			string(mustMetadataJSON([]catalogMergeAlias{{Namespace: stale.Namespace, ExternalID: stale.ExternalID}}))).Scan(&kept); err != nil {
			return nil, false, err
		}
		if kept {
			return nil, true, nil
		}
		dropped = append(dropped, stale)
	}
	return dropped, false, nil
}

func (database *Database) detachStalePerformerIDsTx(ctx context.Context, tx *sql.Tx, libraryID, entityID string,
	staleIDs []performerStaleID) error {
	for _, stale := range staleIDs {
		result, err := tx.ExecContext(ctx, database.bind(`DELETE FROM catalog_entity_aliases
			WHERE library_id = ? AND entity_id = ? AND namespace = ? AND external_id = ? AND created_at = ? AND retired_into = ''`),
			libraryID, entityID, stale.Namespace, stale.ExternalID, stale.CreatedAt)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return fmt.Errorf("stale provider ID %s:%s changed before detach", stale.Namespace, stale.ExternalID)
		}
	}
	return nil
}
