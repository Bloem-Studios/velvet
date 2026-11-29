package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type portablePerformerFolds struct {
	ProviderKeys map[string]string             `json:"providerKeys"`
	Corrections  []portablePerformerCorrection `json:"corrections"`
	Casts        []portablePerformerCast       `json:"casts,omitempty"`
	Ownership    []portablePerformerOwnership  `json:"ownership,omitempty"`
}

type portablePerformerCorrection struct {
	ID           string                      `json:"id"`
	SourceID     string                      `json:"sourceId"`
	RetainedID   string                      `json:"retainedId"`
	Evidence     PerformerIdentityCorrection `json:"evidence"`
	OccurredAt   string                      `json:"occurredAt"`
	ReversedAt   string                      `json:"reversedAt,omitempty"`
	Reversals    []performerSceneReversal    `json:"automaticReversals,omitempty"`
	Suppressions []performerSceneSuppression `json:"suppressions,omitempty"`
}

type portablePerformerCast struct {
	ID         string          `json:"id"`
	SceneID    string          `json:"sceneId"`
	ProviderID string          `json:"providerId"`
	Value      json.RawMessage `json:"value"`
	Evidence   json.RawMessage `json:"evidence"`
	Digest     string          `json:"digest"`
	Confidence float64         `json:"confidence"`
	Authority  int             `json:"authority"`
	ObservedAt string          `json:"observedAt"`
	CreatedAt  string          `json:"createdAt"`
}

type portablePerformerOwnership struct {
	SceneID  string               `json:"sceneId"`
	EntityID string               `json:"entityId"`
	Owner    performerCreditOwner `json:"owner"`
}

