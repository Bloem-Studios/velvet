package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

type performerCreditOwner struct {
	ProviderID string `json:"providerId"`
	CreatedAt  string `json:"createdAt"`
	Active     bool   `json:"active"`
}

type performerCreditState struct {
	Position *int                   `json:"position,omitempty"`
	Owners   []performerCreditOwner `json:"owners,omitempty"`
}

type performerCreditChange struct {
	SceneID  string               `json:"sceneId"`
	EntityID string               `json:"entityId"`
	Before   performerCreditState `json:"before"`
	After    performerCreditState `json:"after"`
}

func (state performerCreditState) equal(other performerCreditState) bool {
	if (state.Position == nil) != (other.Position == nil) ||
		state.Position != nil && *state.Position != *other.Position {
		return false
	}
	return slices.Equal(state.Owners, other.Owners)
}

func (database *Database) performerCreditTx(ctx context.Context, tx *sql.Tx, scene, entity string) (performerCreditState, error) {
	var result performerCreditState
	var position int
	err := tx.QueryRowContext(ctx, database.bind(`SELECT position FROM scene_entity_relationships
		WHERE scene_id = ? AND entity_id = ?`), scene, entity).Scan(&position)
	switch {
	case err == nil:
		result.Position = &position
	case !errors.Is(err, sql.ErrNoRows):
		return result, fmt.Errorf("read performer credit: %w", err)
	}
	owners, err := database.sceneLinkOwnershipTx(ctx, tx, scene, entity)
	for _, owner := range owners {
		result.Owners = append(result.Owners, performerCreditOwner{owner.provider, owner.createdAt, owner.active})
	}
	return result, err
}

func (database *Database) writePerformerCreditTx(ctx context.Context, tx *sql.Tx, scene, entity string, state performerCreditState) error {
	if state.Position == nil {
		if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM scene_entity_relationships
			WHERE scene_id = ? AND entity_id = ?`), scene, entity); err != nil {
			return fmt.Errorf("remove performer credit: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO scene_entity_relationships (scene_id, entity_id, position)
			VALUES (?, ?, ?) ON CONFLICT (scene_id, entity_id) DO UPDATE SET position = EXCLUDED.position`),
			scene, entity, *state.Position); err != nil {
			return fmt.Errorf("save performer credit: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM metadata_provider_relationship_ownership
		WHERE target_kind = ? AND target_id = ? AND entity_id = ?`), sceneLinkTarget, scene, entity); err != nil {
		return fmt.Errorf("clear performer credit ownership: %w", err)
	}
	for _, owner := range state.Owners {
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO metadata_provider_relationship_ownership
			(provider_id, target_kind, target_id, entity_id, active, created_at) VALUES (?, ?, ?, ?, ?, ?)`),
			owner.ProviderID, sceneLinkTarget, scene, entity, owner.Active, owner.CreatedAt); err != nil {
			return fmt.Errorf("save performer credit ownership: %w", err)
		}
	}
	return nil
}

func (database *Database) performerCreditRejectedTx(ctx context.Context, tx *sql.Tx, scene, first, second string) (bool, error) {
	var rejected bool
	err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM catalog_manual_relationship_rejections
		WHERE target_kind = ? AND target_id = ? AND entity_id IN (?, ?))`),
		sceneLinkTarget, scene, first, second).Scan(&rejected)
	return rejected, err
}
