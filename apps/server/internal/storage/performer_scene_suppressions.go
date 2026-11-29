package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// The active row tracks the current IDs. Correction evidence keeps the
// original decision and its pre-fold ownership for history and undo.
type storedPerformerSceneSuppression struct {
	performerSceneSuppression
	CorrectionID  string `json:"correctionId"`
	OriginSceneID string `json:"originSceneId,omitempty"`
}

type performerSceneReversal struct {
	performerSceneSuppression
	At       string   `json:"at"`
	Reason   string   `json:"reason"`
	ClaimIDs []string `json:"claimIds"`
}

func (database *Database) performerSceneSuppressionsTx(ctx context.Context, tx *sql.Tx, library, filter string,
	args ...any) ([]storedPerformerSceneSuppression, error) {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT scene_id, provider_id, entity_id, retained_entity_id, correction_id, origin_scene_id
		FROM current_performer_scene_credit_suppressions WHERE library_id = ? AND `+filter+
		` ORDER BY scene_id, provider_id, entity_id, origin_scene_id`), append([]any{library}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("read performer scene suppressions: %w", err)
	}
	defer rows.Close()
	var suppressions []storedPerformerSceneSuppression
	for rows.Next() {
		var row storedPerformerSceneSuppression
		if err := rows.Scan(&row.SceneID, &row.ProviderID, &row.EntityID, &row.RetainedEntityID, &row.CorrectionID, &row.OriginSceneID); err != nil {
			return nil, err
		}
		suppressions = append(suppressions, row)
	}
	return suppressions, rows.Err()
}

func (row storedPerformerSceneSuppression) originScene() string {
	if row.OriginSceneID != "" {
		return row.OriginSceneID
	}
	return row.SceneID
}

func (database *Database) insertPerformerSceneSuppressionTx(ctx context.Context, tx *sql.Tx, library string,
	row storedPerformerSceneSuppression) error {
	_, err := tx.ExecContext(ctx, database.bind(`INSERT INTO performer_scene_credit_suppressions
		(library_id, scene_id, provider_id, entity_id, retained_entity_id, correction_id)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (library_id, scene_id, provider_id, entity_id) DO NOTHING`),
		library, row.originScene(), row.ProviderID, row.EntityID, row.RetainedEntityID, row.CorrectionID)
	return err
}

func (database *Database) deletePerformerSceneSuppressionTx(ctx context.Context, tx *sql.Tx, library string,
	row storedPerformerSceneSuppression) (bool, error) {
	result, err := tx.ExecContext(ctx, database.bind(`DELETE FROM performer_scene_credit_suppressions
		WHERE library_id = ? AND scene_id = ? AND provider_id = ? AND entity_id = ?
		AND retained_entity_id = ? AND correction_id = ?`),
		library, row.originScene(), row.ProviderID, row.EntityID, row.RetainedEntityID, row.CorrectionID)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

func (database *Database) performerSceneSuppressedTx(ctx context.Context, tx *sql.Tx, library, scene, provider, entity string) (bool, error) {
	var suppressed bool
	err := tx.QueryRowContext(ctx, database.bind(`SELECT EXISTS (SELECT 1 FROM current_performer_scene_credit_suppressions
		WHERE library_id = ? AND scene_id = ? AND provider_id = ? AND entity_id = ? AND retained_entity_id <> entity_id)`),
		library, scene, provider, entity).Scan(&suppressed)
	if err != nil || !suppressed {
		return suppressed, err
	}
	casts, err := database.readPerformerCastTx(ctx, tx, database.claimResolutionNow(), `SELECT id AS scene_id FROM scenes WHERE id = ?`, scene)
	if err != nil {
		return false, err
	}
	profile, err := database.performerProfileTx(ctx, tx, entity)
	if err != nil {
		return false, err
	}
	observations := slices.DeleteFunc(casts[scene], func(cast performerCastObservation) bool { return cast.providerID != provider })
	moved, err := database.operatorMovedPerformerCastTx(ctx, tx, library, profile.splitAliases(), observations)
	return !moved, err
}

func (database *Database) revalidatePerformerSuppressionsTx(ctx context.Context, tx *sql.Tx, library, filter string,
	args ...any) error {
	rows, err := database.performerSceneSuppressionsTx(ctx, tx, library, filter, args...)
	if err != nil || len(rows) == 0 {
		return err
	}
	casts, err := database.readPerformerCastTx(ctx, tx, database.claimResolutionNow(), `SELECT DISTINCT scene_id
		FROM current_performer_scene_credit_suppressions WHERE library_id = ? AND `+filter, append([]any{library}, args...)...)
	if err != nil {
		return err
	}
	profiles := map[string]performerProfile{}
	owners := map[[2]string]string{}
	now := time.Now().UTC()
	for len(rows) > 0 {
		scene := rows[0].SceneID
		end := 1
		for end < len(rows) && rows[end].SceneID == scene {
			end++
		}
		if err := database.revalidatePerformerSceneTx(ctx, tx, library, scene, rows[:end], casts[scene], profiles, owners, now); err != nil {
			return err
		}
		rows = rows[end:]
	}
	return nil
}

func (database *Database) revalidatePerformerSceneTx(ctx context.Context, tx *sql.Tx, library, scene string,
	rows []storedPerformerSceneSuppression, casts []performerCastObservation, profiles map[string]performerProfile,
	owners map[[2]string]string, now time.Time) error {
	people, unknown, err := database.performerScenePeopleTx(ctx, tx, library, casts, profiles, owners)
	if err != nil {
		return err
	}
	matches := performerSceneCastMatches(scene, "", people, unknown)
	claimIDs := make([]string, 0, len(casts))
	for _, cast := range casts {
		claimIDs = append(claimIDs, cast.claimID)
	}
	for _, row := range rows {
		// Merging the two participants makes the fold redundant until unmerge.
		if row.EntityID == row.RetainedEntityID {
			continue
		}
		source, retained := people[row.EntityID], people[row.RetainedEntityID]
		retainedLinked, err := database.sceneLinkedTx(ctx, tx, scene, row.RetainedEntityID)
		if err != nil {
			return err
		}
		var sourceCast performerCastObservation
		if source != nil {
			for _, cast := range source.nonStashCasts {
				if cast.providerID == row.ProviderID {
					sourceCast = cast
					break
				}
			}
		}
		if sourceCast.valid {
			moved, err := database.operatorMovedPerformerCastTx(ctx, tx, library, source.profile.splitAliases(), []performerCastObservation{sourceCast})
			if err != nil {
				return err
			}
			if moved {
				continue
			}
		}
		if retainedLinked && sourceCast.valid && retained != nil && slices.ContainsFunc(matches, func(match performerSceneMatch) bool {
			return !match.ambiguous && match.source.entity.ID == row.EntityID && match.destination.entity.ID == row.RetainedEntityID
		}) {
			if err := database.ensureFoldRetainedOwnershipTx(ctx, tx, row); err != nil {
				return err
			}
			continue
		}

		correction, err := database.readPerformerSceneCorrectionTx(ctx, tx, row.CorrectionID)
		if err != nil {
			return err
		}
		if retainedLinked && correction.Rule != performerSceneCreditRule && sourceCast.valid {
			// An ID re-home may protect a contradictory StashDB credit, or a
			// manual credit on a scene for which StashDB has no observation.
			if retained != nil && len(retained.stashClaims) > 0 &&
				slices.ContainsFunc(correction.Contradicting, func(e performerRehomeScene) bool {
					return e.SceneID == row.originScene() || e.SceneID == row.SceneID
				}) {
				continue
			}
			manual, err := database.manualSceneLinkTx(ctx, tx, row.RetainedEntityID, scene)
			if err != nil {
				return err
			}
			if manual && slices.ContainsFunc(correction.RetainedCredits, func(e performerRehomeScene) bool {
				return e.SceneID == row.originScene() || e.SceneID == row.SceneID
			}) {
				continue
			}
		}
		reason := "cast_match_changed"
		switch {
		case !sourceCast.valid:
			reason = "source_cast_withdrawn"
		case retained == nil || len(retained.stashClaims) == 0:
			reason = "stashdb_credit_withdrawn"
		}
		if !retainedLinked && retained != nil && sourceCast.valid {
			reason = "retained_credit_unlinked"
		}
		if err := database.releasePerformerSceneSuppressionTx(ctx, tx, library, row, correction, sourceCast, retained, now); err != nil {
			return err
		}
		reversal := performerSceneReversal{row.performerSceneSuppression, formatTime(now), reason, sortedUniqueStrings(claimIDs)}
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE performer_identity_corrections SET scene_reversals_json =
			(scene_reversals_json::jsonb || jsonb_build_array(CAST(? AS jsonb)))::text WHERE id = ?`),
			string(mustMetadataJSON(reversal)), row.CorrectionID); err != nil {
			return fmt.Errorf("record automatic performer scene reversal: %w", err)
		}
		if err := database.insertMetadataProviderEvent(ctx, tx, MetadataProviderEvent{
			ProviderID: row.ProviderID, LibraryID: library, EntityID: row.SceneID,
			Action: MetadataProviderSceneFoldReversed, Actor: "system", OccurredAt: now,
			DetailJSON: mustMetadataJSON(struct {
				CorrectionID string `json:"correctionId"`
				performerSceneReversal
			}{row.CorrectionID, reversal}),
		}); err != nil {
			return err
		}
		if err := database.enqueueCatalogChangedTx(ctx, tx, "catalog.entities",
			entityIdentityEvent("performer_identity_automatic_reversal", row.RetainedEntityID, row.EntityID)); err != nil {
			return err
		}
	}
	return nil
}