func (database *Database) exportPortablePerformerFolds(ctx context.Context, libraryID string) (*portablePerformerFolds, error) {
	tx, err := database.sql.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	folds := &portablePerformerFolds{ProviderKeys: map[string]string{}}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT id, source_id, destination_id, evidence_json, occurred_at,
		reversed_at, scene_reversals_json FROM performer_identity_corrections c WHERE library_id = ?
		AND (c.evidence_json::jsonb ->> 'rule' = ? OR c.scene_reversals_json <> '[]'
			OR EXISTS (SELECT 1 FROM performer_scene_credit_suppressions s WHERE s.correction_id = c.id))
		ORDER BY id`), libraryID, performerSceneCreditRule)
	if err != nil {
		return nil, err
	}
	scenes, providers := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var correction portablePerformerCorrection
		var evidence, reversals string
		if err := rows.Scan(&correction.ID, &correction.SourceID, &correction.RetainedID, &evidence,
			&correction.OccurredAt, &correction.ReversedAt, &reversals); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := json.Unmarshal([]byte(evidence), &correction.Evidence); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := json.Unmarshal([]byte(reversals), &correction.Reversals); err != nil {
			_ = rows.Close()
			return nil, err
		}
		folds.Corrections = append(folds.Corrections, correction)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil || len(folds.Corrections) == 0 {
		return nil, err
	}
	suppressions, err := database.performerSceneSuppressionsTx(ctx, tx, libraryID, "TRUE")
	if err != nil {
		return nil, err
	}
	byCorrection := map[string][]performerSceneSuppression{}
	claimed := map[[3]string]storedPerformerSceneSuppression{}
	for _, row := range suppressions {
		key := [3]string{row.SceneID, row.ProviderID, row.EntityID}
		if prior, ok := claimed[key]; !ok || row.OriginSceneID == row.SceneID && prior.OriginSceneID != row.SceneID {
			claimed[key] = row
		}
	}
	// Iterate the original order so a portable file has a stable checksum.
	for _, row := range suppressions {
		if row != claimed[[3]string{row.SceneID, row.ProviderID, row.EntityID}] {
			continue
		}
		byCorrection[row.CorrectionID] = append(byCorrection[row.CorrectionID], row.performerSceneSuppression)
		scenes[row.SceneID], providers[row.ProviderID] = true, true
	}
	for index := range folds.Corrections {
		correction := &folds.Corrections[index]
		correction.Suppressions = byCorrection[correction.ID]
		if correction.Evidence.SceneUndoID != "" {
			scene, err := database.canonicalSceneIDTx(ctx, tx, correction.Evidence.SceneUndoID)
			if err != nil {
				return nil, err
			}
			correction.Evidence.SceneUndoID = scene
		}
		for _, row := range correction.Evidence.SceneSuppressions {
			scene, err := database.canonicalSceneIDTx(ctx, tx, row.SceneID)
			if err != nil {
				return nil, err
			}
			scenes[scene], providers[row.ProviderID] = true, true
		}
		for _, reversal := range correction.Reversals {
			providers[reversal.ProviderID] = true
		}
		for _, change := range correction.Evidence.Credits {
			for _, state := range []performerCreditState{change.Before, change.After} {
				for _, owner := range state.Owners {
					providers[owner.ProviderID] = true
				}
			}
		}
	}
	sceneIDs := string(mustMetadataJSON(slices.Sorted(maps.Keys(scenes))))
	if err := database.exportPortableFoldCasts(ctx, tx, libraryID, sceneIDs, folds, providers); err != nil {
		return nil, err
	}
	if err := database.exportPortableFoldOwnership(ctx, tx, libraryID, sceneIDs, folds, providers); err != nil {
		return nil, err
	}
	rows, err = tx.QueryContext(ctx, database.bind(`SELECT id, provider_key FROM metadata_providers WHERE library_id = ?`), libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, err
		}
		if providers[id] {
			folds.ProviderKeys[id] = key
		}
	}
	return folds, rows.Err()
}

func (database *Database) exportPortableFoldCasts(ctx context.Context, tx *sql.Tx, library, scenes string,
	folds *portablePerformerFolds, providers map[string]bool) error {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT c.id, c.scene_id, c.provider_id, c.value_json, c.evidence_json,
		c.evidence_digest, c.confidence, c.authority, c.observed_at, c.created_at
		FROM scene_provider_metadata_claims c JOIN metadata_providers p ON p.id = c.provider_id
		JOIN scenes s ON s.id = c.scene_id AND s.library_id = p.library_id
		WHERE p.library_id = ? AND c.field_name = 'performers'
		AND c.scene_id IN (SELECT jsonb_array_elements_text(CAST(? AS jsonb))) ORDER BY c.id`), library, scenes)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cast portablePerformerCast
		var value, evidence string
		if err := rows.Scan(&cast.ID, &cast.SceneID, &cast.ProviderID, &value, &evidence,
			&cast.Digest, &cast.Confidence, &cast.Authority, &cast.ObservedAt, &cast.CreatedAt); err != nil {
			return err
		}
		cast.Value, cast.Evidence = json.RawMessage(value), json.RawMessage(evidence)
		folds.Casts = append(folds.Casts, cast)
		providers[cast.ProviderID] = true
	}
	return rows.Err()
}

