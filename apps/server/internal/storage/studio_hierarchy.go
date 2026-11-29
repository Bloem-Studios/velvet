package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Parent identities come from an exact matched studio, in this provider's
// namespace. Fill missing hierarchy only; operator choices remain authoritative.
func (database *Database) applyProviderStudioParentTx(ctx context.Context, tx *sql.Tx,
	provider MetadataProvider, entity CatalogEntity, values []ProviderMetadataClaim, now time.Time) error {
	if entity.Kind != CatalogEntityStudio || entity.ParentID != nil || provider.claimAdapter() != MetadataProviderAdapterStashBox {
		return nil
	}
	var manual bool
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS(SELECT 1 FROM relational_metadata_claims
		WHERE entity_id=? AND field_name='parent_studio' AND provider='manual')`), entity.ID).Scan(&manual); err != nil {
		return err
	}
	if manual {
		return nil
	}
	for _, value := range values {
		if value.Field != "studio" {
			continue
		}
		var studio struct {
			ID     string                     `json:"id"`
			Parent *struct{ ID, Name string } `json:"parent"`
		}
		if json.Unmarshal(value.ValueJSON, &studio) != nil || studio.Parent == nil {
			continue
		}
		var owner string
		err := tx.QueryRowContext(ctx, database.bind(`SELECT entity_id FROM catalog_entity_aliases
			WHERE library_id=? AND namespace=? AND external_id=?`), entity.LibraryID, provider.Key, studio.ID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if owner != entity.ID || studio.Parent.ID == studio.ID {
			continue
		}
		identity, valid := normalizedSceneProviderIdentity(CatalogEntityStudio, provider.Key, studio.Parent.ID, studio.Parent.Name, value)
		if !valid {
			continue
		}
		parentID, _, conflict, err := database.resolveProviderIdentityTx(ctx, tx, entity.LibraryID, provider, identity, now)
		if err != nil {
			return err
		}
		if conflict {
			continue
		}
		if err := database.rejectHierarchyCycle(ctx, tx, entity.ID, parentID); err != nil {
			if errors.Is(err, ErrCatalogHierarchyCycle) {
				continue
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE catalog_entities SET parent_id=?, updated_at=?
			WHERE id=? AND parent_id IS NULL`), parentID, formatTime(now), entity.ID); err != nil {
			return err
		}
		// Parent networks can have their own parent; let the normal bounded worker
		// fetch that profile, rather than recursively calling providers here.
		if provider.OutboundEnabled {
			if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO metadata_provider_refresh_targets
				(provider_id,library_id,entity_id,next_refresh_at,updated_at,purpose) VALUES (?,?,?,?,?,'recurring')
				ON CONFLICT (provider_id,entity_id) DO NOTHING`), provider.ID, entity.LibraryID, parentID, formatTime(now), formatTime(now)); err != nil {
				return err
			}
		}
		return nil
	}
	return nil
}