// A confirmed upstream redirect can move a link and clear its sources
// before the local merge follows. The fold still owns its retained credit
// wherever that credit ends up. Only a fold that transferred this provider's
// ownership is allowed to make the claim.
func (database *Database) ensureFoldRetainedOwnershipTx(ctx context.Context, tx *sql.Tx, row storedPerformerSceneSuppression) error {
	_, err := tx.ExecContext(ctx, database.bind(`INSERT INTO metadata_provider_relationship_ownership
		(provider_id, target_kind, target_id, entity_id, active, created_at)
		SELECT o.provider_id, 'scene', o.target_id, link.entity_id, TRUE, o.created_at
		FROM metadata_provider_relationship_ownership o JOIN scene_entity_relationships link ON link.scene_id = o.target_id
		WHERE o.target_kind = 'scene' AND o.target_id = ? AND o.provider_id = ? AND o.entity_id = ?
		AND NOT o.active AND link.entity_id = ?
		ON CONFLICT (provider_id, target_kind, target_id, entity_id) DO UPDATE SET active = TRUE
		WHERE NOT metadata_provider_relationship_ownership.active`), row.SceneID, row.ProviderID, row.EntityID, row.RetainedEntityID)
	return err
}

func (database *Database) readPerformerSceneCorrectionTx(ctx context.Context, tx *sql.Tx, id string) (PerformerIdentityCorrection, error) {
	var evidence string
	var correction PerformerIdentityCorrection
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT evidence_json FROM performer_identity_corrections WHERE id = ?`), id).Scan(&evidence); err != nil {
		return correction, err
	}
	return correction, json.Unmarshal([]byte(evidence), &correction)
}

func originalFoldCredit(correction PerformerIdentityCorrection, entity string) performerCreditState {
	for _, change := range correction.Credits {
		if change.EntityID == entity {
			return change.Before
		}
	}
	return performerCreditState{}
}

func (database *Database) restoreFoldedCreditTx(ctx context.Context, tx *sql.Tx, row storedPerformerSceneSuppression,
	position *int, owner performerCreditOwner) error {
	if position == nil {
		position = new(int)
		if err := tx.QueryRowContext(ctx, database.bind(`SELECT COALESCE(MAX(position), -1) + 1
			FROM scene_entity_relationships WHERE scene_id = ?`), row.SceneID).Scan(position); err != nil {
			return err
		}
	}
	if _, err := database.ensureSceneRelationshipTx(ctx, tx, row.SceneID, row.EntityID, *position); err != nil {
		return err
	}
	return database.putFoldCreditOwnerTx(ctx, tx, row.SceneID, row.EntityID, owner)
}

func (database *Database) putFoldCreditOwnerTx(ctx context.Context, tx *sql.Tx, scene, entity string, owner performerCreditOwner) error {
	_, err := tx.ExecContext(ctx, database.bind(`INSERT INTO metadata_provider_relationship_ownership
		(provider_id, target_kind, target_id, entity_id, active, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (provider_id, target_kind, target_id, entity_id) DO UPDATE SET active = EXCLUDED.active, created_at = EXCLUDED.created_at`),
		owner.ProviderID, sceneLinkTarget, scene, entity, owner.Active, owner.CreatedAt)
	return err
}

func (database *Database) releasePerformerSceneSuppressionTx(ctx context.Context, tx *sql.Tx, library string,
	row storedPerformerSceneSuppression, correction PerformerIdentityCorrection, cast performerCastObservation,
	retained *performerScenePerson, now time.Time) error {
	if _, err := database.deletePerformerSceneSuppressionTx(ctx, tx, library, row); err != nil {
		return err
	}
	// An independent cast credit or another active fold can still give this
	// provider ownership of the retained relationship.
	if retained == nil || !slices.ContainsFunc(retained.nonStashCasts, func(c performerCastObservation) bool {
		return c.providerID == row.ProviderID
	}) {
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE metadata_provider_relationship_ownership SET active = FALSE
			WHERE provider_id = ? AND target_kind = 'scene' AND target_id = ? AND entity_id = ?
			AND NOT EXISTS (SELECT 1 FROM current_performer_scene_credit_suppressions WHERE library_id = ?
				AND scene_id = ? AND provider_id = ? AND retained_entity_id = ?)`),
			row.ProviderID, row.SceneID, row.RetainedEntityID, library, row.SceneID, row.ProviderID, row.RetainedEntityID); err != nil {
			return err
		}
	}
	if !cast.valid {
		return nil
	}
	removed, err := database.sceneLinkRemovedTx(ctx, tx, row.SceneID, row.EntityID)
	if err != nil || removed {
		return err
	}
	stillSuppressed, err := database.performerSceneSuppressedTx(ctx, tx, library, row.SceneID, row.ProviderID, row.EntityID)
	if err != nil || stillSuppressed {
		return err
	}
	before := performerCreditState{}
	if correction.Rule == performerSceneCreditRule {
		before = originalFoldCredit(correction, correction.SourceID)
	}
	owner := activePerformerCreditOwner(before, cast)
	if owner.CreatedAt == "" {
		owner.CreatedAt = formatTime(now)
	}
	return database.restoreFoldedCreditTx(ctx, tx, row, before.Position, owner)
}

