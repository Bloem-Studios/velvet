package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Version 5 records each new performer's studio network. The apply recomputes the
// records and compares them whole, so a version 4 file would fail at its first networked studio,
// possibly after earlier batches committed; it is refused up front instead.
const performerRepairVersion = 5
const performerRepairBatch = 100

type performerRepairSimulationKey struct{}

// PerformerIdentityRepairPreview is a reviewed, replayable repair report.
type PerformerIdentityRepairPreview struct {
	Version   int                     `json:"version"`
	LibraryID string                  `json:"libraryId"`
	Inputs    string                  `json:"inputs"`
	Digest    string                  `json:"digest"`
	Actions   []PerformerRepairAction `json:"actions"`
	Totals    PerformerRepairTotals   `json:"totals"`
	Top       []PerformerRepairImpact `json:"top50"`
}

type PerformerRepairAction struct {
	Kind       string                        `json:"kind"`
	Correction *PerformerIdentityCorrection  `json:"correction,omitempty"`
	Split      *PerformerRepairSplit         `json:"split,omitempty"`
	Proposals  []PerformerIdentityCorrection `json:"proposals,omitempty"`
}

type PerformerRepairSplit struct {
	Plan            PerformerSplitPlan        `json:"plan"`
	NewEntities     []string                  `json:"newEntities,omitempty"`
	Credits         []performerCreditChange   `json:"credits,omitempty"`
	NameOnlyRecords []PerformerNameOnlyRecord `json:"nameOnlyRecords,omitempty"`
	NameOnlyReviews []PerformerNameOnlyReview `json:"nameOnlyReviews,omitempty"`
	// ProposedPeople, on a split proposal, are the StashDB IDs its Match Review card names. An
	// ambiguous plan has no groups, so they are what tells two proposals for a record apart when
	// approved actions are matched. The exact apply does not read them: it writes the
	// card from the record as it finds it.
	ProposedPeople []string `json:"proposedPeople,omitempty"`
}

type PerformerRepairTotals struct {
	PastSplits                  int `json:"pastSplits"`
	DoubleCreditScenes          int `json:"doubleCreditScenes"`
	DoubleCreditScenesRemaining int `json:"doubleCreditScenesRemaining"`
	MajorityRehomes             int `json:"majorityRehomes"`
	MajorityAgreeingScenes      int `json:"majorityAgreeingScenes"`
	MajorityContradictingScenes int `json:"majorityContradictingScenes"`
	MajorityUnconfirmedScenes   int `json:"majorityUnconfirmedScenes"`
	SceneRuleFolds              int `json:"sceneRuleFolds"`
	SceneRuleScenes             int `json:"sceneRuleScenes"`
	SceneRuleRecords            int `json:"sceneRuleRecords"`
	SceneRuleProposalsClosed    int `json:"sceneRuleProposalsClosed"`
	Examined                    int `json:"examined"`
	NameOnlyExamined            int `json:"nameOnlyExamined"`
	NameOnlyIDsDetached         int `json:"nameOnlyIdsDetached"`
	NameOnlyRecordsCreated      int `json:"nameOnlyRecordsCreated"`
	NameOnlyScenesMoved         int `json:"nameOnlyScenesMoved"`
	NameOnlyStudioMergesAvoided int `json:"nameOnlyStudioMergesAvoided"`
	NameOnlyReviewSuggestions   int `json:"nameOnlyReviewSuggestions"`
	NameOnlyFullNameIDsSkipped  int `json:"nameOnlyFullNameIdsSkipped"`
	CreditsAdded                int `json:"creditsAdded"`
	CreditsRemoved              int `json:"creditsRemoved"`
	OwnershipChanges            int `json:"ownershipChanges"`
	StaleIDsDetached            int `json:"staleIdsDetached"`
	IDsRehomed                  int `json:"idsRehomed"`
	RecordsRetired              int `json:"recordsRetired"`
	Splits                      int `json:"splits"`
	Proposals                   int `json:"proposals"`
}

