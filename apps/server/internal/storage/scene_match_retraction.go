package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

type sceneMatchRetraction struct {
	// A transfer retracts only work produced after it attached the alias.
	// A manual unmatch retracts the provider's match without a time bound.
	since, sinceKey, titleBefore string
	linksBefore                  []string
}

// detachSceneMetadataMatchTx is shared by Match Review and transfer undo.
// Keep the provider's shared entity records and credits with independent
// support. The caller holds the library identity lock.
func (database *Database) detachSceneMetadataMatchTx(ctx context.Context, tx *sql.Tx, namespace string,
	item MetadataMatchCandidate, retraction sceneMatchRetraction) (bool, error) {
	query := `DELETE FROM scene_external_aliases WHERE library_id=? AND namespace=? AND external_id=? AND scene_id=?`
	args := []any{item.LibraryID, namespace, item.ExternalID, item.EntityID}
	if retraction.since != "" {
		query += ` AND created_at=?`
		args = append(args, retraction.since)
	}
	var removedID string
	err := tx.QueryRowContext(ctx, database.bind(query+` RETURNING scene_id`), args...).Scan(&removedID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("detach scene metadata match alias: %w", err)
	}
	if item.ProviderID == "" {
		return true, nil
	}
	if retraction.since != "" {
		// The refresh can return additional IDs in the same namespace. The
		// target had no alias in this provider group when the transfer ran.
		if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM scene_external_aliases
			WHERE library_id=? AND namespace=? AND scene_id=? AND `+observedOrderSQL("created_at")+` >= ?`),
			item.LibraryID, namespace, item.EntityID, retraction.sinceKey); err != nil {
			return false, fmt.Errorf("retract provider aliases from transferred match: %w", err)
		}
	}
	if err := database.retractSceneMatchClaimsTx(ctx, tx, namespace, item, retraction); err != nil {
		return false, err
	}
	return true, nil
}

func (database *Database) retractSceneMatchClaimsTx(ctx context.Context, tx *sql.Tx, namespace string,
	item MetadataMatchCandidate, retraction sceneMatchRetraction) error {
	var remainingAlias bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM scene_external_aliases
		WHERE library_id=? AND namespace=? AND scene_id=?)`), item.LibraryID, namespace, item.EntityID).Scan(&remainingAlias); err != nil {
		return fmt.Errorf("check remaining scene matches for provider: %w", err)
	}
	deleteClaims := `DELETE FROM scene_provider_metadata_claims WHERE scene_id=? AND provider_id=?`
	args := []any{item.EntityID, item.ProviderID}
	if remainingAlias {
		// When a second alias still identifies the scene, remove claims whose
		// evidence names only the detached identity.
		deleteClaims += ` AND (evidence_json::jsonb->>'providerId'=? OR
			(field_name='external_alias' AND value_json::jsonb->>'externalId'=?))`
		args = append(args, item.ExternalID, item.ExternalID)
	}
	if retraction.since != "" {
		deleteClaims += ` AND ` + observedOrderSQL("created_at") + ` >= ?`
		args = append(args, retraction.sinceKey)
	}
	var titles []string
	err := database.eachRowTx(ctx, tx, deleteClaims+` RETURNING field_name,value_json`, args, func(rows *sql.Rows) (bool, error) {
		var field, value string
		if err := rows.Scan(&field, &value); err != nil {
			return false, err
		}
		if field == "title" {
			if title, ok := usableSceneTitle(value); ok {
				titles = append(titles, title)
			}
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("retract provider scene match claims: %w", err)
	}
	if retraction.titleBefore != "" && len(titles) > 0 {
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE scenes SET title=?
			WHERE id=? AND created_at=updated_at AND title=ANY(?::varchar[])`),
			retraction.titleBefore, item.EntityID, titles); err != nil {
			return fmt.Errorf("restore title before scene match transfer: %w", err)
		}
	}
	if len(titles) > 0 {
		if _, err := database.reconcileSceneProviderTitleTx(ctx, tx, item.EntityID); err != nil {
			return err
		}
	}
	return database.retractSceneMatchCreditsTx(ctx, tx, item, retraction)
}

func (database *Database) retractSceneMatchCreditsTx(ctx context.Context, tx *sql.Tx,
	item MetadataMatchCandidate, retraction sceneMatchRetraction) error {
	query := `DELETE FROM metadata_provider_relationship_ownership
		WHERE provider_id=? AND target_kind='scene' AND target_id=?`
	args := []any{item.ProviderID, item.EntityID}
	if retraction.since != "" {
		query += ` AND ` + observedOrderSQL("created_at") + ` >= ?`
		args = append(args, retraction.sinceKey)
	}
	entities := map[string]bool{}
	kinds := map[string]CatalogEntityKind{}
	err := database.eachRowTx(ctx, tx, `WITH detached AS (`+query+` RETURNING entity_id)
		SELECT detached.entity_id,entity.kind FROM detached JOIN catalog_entities entity ON entity.id=detached.entity_id`,
		args, func(rows *sql.Rows) (bool, error) {
			var entityID string
			var kind CatalogEntityKind
			if err := rows.Scan(&entityID, &kind); err != nil {
				return false, err
			}
			entities[entityID], kinds[entityID] = true, kind
			return true, nil
		})
	if err != nil {
		return fmt.Errorf("retract provider scene credit sources: %w", err)
	}
	if len(entities) == 0 {
		return nil
	}
	claims, err := database.sceneLinkClaims(ctx, tx, []string{item.EntityID})
	if err != nil {
		return err
	}
	aliases, err := database.sceneLinkAliases(ctx, tx, entities)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	removedTag := false
	for entityID, kind := range kinds {
		var supporting []rankedSceneLinkProvider
		for _, claim := range claims[item.EntityID] {
			if namesSceneLink(claim.fields[kind], aliases[entityID]) {
				supporting = append(supporting, claim.rankedSceneLinkProvider)
			}
		}
		if len(supporting) > 0 {
			slices.SortFunc(supporting, compareSceneLinkProviders)
			if err := database.adoptSceneLinkTx(ctx, tx, supporting[0].ProviderID, item.EntityID, entityID, now); err != nil {
				return err
			}
		} else if !slices.Contains(retraction.linksBefore, entityID) {
			result, err := tx.ExecContext(ctx, database.bind(`DELETE FROM scene_entity_relationships WHERE scene_id=? AND entity_id=?
				AND NOT EXISTS (SELECT 1 FROM catalog_manual_relationship_authority WHERE target_kind='scene' AND target_id=? AND entity_id=?)
				AND NOT EXISTS (SELECT 1 FROM metadata_provider_relationship_ownership WHERE target_kind='scene' AND target_id=? AND entity_id=?)`),
				item.EntityID, entityID, item.EntityID, entityID, item.EntityID, entityID)
			if err != nil {
				return fmt.Errorf("retract provider scene credit: %w", err)
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("count retracted provider scene credits: %w", err)
			}
			removedTag = removedTag || (kind == CatalogEntityTag && changed > 0)
		}
	}
	if removedTag {
		return database.queueVRReevaluationTx(ctx, tx, []string{item.EntityID})
	}
	return nil
}