func (row storedPerformerSceneSuppression) merged(from, to string) storedPerformerSceneSuppression {
	if row.EntityID == from {
		row.EntityID = to
	}
	if row.RetainedEntityID == from {
		row.RetainedEntityID = to
	}
	return row
}

func (database *Database) mergePerformerSceneSuppressionsTx(ctx context.Context, tx *sql.Tx, library, from, to string) error {
	rows, err := database.performerSceneSuppressionsTx(ctx, tx, library, `(entity_id = ? OR retained_entity_id = ?)`, from, from)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := database.deletePerformerSceneSuppressionTx(ctx, tx, library, row); err != nil {
			return err
		}
	}
	for _, row := range rows {
		if err := database.insertPerformerSceneSuppressionTx(ctx, tx, library, row.merged(from, to)); err != nil {
			return fmt.Errorf("move merged performer scene suppression: %w", err)
		}
	}
	return nil
}

func (database *Database) restoreMergedPerformerSceneSuppressionsTx(ctx context.Context, tx *sql.Tx,
	library, source, destination string, snapshot []storedPerformerSceneSuppression) error {
	for _, original := range snapshot {
		row := original.merged(source, destination)
		var err error
		row.SceneID, err = database.canonicalSceneIDTx(ctx, tx, row.SceneID)
		if err != nil {
			return err
		}
		original.SceneID = row.SceneID
		var active bool
		if err := tx.QueryRowContext(ctx, database.bind(`SELECT reversed_at = '' AND NOT EXISTS (
			SELECT 1 FROM jsonb_array_elements(scene_reversals_json::jsonb) reversal
			WHERE (reversal ->> 'sceneId' = ? OR reversal ->> 'sceneId' = ?) AND reversal ->> 'providerId' = ?)
			FROM performer_identity_corrections WHERE id = ?`), row.SceneID, original.originScene(), row.ProviderID, row.CorrectionID).Scan(&active); err != nil {
			return err
		}
		if !active {
			continue
		}
		if _, err := database.deletePerformerSceneSuppressionTx(ctx, tx, library, row); err != nil {
			return err
		}
		if err := database.insertPerformerSceneSuppressionTx(ctx, tx, library, original); err != nil {
			return fmt.Errorf("restore unmerged performer scene suppression: %w", err)
		}
	}
	return nil
}