type PerformerRepairImpact struct {
	EntityID string `json:"entityId"`
	Name     string `json:"name"`
	Scenes   int    `json:"scenes"`
}

type PerformerRepairApplied struct {
	Digest   string   `json:"digest"`
	Actions  int      `json:"actionsApplied"`
	EventIDs []string `json:"eventIds"`
}

// Valid reports whether the preview is one ApplyRepair accepts: this version's, with inputs, and
// unchanged since it was written (its digest matches its contents).
func (preview PerformerIdentityRepairPreview) Valid() bool {
	return preview.Version == performerRepairVersion && preview.Digest == preview.checksum() && preview.Inputs != ""
}

func (preview PerformerIdentityRepairPreview) checksum() string {
	preview.Digest = ""
	encoded, _ := json.Marshal(preview)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

// PreviewRepair simulates the repair under the library identity lock and rolls back the
// transaction. Only the report leaves the transaction.
func (maintenance *PerformerIdentityMaintenance) PreviewRepair(ctx context.Context, libraryID string) (PerformerIdentityRepairPreview, error) {
	preview := PerformerIdentityRepairPreview{Version: performerRepairVersion, LibraryID: libraryID,
		Actions: []PerformerRepairAction{}, Top: []PerformerRepairImpact{}}
	if err := maintenance.Alone(ctx); err != nil {
		return preview, err
	}
	database := maintenance.database
	if _, err := database.GetLibrary(ctx, libraryID); err != nil {
		return preview, err
	}
	tx, err := database.sql.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return preview, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.lockLibraryIdentitiesTx(ctx, tx, libraryID); err != nil {
		return preview, err
	}
	if preview.Inputs, err = database.performerRepairInputsTx(ctx, tx, libraryID); err != nil {
		return preview, err
	}
	scope, overlaps, err := database.performerRepairScopeTx(ctx, tx, libraryID, &preview.Totals)
	if err != nil {
		return preview, err
	}
	ctx = context.WithValue(ctx, performerRepairSimulationKey{}, true)
	now := time.Now().UTC()
	for _, id := range slices.Sorted(maps.Keys(scope)) {
		plan, _, _, err := database.planPerformerSplitTx(ctx, tx, id, false)
		if err != nil {
			return preview, err
		}
		if plan.Splits() || len(plan.StaleIDs) > 0 {
			split, err := database.splitPerformerTx(ctx, tx, id, false, now)
			if err != nil {
				return preview, err
			}
			kind := "detach_stale_ids"
			if plan.Splits() {
				kind = "split"
				preview.Totals.Splits++
			}
			preview.Totals.StaleIDsDetached += len(plan.StaleIDs)
			preview.Actions = append(preview.Actions, PerformerRepairAction{Kind: kind,
				Split: &PerformerRepairSplit{Plan: plan, NewEntities: split.NewEntities, Credits: split.credits}})
			for _, newID := range split.NewEntities {
				scope[newID] = true
			}
			if len(plan.StaleIDs) > 0 && plan.Ambiguous {
				plan, _, _, err = database.planPerformerSplitTx(ctx, tx, id, false)
				if err != nil {
					return preview, err
				}
			}
		}
		if plan.Ambiguous {
			people, err := database.performerSplitProposalPeopleTx(ctx, tx, libraryID, id)
			if err != nil {
				return preview, err
			}
			preview.Actions = append(preview.Actions, PerformerRepairAction{Kind: "split_proposal",
				Split: &PerformerRepairSplit{Plan: plan, ProposedPeople: people}})
			preview.Totals.Proposals++
		}
	}
	for _, id := range slices.Sorted(maps.Keys(scope)) {
		for {
			corrections, err := database.repairRehomesTx(ctx, tx, id)
			if err != nil {
				return preview, err
			}
			next := slices.IndexFunc(corrections, func(correction PerformerIdentityCorrection) bool { return correction.Proposal == "" })
			if next < 0 {
				break
			}
			correction := corrections[next]
			action := PerformerRepairAction{Kind: "rehome", Correction: &correction}
			if _, err := database.applyPerformerRepairActionTx(ctx, tx, libraryID, action, now, nil); err != nil {
				return preview, err
			}
			preview.Actions = append(preview.Actions, action)
		}
	}
	for _, overlap := range overlaps {
		for {
			corrections, err := database.planStalePerformerCreditsTx(ctx, tx, overlap)
			if err != nil {
				return preview, err
			}
			if len(corrections) == 0 {
				break
			}
			action := PerformerRepairAction{Kind: "stale_credit", Correction: &corrections[0]}
			if _, err := database.applyPerformerRepairActionTx(ctx, tx, libraryID, action, now, nil); err != nil {
				return preview, err
			}
			preview.Actions = append(preview.Actions, action)
		}
	}
	matches, err := database.performerSceneMatchesTx(ctx, tx, libraryID, "")
	if err != nil {
		return preview, err
	}
	for _, match := range matches {
		correction, err := database.preparePerformerSceneFoldTx(ctx, tx, match)
		if err != nil {
			return preview, err
		}
		if correction == nil {
			continue
		}
		action := PerformerRepairAction{Kind: "scene_credit_fold", Correction: correction}
		if _, err := database.applyPerformerRepairActionTx(ctx, tx, libraryID, action, now, nil); err != nil {
			return preview, err
		}
		preview.Actions = append(preview.Actions, action)
	}
	beforeNameOnly := len(preview.Actions)
	if err := database.previewNameOnlyDetachesTx(ctx, tx, &preview, now); err != nil {
		return preview, err
	}
	remaining, err := database.performerCurrentOverlapsTx(ctx, tx, libraryID)
	if err != nil {
		return preview, err
	}
	doubleCreditScenes := map[string]bool{}
	for _, overlap := range remaining {
		doubleCreditScenes[overlap.scene] = true
	}
	// Detachments change which performers the cast IDs resolve to. Refresh
	// scene-rule matches on those scenes using the casts already in the plans.
	changedCasts := map[string][]performerCastObservation{}
	for _, action := range preview.Actions[beforeNameOnly:] {
		for _, group := range action.Split.Plan.Groups[1:] {
			for _, scene := range group.Scenes {
				changedCasts[scene] = action.Split.Plan.casts[scene]
			}
		}
	}
	if len(changedCasts) != 0 {
		matches = slices.DeleteFunc(matches, func(match performerSceneMatch) bool {
			_, changed := changedCasts[match.scene]
			return changed
		})
		for scene := range doubleCreditScenes {
			delete(changedCasts, scene)
		}
		refreshed, err := database.matchPerformerSceneCastsTx(ctx, tx, libraryID, "", changedCasts)
		if err != nil {
			return preview, err
		}
		matches = append(matches, refreshed...)
	}
	for _, match := range matches {
		if doubleCreditScenes[match.scene] {
			continue
		}
		linked, err := database.sceneRuleDoubleCreditTx(ctx, tx, match.scene, match.source.entity.ID, match.destination.entity.ID)
		if err != nil {
			return preview, err
		}
		if linked {
			doubleCreditScenes[match.scene] = true
		}
	}
	preview.Totals.DoubleCreditScenesRemaining = len(doubleCreditScenes)
	proposals := map[[2]string][]PerformerIdentityCorrection{}
	for _, id := range slices.Sorted(maps.Keys(scope)) {
		corrections, err := database.repairRehomesTx(ctx, tx, id)
		if err != nil {
			return preview, err
		}
		for _, correction := range corrections {
			if correction.Proposal != "" && correction.Proposal != "operator_separated" {
				pair := [2]string{correction.SourceID, correction.DestinationID}
				proposals[pair] = append(proposals[pair], correction)
			}
		}
	}
	for _, pair := range slices.SortedFunc(maps.Keys(proposals), comparePerformerRepairPair) {
		preview.Actions = append(preview.Actions, PerformerRepairAction{Kind: "rehome_proposal", Proposals: proposals[pair]})
		preview.Totals.Proposals++
	}
	preview.Totals.Examined = len(scope)
	if err := maintenance.Alone(ctx); err != nil {
		return preview, err
	}
	preview.summarize()
	preview.Digest = preview.checksum()
	return preview, nil
}

// performerSplitProposalPeopleTx are the StashDB IDs a split review card for the record would
// name now (proposePerformerSplitReviewTx), sorted; none when its IDs do not conflict.
func (database *Database) performerSplitProposalPeopleTx(ctx context.Context, tx *sql.Tx, libraryID, entityID string) ([]string, error) {
	checked := database.checkPerformerProviderIDsTx(ctx, tx, libraryID, []string{entityID}, nil, nil)
	var conflict *PerformerProviderIDsError
	if !errors.As(checked, &conflict) {
		return nil, checked
	}
	return slices.Sorted(slices.Values(conflict.IDs)), nil
}

func comparePerformerRepairPair(a, b [2]string) int {
	if order := strings.Compare(a[0], b[0]); order != 0 {
		return order
	}
	return strings.Compare(a[1], b[1])
}

func (database *Database) repairRehomesTx(ctx context.Context, tx *sql.Tx, id string) ([]PerformerIdentityCorrection, error) {
	profile, err := database.performerProfileTx(ctx, tx, id)
	if errors.Is(err, ErrCatalogEntityNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return database.performerRehomesTx(ctx, tx, profile, "")
}

// ApplyRepair applies only the actions in the submitted preview. The input fingerprint and
// checkpoint advance in the same transaction as each batch, including when resuming.
func (maintenance *PerformerIdentityMaintenance) ApplyRepair(ctx context.Context,
	preview PerformerIdentityRepairPreview) (PerformerRepairApplied, error) {
	return maintenance.applyRepair(ctx, preview, nil, nil)
}

// applyRepair is ApplyRepair; applied, when given, learns each batch twice: the position in the
// preview of its first action and each of its actions' event IDs, first just before the batch
// commits (committed false) and again once it has (committed true). An error from the first call
// rolls the batch back; one from the second stops the apply with the batch committed and counted.
// Actions a resumed apply finds committed already are not reported to it. ends, when given, are where the batches end, ascending and
// ending with the preview's length, each batch at most performerRepairBatch actions; without them
// every batch is performerRepairBatch actions. A batch starts where the checkpoint says and ends
// at the first end past it, so a resumed apply of the same preview and ends commits the same
// batches.
func (maintenance *PerformerIdentityMaintenance) applyRepair(ctx context.Context,
	preview PerformerIdentityRepairPreview, ends []int, applied func(first int, eventIDs [][]string, committed bool) error) (PerformerRepairApplied, error) {
	result := PerformerRepairApplied{Digest: preview.Digest, EventIDs: []string{}}
	if !preview.Valid() {
		return result, errors.New("invalid performer identity repair preview")
	}
	for {
		if err := maintenance.Alone(ctx); err != nil {
			return result, err
		}
		next, err := maintenance.applyRepairBatch(ctx, preview, ends, applied)
		if next.Actions >= result.Actions {
			result = next
		}
		if err != nil {
			return result, err
		}
		if result.Actions == len(preview.Actions) {
			return result, nil
		}
	}
}

func (maintenance *PerformerIdentityMaintenance) applyRepairBatch(ctx context.Context,
	preview PerformerIdentityRepairPreview, ends []int, applied func(first int, eventIDs [][]string, committed bool) error) (PerformerRepairApplied, error) {
	database := maintenance.database
	result := PerformerRepairApplied{Digest: preview.Digest, EventIDs: []string{}}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.lockLibraryIdentitiesTx(ctx, tx, preview.LibraryID); err != nil {
		return result, err
	}
	var previous, events string
	err = tx.QueryRowContext(ctx, database.bind(`SELECT next_action, inputs, events_json FROM performer_identity_repairs
		WHERE id = ? AND library_id = ?`), preview.Digest, preview.LibraryID).Scan(&result.Actions, &previous, &events)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		previous = preview.Inputs
	case err != nil:
		return result, err
	default:
		if err := json.Unmarshal([]byte(events), &result.EventIDs); err != nil {
			return result, err
		}
		if result.Actions == len(preview.Actions) {
			return result, nil
		}
	}
	inputs, err := database.performerRepairInputsTx(ctx, tx, preview.LibraryID)
	if err != nil {
		return result, err
	}
	if changed := ChangedPerformerIdentityInputs(previous, inputs); len(changed) != 0 {
		return result, &PerformerIdentityInputsChangedError{Changed: changed}
	}
	if len(preview.Actions) == 0 {
		return result, nil
	}
	now := time.Now().UTC()
	last := min(result.Actions+performerRepairBatch, len(preview.Actions))
	if at := slices.IndexFunc(ends, func(end int) bool { return end > result.Actions }); at >= 0 {
		last = min(ends[at], last)
	}
	batch := preview.Actions[result.Actions:last]
	var studios nameOnlySceneStudios
	scenes := map[string]bool{}
	for _, action := range batch {
		if action.Kind == performerNameOnlyDetach && action.Split != nil {
			for _, group := range action.Split.Plan.Groups {
				for _, scene := range group.Scenes {
					scenes[scene] = true
				}
			}
		}
	}
	if len(scenes) > 0 {
		studios, err = database.nameOnlySceneStudiosTx(ctx, tx, preview.LibraryID, slices.Sorted(maps.Keys(scenes)))
		if err != nil {
			return result, err
		}
	}
	batchEvents := slices.Clone(result.EventIDs)
	actionEvents := make([][]string, 0, len(batch))
	for _, action := range batch {
		ids, err := database.applyPerformerRepairActionTx(ctx, tx, preview.LibraryID, action, now, studios)
		if err != nil {
			return result, err
		}
		batchEvents = append(batchEvents, ids...)
		actionEvents = append(actionEvents, ids)
	}
	if last < len(preview.Actions) {
		inputs, err = database.performerRepairInputsTx(ctx, tx, preview.LibraryID)
		if err != nil {
			return result, err
		}
	}
	if err := maintenance.Alone(ctx); err != nil {
		return result, err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO performer_identity_repairs
		(id, library_id, next_action, inputs, events_json) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET next_action = EXCLUDED.next_action, inputs = EXCLUDED.inputs,
		events_json = EXCLUDED.events_json`), preview.Digest, preview.LibraryID, last, inputs,
		string(mustMetadataJSON(batchEvents))); err != nil {
		return result, err
	}
	first := result.Actions
	if applied != nil {
		if err := applied(first, actionEvents, false); err != nil {
			return result, fmt.Errorf("record the batch before its commit: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	result.Actions, result.EventIDs = last, batchEvents
	if applied != nil {
		if err := applied(first, actionEvents, true); err != nil {
			return result, fmt.Errorf("a batch committed, but recording it failed: %w", err)
		}
	}
	return result, nil
}

func (database *Database) applyPerformerRepairActionTx(ctx context.Context, tx *sql.Tx, libraryID string,
	action PerformerRepairAction, now time.Time, studios nameOnlySceneStudios) ([]string, error) {
	switch action.Kind {
	case "split", "detach_stale_ids", "split_proposal":
		if action.Split == nil {
			return nil, errors.New("reviewed repair action is missing its split plan")
		}
		id := action.Split.Plan.EntityID
		plan, _, _, err := database.planPerformerSplitTx(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		if string(mustMetadataJSON(plan)) != string(mustMetadataJSON(action.Split.Plan)) {
			return nil, fmt.Errorf("performer split for %s changed since preview", id)
		}
		if action.Kind == "split_proposal" {
			return nil, database.proposePerformerSplitReviewTx(ctx, tx, id)
		}
		split, err := database.splitPerformerWithIDsTx(ctx, tx, id, false, now, action.Split.NewEntities)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(split.NewEntities, action.Split.NewEntities) ||
			string(mustMetadataJSON(split.credits)) != string(mustMetadataJSON(action.Split.Credits)) {
			return nil, fmt.Errorf("performer split credits for %s changed since preview", id)
		}
		return append(split.CorrectionIDs, split.EventIDs...), nil
	case performerNameOnlyDetach:
		if action.Split == nil {
			return nil, errors.New("reviewed provider-ID detachment is missing its split plan")
		}
		entity, err := database.getCatalogEntityTx(ctx, tx, action.Split.Plan.EntityID)
		if err != nil {
			return nil, err
		}
		byEntity, err := database.nameOnlyAliasesTx(ctx, tx, libraryID, entity.ID)
		if err != nil {
			return nil, err
		}
		aliases := byEntity[entity.ID]
		evidence, err := database.nameOnlyEvidenceTx(ctx, tx, libraryID, entity.ID, byEntity)
		if err != nil {
			return nil, err
		}
		held := newSplitHeldIDs(aliases)
		plan, claims, _, _, err := database.planNameOnlyDetachTx(ctx, tx, entity, aliases, held, evidence.connections(entity.ID, aliases, held), evidence, studios)
		if err != nil {
			return nil, err
		}
		if !plan.Splits() || string(mustMetadataJSON(plan)) != string(mustMetadataJSON(action.Split.Plan)) {
			return nil, errors.New("name-only detachment changed since preview")
		}
		split, err := database.applyPerformerSplitPlanTx(ctx, tx, entity, plan, claims, "", performerNameOnlySplitReason,
			performerNameOnlyDetach, now, action.Split.NewEntities)
		if err != nil {
			return nil, err
		}
		if !slices.Equal(split.NewEntities, action.Split.NewEntities) ||
			string(mustMetadataJSON(split.credits)) != string(mustMetadataJSON(action.Split.Credits)) {
			return nil, errors.New("name-only detachment credits changed since preview")
		}
		if string(mustMetadataJSON(studios.records(action.Split))) != string(mustMetadataJSON(action.Split.NameOnlyRecords)) {
			return nil, errors.New("name-only detachment studios changed since preview")
		}
		events := make(map[string]string, len(split.NewEntities))
		for index, id := range split.NewEntities {
			events[id] = split.EventIDs[index]
		}
		if err := database.proposeNameOnlyReviewsTx(ctx, tx, action.Split.NameOnlyReviews, events, now); err != nil {
			return nil, err
		}
		return split.EventIDs, nil
	case "rehome", "stale_credit", "scene_credit_fold":
		if action.Correction == nil {
			return nil, errors.New("reviewed repair action is missing its correction")
		}
		c := *action.Correction
		for _, change := range c.Credits {
			live, err := database.performerCreditTx(ctx, tx, change.SceneID, change.EntityID)
			if err != nil {
				return nil, err
			}
			if !live.equal(change.Before) {
				return nil, fmt.Errorf("performer credit %s on scene %s changed since preview", change.EntityID, change.SceneID)
			}
		}
		id, err := database.applyPerformerCorrectionTx(ctx, tx, libraryID, c, now)
		if err == nil && action.Kind == "rehome" {
			err = database.settlePerformerRehomeProposalTx(ctx, tx, c.SourceID, c.DestinationID, now)
		}
		return []string{id}, err
	case "rehome_proposal":
		if len(action.Proposals) == 0 {
			return nil, errors.New("reviewed repair action is missing its proposals")
		}
		if err := database.proposePerformerRehomesTx(ctx, tx, action.Proposals, now); err != nil {
			return nil, err
		}
		// One reviewed pair of the source's moves: only the cards from a record that no longer
		// holds these IDs are out of date here.
		var ids []catalogMergeAlias
		for _, proposal := range action.Proposals {
			ids = append(ids, proposal.Aliases...)
		}
		source := action.Proposals[0].SourceID
		return nil, database.prunePerformerRehomesTx(ctx, tx, libraryID, ids, func(move PerformerIdentityCorrection) bool {
			return move.SourceID == source
		}, now)
	default:
		return nil, fmt.Errorf("unknown performer identity repair action %q", action.Kind)
	}
}

func (preview *PerformerIdentityRepairPreview) summarize() {
	impact := map[string]map[string]bool{}
	names := map[string]string{}
	foldedScenes, foldedRecords := map[string]bool{}, map[string]bool{}
	detachedScenes := map[string]bool{}
	for _, action := range preview.Actions {
		var credits []performerCreditChange
		switch {
		case action.Correction != nil:
			correction := action.Correction
			credits = correction.Credits
			names[correction.SourceID], names[correction.DestinationID] = correction.SourceName, correction.DestinationName
			if len(correction.Aliases) > 0 {
				preview.Totals.IDsRehomed++
			}
			if correction.Majority {
				preview.Totals.MajorityRehomes++
				preview.Totals.MajorityAgreeingScenes += len(correction.Agreeing)
				preview.Totals.MajorityContradictingScenes += len(correction.Contradicting)
				preview.Totals.MajorityUnconfirmedScenes += len(correction.Unconfirmed)
			}
			folds := correction.FoldedContradictions
			if correction.Rule == performerSceneCreditRule {
				folds = correction.Agreeing
				preview.Totals.SceneRuleProposalsClosed += len(correction.ClosedProposals)
			}
			for _, fold := range folds {
				preview.Totals.SceneRuleFolds++
				foldedScenes[fold.SceneID] = true
				foldedRecords[correction.SourceID], foldedRecords[correction.DestinationID] = true, true
			}
			if correction.RetireSource {
				preview.Totals.RecordsRetired++
			}
		case action.Split != nil:
			credits = action.Split.Credits
			for i, group := range action.Split.Plan.Groups {
				if i == 0 {
					names[action.Split.Plan.EntityID] = group.Name
				} else {
					names[action.Split.NewEntities[i-1]] = group.Name
					if action.Kind == performerNameOnlyDetach {
						preview.Totals.NameOnlyRecordsCreated++
						preview.Totals.NameOnlyIDsDetached += len(group.IDs)
					}
				}
			}
		}
		for _, change := range credits {
			if action.Kind == performerNameOnlyDetach && change.Before.Position == nil && change.After.Position != nil {
				detachedScenes[change.SceneID] = true
			}
			if impact[change.EntityID] == nil {
				impact[change.EntityID] = map[string]bool{}
			}
			impact[change.EntityID][change.SceneID] = true
			switch {
			case change.Before.Position == nil && change.After.Position != nil:
				preview.Totals.CreditsAdded++
			case change.Before.Position != nil && change.After.Position == nil:
				preview.Totals.CreditsRemoved++
			}
			if !slices.Equal(change.Before.Owners, change.After.Owners) {
				preview.Totals.OwnershipChanges++
			}
		}
	}
	preview.Totals.NameOnlyScenesMoved = len(detachedScenes)
	preview.Totals.SceneRuleScenes = len(foldedScenes)
	preview.Totals.SceneRuleRecords = len(foldedRecords)
	for id, scenes := range impact {
		preview.Top = append(preview.Top, PerformerRepairImpact{EntityID: id, Name: names[id], Scenes: len(scenes)})
	}
	slices.SortFunc(preview.Top, func(a, b PerformerRepairImpact) int {
		if a.Scenes != b.Scenes {
			return b.Scenes - a.Scenes
		}
		return strings.Compare(a.EntityID, b.EntityID)
	})
	preview.Top = preview.Top[:min(50, len(preview.Top))]
}