func (database *Database) exportPortableFoldOwnership(ctx context.Context, tx *sql.Tx, library, scenes string,
	folds *portablePerformerFolds, providers map[string]bool) error {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT o.target_id, o.entity_id, o.provider_id, o.active, o.created_at
		FROM metadata_provider_relationship_ownership o JOIN catalog_entities e ON e.id = o.entity_id
		JOIN scenes s ON s.id = o.target_id AND s.library_id = e.library_id
		WHERE e.library_id = ? AND e.kind = 'performer' AND o.target_kind = 'scene'
		AND o.target_id IN (SELECT jsonb_array_elements_text(CAST(? AS jsonb))) ORDER BY o.target_id, o.entity_id, o.provider_id`),
		library, scenes)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var ownership portablePerformerOwnership
		if err := rows.Scan(&ownership.SceneID, &ownership.EntityID, &ownership.Owner.ProviderID,
			&ownership.Owner.Active, &ownership.Owner.CreatedAt); err != nil {
			return err
		}
		folds.Ownership = append(folds.Ownership, ownership)
		providers[ownership.Owner.ProviderID] = true
	}
	return rows.Err()
}

func portablePerformerFoldConflicts(snapshot PortableCatalogSnapshot) []PortableCatalogImportConflict {
	folds := snapshot.PerformerFolds
	if folds == nil {
		return nil
	}
	sceneIDs, performerIDs := map[string]bool{}, map[string]bool{}
	for _, scene := range snapshot.Scenes {
		sceneIDs[scene.Scene.ID] = true
	}
	for _, entity := range snapshot.Entities {
		performerIDs[entity.Entity.ID] = entity.Entity.Kind == CatalogEntityPerformer
	}
	var conflicts []PortableCatalogImportConflict
	for _, id := range slices.Sorted(maps.Keys(folds.ProviderKeys)) {
		key := folds.ProviderKeys[id]
		if key == "" || len(key) > 120 || strings.TrimSpace(key) != key {
			conflicts = append(conflicts, PortableCatalogImportConflict{
				Kind: "performer_fold_provider", ID: id, Reason: "invalid provider key",
			})
		}
	}
	for _, cast := range folds.Casts {
		if !sceneIDs[cast.SceneID] || folds.ProviderKeys[cast.ProviderID] == "" {
			conflicts = append(conflicts, PortableCatalogImportConflict{
				Kind: "performer_cast", ID: cast.ID, Reason: fmt.Sprintf("unknown scene or provider in cast (%s, %s)", cast.SceneID, cast.ProviderID),
			})
		}
	}
	for _, ownership := range folds.Ownership {
		if !sceneIDs[ownership.SceneID] || !performerIDs[ownership.EntityID] || folds.ProviderKeys[ownership.Owner.ProviderID] == "" {
			conflicts = append(conflicts, PortableCatalogImportConflict{
				Kind: "performer_credit_ownership", ID: ownership.EntityID,
				Reason: fmt.Sprintf("unknown scene, performer or provider in credit ownership (%s, %s, %s)",
					ownership.SceneID, ownership.EntityID, ownership.Owner.ProviderID),
			})
		}
	}
	for _, correction := range folds.Corrections {
		for _, suppression := range correction.Suppressions {
			// A missing retained performer is revalidated as evidence on import.
			if !sceneIDs[suppression.SceneID] || !performerIDs[suppression.EntityID] || folds.ProviderKeys[suppression.ProviderID] == "" {
				conflicts = append(conflicts, PortableCatalogImportConflict{
					Kind: "performer_scene_suppression", ID: correction.ID,
					Reason: fmt.Sprintf("unknown scene, performer or provider in suppression (%s, %s, %s)",
						suppression.SceneID, suppression.EntityID, suppression.ProviderID),
				})
			}
			if correction.ReversedAt != "" {
				conflicts = append(conflicts, PortableCatalogImportConflict{
					Kind: "performer_scene_suppression", ID: correction.ID, Reason: "a reversed correction has an active suppression",
				})
			}
		}
	}
	return conflicts
}

func (database *Database) importPortablePerformerFoldsTx(ctx context.Context, tx *sql.Tx, libraryID string,
	snapshot PortableCatalogSnapshot) error {
	folds := snapshot.PerformerFolds
	if folds == nil {
		return nil
	}
	providers := map[string]string{}
	now := time.Now().UTC()
	for _, id := range slices.Sorted(maps.Keys(folds.ProviderKeys)) {
		providerID, err := database.portableFoldProviderTx(ctx, tx, libraryID, folds.ProviderKeys[id], now)
		if err != nil {
			return err
		}
		providers[id] = providerID
	}
	for _, cast := range folds.Casts {
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO scene_provider_metadata_claims
			(id, scene_id, provider_id, field_name, value_json, evidence_json, evidence_digest, confidence, authority, observed_at, created_at)
			VALUES (?, ?, ?, 'performers', ?, ?, ?, ?, ?, ?, ?)`), cast.ID, cast.SceneID, providers[cast.ProviderID],
			string(cast.Value), string(cast.Evidence), cast.Digest, cast.Confidence, cast.Authority, cast.ObservedAt, cast.CreatedAt); err != nil {
			return fmt.Errorf("import performer cast: %w", err)
		}
	}
	for _, ownership := range folds.Ownership {
		ownership.Owner.ProviderID = providers[ownership.Owner.ProviderID]
		if err := database.putFoldCreditOwnerTx(ctx, tx, ownership.SceneID, ownership.EntityID, ownership.Owner); err != nil {
			return fmt.Errorf("import performer credit ownership: %w", err)
		}
	}
	for _, correction := range folds.Corrections {
		evidence := remapPortableFoldEvidence(correction.Evidence, providers)
		reversals := slices.Clone(correction.Reversals)
		for index := range reversals {
			if mapped := providers[reversals[index].ProviderID]; mapped != "" {
				reversals[index].ProviderID = mapped
			}
		}
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO performer_identity_corrections
			(id, library_id, source_id, destination_id, evidence_json, occurred_at, reversed_at, scene_reversals_json)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`), correction.ID, libraryID, correction.SourceID, correction.RetainedID,
			string(mustMetadataJSON(evidence)), correction.OccurredAt, correction.ReversedAt,
			string(mustMetadataJSON(append([]performerSceneReversal{}, reversals...)))); err != nil {
			return fmt.Errorf("import performer scene correction: %w", err)
		}
		for _, suppression := range correction.Suppressions {
			suppression.ProviderID = providers[suppression.ProviderID]
			// A missing retained performer is invalid evidence and will be
			// recorded as an automatic reversal by the same check as a refresh.
			if err := database.insertPerformerSceneSuppressionTx(ctx, tx, libraryID,
				storedPerformerSceneSuppression{performerSceneSuppression: suppression, CorrectionID: correction.ID}); err != nil {
				return fmt.Errorf("import performer scene suppression: %w", err)
			}
		}
	}
	return database.revalidatePerformerSuppressionsTx(ctx, tx, libraryID, "TRUE")
}

func remapPortableFoldEvidence(evidence PerformerIdentityCorrection, providers map[string]string) PerformerIdentityCorrection {
	evidence.SceneSuppressions = slices.Clone(evidence.SceneSuppressions)
	for index, row := range evidence.SceneSuppressions {
		if mapped := providers[row.ProviderID]; mapped != "" {
			evidence.SceneSuppressions[index].ProviderID = mapped
		}
	}
	remapOwners := func(state performerCreditState) performerCreditState {
		state.Owners = slices.Clone(state.Owners)
		for index, owner := range state.Owners {
			state.Owners[index].ProviderID = providers[owner.ProviderID]
		}
		state.Owners = slices.DeleteFunc(state.Owners, func(owner performerCreditOwner) bool { return owner.ProviderID == "" })
		slices.SortFunc(state.Owners, func(a, b performerCreditOwner) int { return strings.Compare(a.ProviderID, b.ProviderID) })
		return state
	}
	evidence.Credits = slices.Clone(evidence.Credits)
	for index, credit := range evidence.Credits {
		evidence.Credits[index].Before = remapOwners(credit.Before)
		evidence.Credits[index].After = remapOwners(credit.After)
	}
	return evidence
}

// Import only the provider's key. An existing connection keeps its policy.
// A new record can hold imported observations but has no outbound access.
func (database *Database) portableFoldProviderTx(ctx context.Context, tx *sql.Tx, library, key string, now time.Time) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, database.bind(`SELECT id FROM metadata_providers WHERE library_id = ? AND provider_key = ?`),
		library, key).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	id, err = newUUIDv7()
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, database.bind(`INSERT INTO metadata_providers
		(id, library_id, provider_key, name, provider_version, endpoint, secret_reference, allowed_fields_json, enabled,
		outbound_enabled, include_drafts, include_fingerprints, timeout_ms, max_retries, max_result_bytes, created_at, updated_at)
		VALUES (?, ?, ?, ?, '1', '', '', '["performers"]', TRUE, FALSE, FALSE, FALSE, 5000, 0, 65536, ?, ?)
		ON CONFLICT (library_id, provider_key) DO NOTHING`), id, library, key, key, formatTime(now), formatTime(now))
	if err != nil {
		return "", fmt.Errorf("create inbound performer evidence provider: %w", err)
	}
	err = tx.QueryRowContext(ctx, database.bind(`SELECT id FROM metadata_providers WHERE library_id = ? AND provider_key = ?`),
		library, key).Scan(&id)
	return id, err
}