func (database *Database) undoPerformerSceneFoldTx(ctx context.Context, tx *sql.Tx, eventID string,
	correction PerformerIdentityCorrection, now time.Time) error {
	var library string
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT library_id FROM performer_identity_corrections WHERE id = ?`), eventID).Scan(&library); err != nil {
		return err
	}
	rows, err := database.performerSceneSuppressionsTx(ctx, tx, library, `correction_id = ?`, eventID)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return fmt.Errorf("performer scene fold is no longer active")
	}
	before := originalFoldCredit(correction, correction.SourceID)
	retainedBefore := originalFoldCredit(correction, correction.DestinationID)
	for _, row := range rows {
		if row.EntityID == row.RetainedEntityID {
			return fmt.Errorf("unmerge the two performers before undoing their scene fold")
		}
		rejected, err := database.performerCreditRejectedTx(ctx, tx, row.SceneID, row.EntityID, row.RetainedEntityID)
		if err != nil {
			return err
		}
		if rejected {
			return fmt.Errorf("performer credit on scene %s was removed by an operator", row.SceneID)
		}
		for _, id := range []string{row.EntityID, row.RetainedEntityID} {
			if _, err := database.getCatalogEntityTx(ctx, tx, id); err != nil {
				return fmt.Errorf("find performer to undo scene fold: %w", err)
			}
		}
		if _, err := database.deletePerformerSceneSuppressionTx(ctx, tx, library, row); err != nil {
			return err
		}
		stillSuppressed, err := database.performerSceneSuppressedTx(ctx, tx, library, row.SceneID, row.ProviderID, row.EntityID)
		if err != nil {
			return err
		}
		var providerTransferred bool
		for _, owner := range before.Owners {
			if owner.ProviderID == row.ProviderID && owner.Active {
				providerTransferred = true
				if !stillSuppressed {
					if err := database.restoreFoldedCreditTx(ctx, tx, row, before.Position, owner); err != nil {
						return err
					}
				}
				break
			}
		}
		if !providerTransferred {
			continue
		}
		index := slices.IndexFunc(retainedBefore.Owners, func(owner performerCreditOwner) bool {
			return owner.ProviderID == row.ProviderID
		})
		if index >= 0 {
			if err := database.putFoldCreditOwnerTx(ctx, tx, row.SceneID, row.RetainedEntityID, retainedBefore.Owners[index]); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM metadata_provider_relationship_ownership
			WHERE provider_id = ? AND target_kind = 'scene' AND target_id = ? AND entity_id = ?
			AND NOT EXISTS (SELECT 1 FROM current_performer_scene_credit_suppressions WHERE library_id = ?
				AND scene_id = ? AND provider_id = ? AND retained_entity_id = ?)`), row.ProviderID, row.SceneID,
			row.RetainedEntityID, library, row.SceneID, row.ProviderID, row.RetainedEntityID); err != nil {
			return err
		}
	}
	correction.SceneUndoID = rows[0].SceneID
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE performer_identity_corrections SET
		reversed_at = ?, source_id = ?, destination_id = ?, evidence_json = ? WHERE id = ?`),
		formatTime(now), rows[0].EntityID, rows[0].RetainedEntityID,
		string(mustMetadataJSON(correction)), eventID); err != nil {
		return err
	}
	correction.SourceID, correction.DestinationID = rows[0].EntityID, rows[0].RetainedEntityID
	if err := database.reopenSceneRuleProposalsTx(ctx, tx, correction, now); err != nil {
		return err
	}
	return database.enqueueCatalogChangedTx(ctx, tx, "catalog.entities",
		entityIdentityEvent("performer_identity_undo", correction.DestinationID, correction.SourceID))
}
