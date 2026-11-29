package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Applying approved repair actions. A preview takes a long time with Core stopped,
// and its review takes longer, so by the time a preview is approved the library has nearly always
// changed and ApplyRepair refuses it. ApplyApprovedRepair instead plans the repair again, in the
// same stop, and applies only the fresh actions an administrator approved: a fresh action is
// approved when an approved preview holds an action with the same substance (performerRepairKey).
// It applies the fresh actions, never the approved ones, so claim IDs and the rows each action
// checks are the library's current ones, and it applies them through ApplyRepair, with its input
// fingerprint, checkpoints, events and undo. Every fresh action that is not applied is written to
// a new preview for the next review. The planning itself is PreviewRepair's, unchanged: this only
// chooses which planned actions are applied.

// Reasons an action is held back.
const (
	// PerformerRepairNotApproved is a fresh action no approved preview holds: new, or changed in
	// substance since the approved preview.
	PerformerRepairNotApproved = "not_approved"
	// PerformerRepairDuplicateKey is a fresh action that shares its substance with another fresh
	// action, so an approval cannot say which of them it was for.
	PerformerRepairDuplicateKey = "duplicate_in_fresh_plan"
	// PerformerRepairLinkedToHeldBack is an approved action linked to a held-back action (see
	// performerRepairLinks): it is held back with it.
	PerformerRepairLinkedToHeldBack = "linked_to_held_back"
	// PerformerRepairRehearsalFailed is an approved action whose own checks failed when the
	// actions to apply were rehearsed without the held-back ones.
	PerformerRepairRehearsalFailed = "rehearsal_failed"
	// PerformerRepairApplyFailed is an approved action the apply did not commit: the apply stopped
	// (its rehearsal or a batch failed, or the library changed) before the action's batch
	// committed. The actions committed before it stay applied.
	PerformerRepairApplyFailed = "apply_failed"
)

// Reasons for an approved action the fresh plan no longer has, from an earlier run's progress
// journal (PerformerRepairApprovedOptions.Earlier).
const (
	// PerformerRepairAlreadyApplied is one an earlier run that stopped before writing its report
	// committed, as its progress journal records.
	PerformerRepairAlreadyApplied = "already_applied"
	// PerformerRepairCommitUnrecorded is one an earlier run was committing when it stopped: its
	// journal records the batch and its event IDs, but not whether the commit finished.
	PerformerRepairCommitUnrecorded = "commit_unrecorded"
)

// PerformerRepairGroupPartlyApplied marks an applied action whose linked group has an action the
// apply did not commit (apply_failed): a group larger than one batch, applied over several, whose
// later batch failed. The group did not apply whole.
const PerformerRepairGroupPartlyApplied = "group_partly_applied"

// performerSceneCreditFold is the kind of a scene-rule credit fold.
const performerSceneCreditFold = "scene_credit_fold"

// PerformerRepairApprovedItem is one action of an approved apply's report.
type PerformerRepairApprovedItem struct {
	// Index is the action's position in the fresh plan; for a dropped action, in its approved
	// preview.
	Index int    `json:"index"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// Key is the action's substance, as matched.
	Key string `json:"key"`
	// Approved is the digest of the approved preview that holds the action, when one does.
	Approved string `json:"approvedDigest,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// BlockedBy, on a linked action, are the fresh plan positions of the actions of its linked
	// group that were held back for a reason of their own.
	BlockedBy []int `json:"blockedBy,omitempty"`
	// EventIDs, on an applied action, are the events --undo-repair-event undoes it by.
	EventIDs []string `json:"eventIds,omitempty"`
	// GroupApplyFailed, on an applied action, are the fresh plan positions of the actions of its
	// linked group the apply did not commit; Reason is then group_partly_applied.
	GroupApplyFailed []int `json:"groupApplyFailed,omitempty"`
	// Journal, on an already_applied or commit_unrecorded action, is the progress journal of the
	// earlier run that records it.
	Journal string `json:"journal,omitempty"`
}

// PerformerRepairBatchProgress is one batch of an approved apply, about to commit or committed:
// its actions, each with its fresh plan position, kind, label, substance key, approved digest and
// event IDs.
type PerformerRepairBatchProgress struct {
	// Committed is false just before the batch commits and true once it has.
	Committed     bool                          `json:"committed"`
	FreshDigest   string                        `json:"freshDigest"`
	AppliedDigest string                        `json:"appliedDigest"`
	Actions       []PerformerRepairApprovedItem `json:"actions"`
}

// PerformerRepairApprovedOptions are what an approved apply records as it goes and knows of
// earlier runs.
type PerformerRepairApprovedOptions struct {
	// Progress, when set, learns each batch just before it commits and again right after, before
	// the next batch starts. An error before the commit rolls the batch back and stops the apply;
	// one after it stops the apply with the batch committed and reported as applied.
	Progress func(PerformerRepairBatchProgress) error
	// Earlier are actions earlier runs' progress journals record, each with its Key, EventIDs,
	// Journal and Reason: already_applied when the journal records its batch committed,
	// commit_unrecorded when it records only that the batch was about to commit. An approved
	// action the fresh plan no longer has whose key one of them holds is reported with that
	// reason, its events and journal: already_applied ones apart from the dropped ones,
	// commit_unrecorded ones among them. already_applied wins over commit_unrecorded; otherwise
	// the last one counts.
	Earlier []PerformerRepairApprovedItem
}

// PerformerRepairApprovedCounts counts an approved apply's actions.
type PerformerRepairApprovedCounts struct {
	Approved int `json:"approved"`
	Fresh    int `json:"fresh"`
	Matched  int `json:"matched"`
	Applied  int `json:"applied"`
	// PartlyApplied counts the applied actions whose linked group did not apply whole.
	PartlyApplied int `json:"partlyApplied"`
	// AlreadyApplied counts the approved actions the fresh plan no longer has that an earlier run's
	// progress journal records as committed.
	AlreadyApplied int `json:"alreadyApplied"`
	Dropped        int `json:"dropped"`
	HeldBack       int `json:"heldBack"`
}

// PerformerRepairApprovedResult is what ApplyApprovedRepair did.
type PerformerRepairApprovedResult struct {
	LibraryID       string   `json:"libraryId"`
	ApprovedDigests []string `json:"approvedDigests"`
	// FreshDigest is the digest of the plan made in this run.
	FreshDigest string `json:"freshDigest"`
	// AppliedDigest is the digest of the preview of the applied actions, which ApplyRepair
	// checkpoints under; empty when nothing was applied.
	AppliedDigest string                        `json:"appliedDigest,omitempty"`
	Counts        PerformerRepairApprovedCounts `json:"counts"`
	Applied       []PerformerRepairApprovedItem `json:"applied"`
	// AlreadyApplied are the approved actions the fresh plan no longer has because an earlier run
	// that stopped committed them (PerformerRepairApprovedOptions.Earlier).
	AlreadyApplied []PerformerRepairApprovedItem `json:"alreadyApplied"`
	Dropped        []PerformerRepairApprovedItem `json:"dropped"`
	HeldBack       []PerformerRepairApprovedItem `json:"heldBack"`
	EventIDs       []string                      `json:"eventIds"`
	// HeldBackPreview holds exactly the held-back actions, in plan order, for the next review.
	HeldBackPreview PerformerIdentityRepairPreview `json:"-"`
}

// ApplyApprovedRepair plans the library's repair again and applies the fresh actions the
// approved previews approve, all with the tool alone connected. It refuses, before planning, an
// approved preview that ApplyRepair would refuse (another version, or a digest that does not
// match its contents) or that is another library's. When no fresh action is approved, it applies
// nothing. An error after planning comes with the result so far, FreshDigest set: its applied
// actions are only those whose batch committed, and every other approved action is held back.
func (maintenance *PerformerIdentityMaintenance) ApplyApprovedRepair(ctx context.Context, libraryID string,
	approved []PerformerIdentityRepairPreview) (PerformerRepairApprovedResult, error) {
	return maintenance.ApplyApprovedRepairWith(ctx, libraryID, approved, PerformerRepairApprovedOptions{})
}

// ApplyApprovedRepairWith is ApplyApprovedRepair with options: it tells opts.Progress each batch
// just before and right after it commits, and reports the approved actions the fresh plan no
// longer has against what opts.Earlier records.
func (maintenance *PerformerIdentityMaintenance) ApplyApprovedRepairWith(ctx context.Context, libraryID string,
	approved []PerformerIdentityRepairPreview, opts PerformerRepairApprovedOptions) (PerformerRepairApprovedResult, error) {
	result := PerformerRepairApprovedResult{LibraryID: libraryID, ApprovedDigests: []string{},
		Applied: []PerformerRepairApprovedItem{}, AlreadyApplied: []PerformerRepairApprovedItem{}, Dropped: []PerformerRepairApprovedItem{},
		HeldBack: []PerformerRepairApprovedItem{}, EventIDs: []string{}}
	if err := CheckApprovedPerformerRepairs(libraryID, approved); err != nil {
		return result, err
	}
	fresh, err := maintenance.PreviewRepair(ctx, libraryID)
	if err != nil {
		return result, fmt.Errorf("plan the repair again: %w", err)
	}
	// The fresh plan is applied as if it had been written and read back, as --apply-repair-preview
	// reads its file.
	if fresh, err = roundTripPerformerRepairPreview(fresh); err != nil {
		return result, err
	}
	selection, err := SelectApprovedPerformerRepairActions(fresh, approved)
	if err != nil {
		return result, err
	}
	selection.earlier = performerRepairEarlierByKey(opts.Earlier)
	// Each failed rehearsal holds back at least one more action, so this ends.
	for {
		failed, failure, err := maintenance.rehearsePerformerRepairActions(ctx, fresh, selection.batches())
		if err != nil {
			err = fmt.Errorf("rehearse the approved actions: %w", err)
			selection.failApply(nil, err)
			return selection.result(fresh, nil), err
		}
		if failed < 0 {
			break
		}
		selection.holdGroup(failed, PerformerRepairRehearsalFailed, failure.Error())
	}
	if len(selection.Apply) == 0 {
		return selection.result(fresh, nil), nil
	}
	return maintenance.applyApprovedSelection(ctx, fresh, &selection, opts.Progress)
}

// applyApprovedSelection applies the selection's actions through ApplyRepair, in the selection's
// batches, and reports as applied only the actions whose batch committed: when the apply stops,
// every action it did not commit is held back as apply_failed, with the error, and is in the
// held-back preview. record, when set, learns each batch just before it commits and right after
// (PerformerRepairApprovedOptions.Progress).
func (maintenance *PerformerIdentityMaintenance) applyApprovedSelection(ctx context.Context,
	fresh PerformerIdentityRepairPreview, selection *PerformerRepairSelection,
	record func(PerformerRepairBatchProgress) error) (PerformerRepairApprovedResult, error) {
	var positions, ends []int
	for _, batch := range selection.batches() {
		positions = append(positions, batch...)
		ends = append(ends, len(positions))
	}
	applying := performerRepairSubset(fresh, positions)
	committed := map[int][]string{}
	applied, err := maintenance.applyRepair(ctx, applying, ends, func(first int, events [][]string, done bool) error {
		batch := PerformerRepairBatchProgress{Committed: done, FreshDigest: fresh.Digest, AppliedDigest: applying.Digest,
			Actions: make([]PerformerRepairApprovedItem, 0, len(events))}
		for offset, ids := range events {
			position := positions[first+offset]
			if done {
				committed[position] = ids
			}
			action := fresh.Actions[position]
			batch.Actions = append(batch.Actions, PerformerRepairApprovedItem{Index: position, Kind: action.Kind,
				Label: performerRepairLabel(action), Key: selection.keys[position], Approved: selection.approved[position],
				EventIDs: slices.Clone(ids)})
		}
		if record == nil {
			return nil
		}
		return record(batch)
	})
	// A batch an earlier run of these same actions committed is reported by the checkpoint only:
	// that run's own progress journal holds its events.
	for index := range min(applied.Actions, len(positions)) {
		if _, ok := committed[positions[index]]; !ok {
			committed[positions[index]] = []string{}
		}
	}
	if err != nil {
		err = fmt.Errorf("apply the approved actions (%d of %d committed): %w", len(committed), len(positions), err)
		selection.failApply(committed, err)
	}
	result := selection.result(fresh, committed)
	if len(committed) > 0 {
		result.AppliedDigest = applying.Digest
	}
	result.EventIDs = append([]string{}, applied.EventIDs...)
	return result, err
}

// CheckApprovedPerformerRepairs refuses approved previews ApplyApprovedRepair cannot use: none,
// one ApplyRepair would refuse, another library's, or one with an action of an unknown kind or
// two actions of the same substance.
func CheckApprovedPerformerRepairs(libraryID string, approved []PerformerIdentityRepairPreview) error {
	if len(approved) == 0 {
		return errors.New("no approved repair preview")
	}
	for i, preview := range approved {
		if preview.Version != performerRepairVersion {
			return fmt.Errorf("approved preview %d is version %d, not %d: run --repair-preview again", i+1,
				preview.Version, performerRepairVersion)
		}
		if !preview.Valid() {
			return fmt.Errorf("approved preview %d does not match its digest or has no inputs", i+1)
		}
		if preview.LibraryID != libraryID {
			return fmt.Errorf("approved preview %d belongs to another library", i+1)
		}
		seen := map[string]bool{}
		for _, action := range preview.Actions {
			key, err := performerRepairKey(action)
			if err != nil {
				return fmt.Errorf("approved preview %d: %w", i+1, err)
			}
			if seen[key] {
				return fmt.Errorf("approved preview %d has two actions with the same substance", i+1)
			}
			seen[key] = true
		}
	}
	return nil
}

// PerformerRepairSelection is which fresh actions an approved apply applies and why the others
// are held back. Making it reads no database.
type PerformerRepairSelection struct {
	// Apply are the fresh plan positions to apply, in plan order.
	Apply    []int
	keys     []string
	approved []string // approved digest per fresh action, "" when not approved
	reasons  []string // held-back reason per fresh action, "" when not held back
	details  []string
	groups   []int // linked group per fresh action
	digests  []string
	dropped  []PerformerRepairApprovedItem
	// earlier are the actions earlier runs' progress journals record, by key.
	earlier map[string]PerformerRepairApprovedItem
	counts  PerformerRepairApprovedCounts
}

// SelectApprovedPerformerRepairActions matches the fresh plan's actions with the approved
// previews' by substance and applies the dependency rule (performerRepairLinks). It checks the
// approved previews as ApplyApprovedRepair does.
func SelectApprovedPerformerRepairActions(fresh PerformerIdentityRepairPreview,
	approved []PerformerIdentityRepairPreview) (PerformerRepairSelection, error) {
	selection := PerformerRepairSelection{}
	if err := CheckApprovedPerformerRepairs(fresh.LibraryID, approved); err != nil {
		return selection, err
	}
	type approvedAction struct {
		index   int
		digest  string
		action  PerformerRepairAction
		matched bool
	}
	var order []string
	byKey := map[string]*approvedAction{}
	for _, preview := range approved {
		if !slices.Contains(selection.digests, preview.Digest) {
			selection.digests = append(selection.digests, preview.Digest)
		}
		for index, action := range preview.Actions {
			key, _ := performerRepairKey(action)
			if byKey[key] == nil {
				byKey[key] = &approvedAction{index: index, digest: preview.Digest, action: action}
				order = append(order, key)
			}
		}
	}
	n := len(fresh.Actions)
	selection.keys, selection.approved = make([]string, n), make([]string, n)
	selection.reasons, selection.details = make([]string, n), make([]string, n)
	freshCount := map[string]int{}
	for i, action := range fresh.Actions {
		key, err := performerRepairKey(action)
		if err != nil {
			// A kind with no substance key can never be approved: it waits for the next review.
			key = fmt.Sprintf("unknown:%d:%s", i, action.Kind)
		}
		selection.keys[i] = key
		freshCount[key]++
	}
	for i, key := range selection.keys {
		match := byKey[key]
		if match != nil {
			selection.approved[i] = match.digest
			match.matched = true
			selection.counts.Matched++
		}
		switch {
		case freshCount[key] > 1:
			selection.reasons[i] = PerformerRepairDuplicateKey
			selection.details[i] = "another action of the fresh plan has the same substance"
		case match == nil:
			selection.reasons[i] = PerformerRepairNotApproved
			selection.details[i] = "no approved preview holds this action: it is new, or changed since it was approved"
		}
	}
	for _, key := range order {
		if match := byKey[key]; !match.matched {
			selection.dropped = append(selection.dropped, PerformerRepairApprovedItem{Index: match.index, Kind: match.action.Kind,
				Label: performerRepairLabel(match.action), Key: key, Approved: match.digest,
				Detail: "approved, but the fresh plan no longer has this action"})
		}
	}
	selection.counts.Approved, selection.counts.Fresh = len(order), n
	selection.groups = performerRepairGroups(fresh.Actions)
	for i := range selection.reasons {
		if selection.reasons[i] != "" {
			selection.holdGroup(i, selection.reasons[i], selection.details[i])
		}
	}
	selection.refresh()
	return selection, nil
}

// performerRepairEarlierByKey indexes earlier runs' records by substance key: a committed record
// wins over an unrecorded commit, and otherwise the last record counts.
func performerRepairEarlierByKey(items []PerformerRepairApprovedItem) map[string]PerformerRepairApprovedItem {
	byKey := map[string]PerformerRepairApprovedItem{}
	for _, item := range items {
		if known, ok := byKey[item.Key]; ok && known.Reason == PerformerRepairAlreadyApplied && item.Reason != PerformerRepairAlreadyApplied {
			continue
		}
		byKey[item.Key] = item
	}
	return byKey
}

// holdGroup holds back the action at index for reason, and every other action of its linked
// group with it.
func (selection *PerformerRepairSelection) holdGroup(index int, reason, detail string) {
	selection.reasons[index], selection.details[index] = reason, detail
	for i, group := range selection.groups {
		if group == selection.groups[index] && selection.reasons[i] == "" {
			selection.reasons[i] = PerformerRepairLinkedToHeldBack
		}
	}
	selection.refresh()
}

// failApply holds back, as apply_failed, every action to apply that committed lacks (all of them
// when committed is nil). It does not hold back their linked groups: what committed stays applied.
func (selection *PerformerRepairSelection) failApply(committed map[int][]string, err error) {
	for _, position := range selection.Apply {
		if _, ok := committed[position]; !ok {
			selection.reasons[position] = PerformerRepairApplyFailed
			selection.details[position] = err.Error()
		}
	}
	selection.refresh()
}

// batches are the selection's actions as the approved apply commits them: whole
// linked groups, in the order of each group's first action, packed into batches of at most
// performerRepairBatch actions, each batch in plan order. A group that does not fit beside the
// groups before it starts a batch; a group larger than a batch has batches of its own, in plan
// order, and is the only one that can be partly applied (group_partly_applied). Every action a
// plan made after another and depends on is in its group, so keeping each group's plan order keeps
// what an action was planned on; the rehearsal runs the same batches.
func (selection *PerformerRepairSelection) batches() [][]int {
	members := map[int][]int{}
	var order []int
	for _, position := range selection.Apply {
		group := selection.groups[position]
		if _, ok := members[group]; !ok {
			order = append(order, group)
		}
		members[group] = append(members[group], position)
	}
	var batches [][]int
	var current []int
	flush := func() {
		if len(current) > 0 {
			slices.Sort(current)
			batches = append(batches, current)
			current = nil
		}
	}
	for _, group := range order {
		positions := members[group]
		if len(positions) > performerRepairBatch {
			flush()
			for chunk := range slices.Chunk(positions, performerRepairBatch) {
				batches = append(batches, slices.Clone(chunk))
			}
			continue
		}
		if len(current)+len(positions) > performerRepairBatch {
			flush()
		}
		current = append(current, positions...)
	}
	flush()
	return batches
}

func (selection *PerformerRepairSelection) refresh() {
	selection.Apply = []int{}
	for i, reason := range selection.reasons {
		if reason == "" {
			selection.Apply = append(selection.Apply, i)
		}
	}
}

// result is the report for the fresh plan. committed are the event IDs of the actions an apply
// committed, by fresh plan position. An action is reported as applied only when committed has it:
// one to apply that it lacks is held back as apply_failed.
func (selection *PerformerRepairSelection) result(fresh PerformerIdentityRepairPreview, committed map[int][]string) PerformerRepairApprovedResult {
	result := PerformerRepairApprovedResult{LibraryID: fresh.LibraryID, ApprovedDigests: append([]string{}, selection.digests...), FreshDigest: fresh.Digest,
		Applied: []PerformerRepairApprovedItem{}, AlreadyApplied: []PerformerRepairApprovedItem{}, Dropped: []PerformerRepairApprovedItem{},
		HeldBack: []PerformerRepairApprovedItem{}, EventIDs: []string{}}
	// An approved action the fresh plan no longer has is dropped, unless an earlier run's progress
	// journal records it as committed: then it was applied, by that run.
	for _, item := range selection.dropped {
		earlier, ok := selection.earlier[item.Key]
		switch {
		case ok && earlier.Reason == PerformerRepairAlreadyApplied:
			item.Reason, item.EventIDs, item.Journal = earlier.Reason, slices.Clone(earlier.EventIDs), earlier.Journal
			item.Detail = "approved, and the fresh plan no longer has it: an earlier run that stopped committed it"
			result.AlreadyApplied = append(result.AlreadyApplied, item)
			continue
		case ok && earlier.Reason == PerformerRepairCommitUnrecorded:
			item.Reason, item.EventIDs, item.Journal = earlier.Reason, slices.Clone(earlier.EventIDs), earlier.Journal
			item.Detail = "approved, and the fresh plan no longer has it: an earlier run was committing it when it stopped, " +
				"and its journal does not record whether the commit finished; check its events"
		}
		result.Dropped = append(result.Dropped, item)
	}
	var held []int
	for i, action := range fresh.Actions {
		item := PerformerRepairApprovedItem{Index: i, Kind: action.Kind, Label: performerRepairLabel(action),
			Key: selection.keys[i], Approved: selection.approved[i]}
		if selection.reasons[i] == "" {
			if ids, ok := committed[i]; ok {
				item.EventIDs = ids
				result.Applied = append(result.Applied, item)
			} else {
				item.Reason, item.Detail = PerformerRepairApplyFailed, "the apply did not commit it"
				result.HeldBack = append(result.HeldBack, item)
				held = append(held, i)
			}
			continue
		}
		item.Reason, item.Detail = selection.reasons[i], selection.details[i]
		if item.Reason == PerformerRepairLinkedToHeldBack {
			for j, group := range selection.groups {
				if group == selection.groups[i] && selection.reasons[j] != "" && selection.reasons[j] != PerformerRepairLinkedToHeldBack {
					item.BlockedBy = append(item.BlockedBy, j)
				}
			}
			item.Detail = "approved, but it shares a performer, provider ID, Match Review card or evidence scene " +
				"with a held-back action, directly or through other actions, so it waits with it"
		}
		result.HeldBack = append(result.HeldBack, item)
		held = append(held, i)
	}
	// An applied action whose group has an action the apply did not commit: the group did not
	// apply whole, and the report says so.
	failed := map[int][]int{}
	for _, item := range result.HeldBack {
		if item.Reason == PerformerRepairApplyFailed {
			group := selection.groups[item.Index]
			failed[group] = append(failed[group], item.Index)
		}
	}
	partly := 0
	for i := range result.Applied {
		if mates := failed[selection.groups[result.Applied[i].Index]]; len(mates) > 0 {
			result.Applied[i].Reason, result.Applied[i].GroupApplyFailed = PerformerRepairGroupPartlyApplied, slices.Clone(mates)
			result.Applied[i].Detail = "applied, but its linked group did not apply whole: the apply did not commit the rest of it"
			partly++
		}
	}
	result.Counts = selection.counts
	result.Counts.Applied, result.Counts.Dropped, result.Counts.HeldBack = len(result.Applied), len(result.Dropped), len(result.HeldBack)
	result.Counts.AlreadyApplied = len(result.AlreadyApplied)
	result.Counts.PartlyApplied = partly
	result.HeldBackPreview = performerRepairSubset(fresh, held)
	return result
}

// performerRepairKey is an action's substance: everything the action writes or was planned on
// that a review sees, without what every preview makes again: claim IDs, the new records' IDs (a
// credit or review of a new record names its group instead), the times provider ownership rows
// record, and the records' and studios' names, which the apply does not write. A provider ID is a
// [namespace, externalId] pair and every list is sorted, so neither a namespace holding colons nor
// the planning order makes two substances alike. Per kind:
//
//   - rehome, stale_credit, scene_credit_fold and each move of a rehome_proposal: the correction
//     (repairKeyCorrection): source, destination, moved provider IDs, stale IDs (with the time
//     each was attached, which the detach matches, and their evidence scenes), whether the source
//     is retired, the proposal reason, rule, majority and undone marks, every evidence scene list
//     (agreeing, disagreeing, retained, folded contradictions, contradicting, unconfirmed), the
//     scene-credit suppressions, the Match Review cards it closes, and the credit rows;
//   - split, detach_stale_ids, split_proposal and name_only_detach: the record; each group's name,
//     provider IDs, scenes and whether it keeps the record; whether the plan is ambiguous and how
//     many IDs it leaves unmatched; the stale IDs with their attach times and evidence scenes; the
//     credit rows; the new records' studios and networks; the reviews a one-word detachment
//     suggests; and, for a split proposal, the StashDB people its Match Review card names.
//
// A credit row is its scene, its record (a split's record or one of its groups, by the group's
// provider IDs), and its position and owning providers before and after. A suppression is its
// scene, provider, the record it redirects from and the record it keeps.
//
// TestPerformerRepairKeyCoversEveryWrittenField lists every field of an action, per kind, as
// keyed or left out, and fails on a field it does not list: a field added to an action must be
// added to the key, or to that test's list of what the key leaves out, with the reason.
func performerRepairKey(action PerformerRepairAction) (string, error) {
	encode := func(parts ...any) (string, error) {
		encoded, err := json.Marshal(append([]any{action.Kind}, parts...))
		return string(encoded), err
	}
	switch action.Kind {
	case "rehome_proposal":
		if len(action.Proposals) == 0 {
			return "", errors.New("a rehome_proposal action has no proposals")
		}
		moves := make([]string, 0, len(action.Proposals))
		for _, p := range action.Proposals {
			moves = append(moves, string(repairKeyCorrection(p)))
		}
		return encode(repairKeyRaw(moves))
	case performerNameOnlyDetach, "split", "detach_stale_ids", "split_proposal":
		if action.Split == nil {
			return "", fmt.Errorf("a %s action has no split plan", action.Kind)
		}
		split := action.Split
		plan := split.Plan
		// A record the split creates is named by its group's provider IDs; the record split keeps
		// group 0's.
		groupIDs := make([][]string, len(plan.Groups))
		groups := make([]string, 0, len(plan.Groups))
		for i, group := range plan.Groups {
			groupIDs[i] = repairKeySorted(group.IDs)
			groups = append(groups, repairKeyJSON(group.Name, groupIDs[i], repairKeySorted(group.Scenes), group.Keeps))
		}
		record := func(entityID string) any {
			index := -1
			if entityID == plan.EntityID {
				index = 0
			} else if at := slices.Index(split.NewEntities, entityID); at >= 0 {
				index = at + 1
			}
			if index < 0 || index >= len(groupIDs) {
				return []any{"record", entityID}
			}
			return []any{"group", groupIDs[index]}
		}
		reviews := make([]string, 0, len(split.NameOnlyReviews))
		for _, review := range split.NameOnlyReviews {
			networks := make([]string, 0, len(review.SharedNetworks))
			for _, network := range review.SharedNetworks {
				networks = append(networks, network.ID)
			}
			reviews = append(reviews, repairKeyJSON(record(review.NewEntityID), review.ExistingEntityID, repairKeySorted(networks)))
		}
		records := make([]string, 0, len(split.NameOnlyRecords))
		for _, created := range split.NameOnlyRecords {
			studios := make([]string, 0, len(created.Studios))
			for _, studio := range created.Studios {
				network := ""
				if studio.Network != nil {
					network = studio.Network.ID
				}
				studios = append(studios, repairKeyJSON(studio.ID, network))
			}
			records = append(records, repairKeyJSON(record(created.EntityID), repairKeySorted(created.ProviderIDs),
				created.SceneCount, repairKeyRaw(studios)))
		}
		return encode(plan.EntityID, repairKeyRaw(groups), plan.Ambiguous, plan.Unmatched, repairKeyStaleIDs(plan.StaleIDs),
			repairKeyCredits(split.Credits, record), repairKeyRaw(reviews), repairKeySorted(split.ProposedPeople),
			repairKeyRaw(records))
	case performerSceneCreditFold, "rehome", "stale_credit":
		if action.Correction == nil {
			return "", fmt.Errorf("a %s action has no correction", action.Kind)
		}
		return encode(repairKeyCorrection(*action.Correction))
	default:
		return "", fmt.Errorf("unknown performer identity repair action %q", action.Kind)
	}
}

// repairKeyCorrection is a correction's substance (performerRepairKey). The apply writes the whole
// correction as its evidence, and a proposed move's as its Match Review card's, which later checks
// and Move ID read, so every field but the regenerated claim IDs, the names and the review's
// times is part of it.
func repairKeyCorrection(c PerformerIdentityCorrection) json.RawMessage {
	var review any
	if r := c.OperatorReview; r != nil {
		review = []any{r.ID, r.ReviewedBy, r.Evidence, r.Settled}
	}
	parts := []any{c.SourceID, c.DestinationID, repairKeyAliases(c.Aliases), repairKeyStaleIDs(c.StaleIDs),
		c.RetireSource, c.Proposal, c.Rule, c.Majority, c.Undone, c.ReopenedAt, repairKeySorted(c.ClosedProposals),
		repairKeyScenes(c.Agreeing), repairKeyScenes(c.Disagreeing), repairKeyScenes(c.RetainedCredits),
		repairKeyScenes(c.FoldedContradictions), repairKeyScenes(c.Contradicting), repairKeyScenes(c.Unconfirmed),
		repairKeySuppressions(c.SceneSuppressions), c.SceneUndoID, repairKeyCredits(c.Credits, nil), review}
	// Only a move with a profile verdict carries it, so a key approved before verdicts existed
	// still names the same move.
	if c.ProfileVerdict != "" {
		parts = append(parts, c.ProfileVerdict)
	}
	return json.RawMessage(repairKeyJSON(parts...))
}

// repairKeySuppressions are scene-credit suppressions as sorted [scene, provider, record,
// retained record].
func repairKeySuppressions(suppressions []performerSceneSuppression) []json.RawMessage {
	rows := make([]string, 0, len(suppressions))
	for _, s := range suppressions {
		rows = append(rows, repairKeyJSON(s.SceneID, s.ProviderID, s.EntityID, s.RetainedEntityID))
	}
	return repairKeyRaw(rows)
}

// repairKeyJSON encodes one part of a substance key; its parts are strings, numbers, booleans and
// lists of them, which always encode.
func repairKeyJSON(parts ...any) string {
	encoded, _ := json.Marshal(parts)
	return string(encoded)
}

// repairKeyRaw is a set of encoded parts, sorted, kept as JSON so the key reads as nested lists.
func repairKeyRaw(encoded []string) []json.RawMessage {
	sorted := repairKeySorted(encoded)
	out := make([]json.RawMessage, 0, len(sorted))
	for _, part := range sorted {
		out = append(out, json.RawMessage(part))
	}
	return out
}

func repairKeySorted(values []string) []string {
	out := append([]string{}, values...)
	slices.Sort(out)
	return out
}

// repairKeyAliases are provider IDs as sorted [namespace, externalId] pairs.
func repairKeyAliases(aliases []catalogMergeAlias) []json.RawMessage {
	ids := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		ids = append(ids, repairKeyJSON(alias.Namespace, alias.ExternalID))
	}
	return repairKeyRaw(ids)
}

// repairKeyStaleIDs are stale provider IDs as sorted [namespace, externalId, attach time,
// evidence scenes]: the detach deletes the ID only while it carries that attach time.
func repairKeyStaleIDs(stale []performerStaleID) []json.RawMessage {
	ids := make([]string, 0, len(stale))
	for _, id := range stale {
		ids = append(ids, repairKeyJSON(id.Namespace, id.ExternalID, id.CreatedAt, repairKeyScenes(id.Evidence)))
	}
	return repairKeyRaw(ids)
}

// repairKeyScenes are the scenes of evidence as sorted [scene, competing], without their claim
// IDs or name key (the record's name, as read). A later scene-rule check reads competing from a
// stored card.
func repairKeyScenes(scenes []performerRehomeScene) []json.RawMessage {
	ids := make([]string, 0, len(scenes))
	for _, scene := range scenes {
		ids = append(ids, repairKeyJSON(scene.SceneID, scene.Competing))
	}
	return repairKeyRaw(ids)
}

// repairKeyCredits are credit rows as sorted [scene, record, before, after], each state its
// position (null when there is no credit) and its owners as [provider, active]. An owner's time
// is the observation's, which a provider refresh renews, so it is left out. record names the
// credited record; nil names it by its ID.
func repairKeyCredits(changes []performerCreditChange, record func(string) any) []json.RawMessage {
	state := func(credit performerCreditState) []any {
		owners := make([]string, 0, len(credit.Owners))
		for _, owner := range credit.Owners {
			owners = append(owners, repairKeyJSON(owner.ProviderID, owner.Active))
		}
		return []any{credit.Position, repairKeyRaw(owners)}
	}
	rows := make([]string, 0, len(changes))
	for _, change := range changes {
		var credited any = change.EntityID
		if record != nil {
			credited = record(change.EntityID)
		}
		rows = append(rows, repairKeyJSON(change.SceneID, credited, state(change.Before), state(change.After)))
	}
	return repairKeyRaw(rows)
}

// performerRepairLabel names an action for a person: its records' names.
func performerRepairLabel(action PerformerRepairAction) string {
	switch {
	case action.Split != nil:
		names := make([]string, 0, len(action.Split.Plan.Groups))
		for _, group := range action.Split.Plan.Groups {
			names = append(names, group.Name)
		}
		return strings.Join(names, " / ")
	case action.Correction != nil:
		return action.Correction.SourceName + " -> " + action.Correction.DestinationName
	case len(action.Proposals) > 0:
		return action.Proposals[0].SourceName + " -> " + action.Proposals[0].DestinationName
	}
	return action.Kind
}

// performerRepairLinks are what an action reads or writes that another action of the same plan
// can also read or write: links, and the scenes it changes credits on and, for a proposed move,
// the scenes its evidence names. The plan is made one action after another on the library as the
// earlier actions left it (PreviewRepair), and the one-word detachments are planned together and
// suggest reviews against each other's new records, so an action can depend on an action before
// or after it. Two actions are linked when they share:
//
//   - a performer record: a correction's source or destination, a split's record or the records
//     it creates, a credited record, or the other record of a suggested review. A re-home moves
//     the record's IDs and credits, a retiring one merges it away, a scene-rule fold after a
//     re-home was planned on the credits the re-home left, and every later action on the record
//     was planned after the earlier ones;
//   - a provider ID (namespace and external ID) moved, detached or proposed for a move: a move
//     takes that ID's move off every Match Review card;
//   - a Match Review card a scene-rule fold closes;
//   - a scene a proposed move's evidence names, with an action that changes a credit on it: the
//     proposal records that evidence without checking it at apply.
//
// Two actions that only change credits of different records on the same scene are not linked:
// each checks its own credits before it changes them.
//
// The rule: actions linked directly or through other actions form a group, and an
// approved action is applied only when every action of its group is applied. When one is held
// back, the whole group is. Anything the links do not show (a one-word detachment's evidence
// through another record's scenes, say) is caught by the rehearsal: the actions to apply are
// applied first in a transaction that is rolled back, each checking, as ApplyRepair does, that
// what it was planned on is unchanged, and the group of any that fails is held back.
func performerRepairLinks(action PerformerRepairAction) (links, creditScenes, evidenceScenes []string) {
	add := func(prefix string, values ...string) {
		for _, value := range values {
			if value != "" {
				links = append(links, prefix+value)
			}
		}
	}
	performer := func(ids ...string) { add("performer:", ids...) }
	providerID := func(namespace, id string) { add("provider-id:", namespace+":"+id) }
	credits := func(changes []performerCreditChange) {
		for _, change := range changes {
			performer(change.EntityID)
			creditScenes = append(creditScenes, change.SceneID)
		}
	}
	correction := func(c PerformerIdentityCorrection, proposal bool) {
		performer(c.SourceID, c.DestinationID)
		for _, alias := range c.Aliases {
			providerID(alias.Namespace, alias.ExternalID)
		}
		for _, stale := range c.StaleIDs {
			providerID(stale.Namespace, stale.ExternalID)
		}
		add("card:", c.ClosedProposals...)
		credits(c.Credits)
		if proposal {
			for _, scenes := range [][]performerRehomeScene{c.Agreeing, c.Disagreeing, c.RetainedCredits,
				c.FoldedContradictions, c.Contradicting, c.Unconfirmed} {
				for _, scene := range scenes {
					evidenceScenes = append(evidenceScenes, scene.SceneID)
				}
			}
		}
	}
	if action.Correction != nil {
		correction(*action.Correction, false)
	}
	for _, proposal := range action.Proposals {
		correction(proposal, true)
	}
	if split := action.Split; split != nil {
		performer(split.Plan.EntityID)
		performer(split.NewEntities...)
		for _, group := range split.Plan.Groups {
			add("provider-id:", group.IDs...)
		}
		for _, stale := range split.Plan.StaleIDs {
			providerID(stale.Namespace, stale.ExternalID)
		}
		credits(split.Credits)
		for _, record := range split.NameOnlyRecords {
			performer(record.EntityID)
		}
		for _, review := range split.NameOnlyReviews {
			performer(review.NewEntityID, review.ExistingEntityID)
		}
	}
	return links, creditScenes, evidenceScenes
}

// performerRepairGroups gives each action its linked group (performerRepairLinks): the position
// of the group's first action.
func performerRepairGroups(actions []PerformerRepairAction) []int {
	parent := make([]int, len(actions))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	union := func(a, b int) {
		if a, b = find(a), find(b); a != b {
			parent[max(a, b)] = min(a, b)
		}
	}
	first := map[string]int{}
	credited, cited := map[string][]int{}, map[string][]int{}
	for i, action := range actions {
		links, creditScenes, evidenceScenes := performerRepairLinks(action)
		for _, link := range links {
			if j, ok := first[link]; ok {
				union(i, j)
			} else {
				first[link] = i
			}
		}
		for _, scene := range creditScenes {
			credited[scene] = append(credited[scene], i)
		}
		for _, scene := range evidenceScenes {
			cited[scene] = append(cited[scene], i)
		}
	}
	for scene, proposals := range cited {
		for _, proposal := range proposals {
			for _, i := range credited[scene] {
				union(proposal, i)
			}
		}
	}
	groups := make([]int, len(actions))
	for i := range actions {
		groups[i] = find(i)
	}
	return groups
}

// performerRepairSubset is a valid preview of the actions at positions, in their order, with the
// fresh plan's inputs, so ApplyRepair applies it only while the library is as the plan found it.
// The actions' totals are counted again; the library-wide ones (past splits, double-credit scenes,
// records examined, and the one-word scan's counts) stay the plan's.
func performerRepairSubset(fresh PerformerIdentityRepairPreview, positions []int) PerformerIdentityRepairPreview {
	subset := PerformerIdentityRepairPreview{Version: fresh.Version, LibraryID: fresh.LibraryID, Inputs: fresh.Inputs,
		Actions: make([]PerformerRepairAction, 0, len(positions)), Top: []PerformerRepairImpact{}}
	for _, position := range positions {
		subset.Actions = append(subset.Actions, fresh.Actions[position])
	}
	totals := fresh.Totals
	subset.Totals = PerformerRepairTotals{PastSplits: totals.PastSplits, DoubleCreditScenes: totals.DoubleCreditScenes,
		DoubleCreditScenesRemaining: totals.DoubleCreditScenesRemaining, Examined: totals.Examined,
		NameOnlyExamined: totals.NameOnlyExamined, NameOnlyStudioMergesAvoided: totals.NameOnlyStudioMergesAvoided,
		NameOnlyFullNameIDsSkipped: totals.NameOnlyFullNameIDsSkipped}
	for _, action := range subset.Actions {
		switch action.Kind {
		case "split":
			subset.Totals.Splits++
		case "split_proposal", "rehome_proposal":
			subset.Totals.Proposals++
		}
		if action.Split != nil {
			if action.Kind == "split" || action.Kind == "detach_stale_ids" {
				subset.Totals.StaleIDsDetached += len(action.Split.Plan.StaleIDs)
			}
			subset.Totals.NameOnlyReviewSuggestions += len(action.Split.NameOnlyReviews)
		}
	}
	subset.summarize()
	subset.Digest = subset.checksum()
	return subset
}

func roundTripPerformerRepairPreview(preview PerformerIdentityRepairPreview) (PerformerIdentityRepairPreview, error) {
	var out PerformerIdentityRepairPreview
	encoded, err := json.Marshal(preview)
	if err == nil {
		err = json.Unmarshal(encoded, &out)
	}
	if err == nil && !out.Valid() {
		err = errors.New("the fresh repair plan does not survive being written and read back")
	}
	return out, err
}

// rehearsePerformerRepairActions applies the actions of batches, in order, in a transaction it
// rolls back, with the checks ApplyRepair makes. It returns the position of the first action
// whose checks fail and why, or -1 when every action passes; a library whose input fingerprint is
// no longer the fresh plan's is an error, as ApplyRepair's first batch would refuse it.
//
// It follows the approved apply batch by batch (PerformerRepairSelection.batches): it locks the library's identities, checks the inputs,
// and reads each batch's one-word detachment studios before that batch's actions, as ApplyRepair
// does. It does not cover: the identity checks the actions queue, which it skips as
// PreviewRepair does (a PostgreSQL sequence cannot be rolled back), and which fail only when the
// database does; the checkpoint each batch writes; the fingerprint a later batch compares with the
// one an earlier batch recorded; Core connecting during the apply (Alone); and the commit itself.
// The approved apply reports any of these failing as apply_failed, holding back each action it did
// not commit (applyApprovedSelection).
func (maintenance *PerformerIdentityMaintenance) rehearsePerformerRepairActions(ctx context.Context,
	fresh PerformerIdentityRepairPreview, batches [][]int) (int, error, error) {
	if len(batches) == 0 {
		return -1, nil, nil
	}
	if err := maintenance.Alone(ctx); err != nil {
		return -1, nil, err
	}
	database := maintenance.database
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return -1, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.lockLibraryIdentitiesTx(ctx, tx, fresh.LibraryID); err != nil {
		return -1, nil, err
	}
	inputs, err := database.performerRepairInputsTx(ctx, tx, fresh.LibraryID)
	if err != nil {
		return -1, nil, err
	}
	if changed := ChangedPerformerIdentityInputs(fresh.Inputs, inputs); len(changed) != 0 {
		return -1, nil, &PerformerIdentityInputsChangedError{Changed: changed}
	}
	ctx = context.WithValue(ctx, performerRepairSimulationKey{}, true)
	now := time.Now().UTC()
	for _, batch := range batches {
		scenes := map[string]bool{}
		for _, position := range batch {
			if action := fresh.Actions[position]; action.Kind == performerNameOnlyDetach && action.Split != nil {
				for _, group := range action.Split.Plan.Groups {
					for _, scene := range group.Scenes {
						scenes[scene] = true
					}
				}
			}
		}
		var studios nameOnlySceneStudios
		if len(scenes) > 0 {
			if studios, err = database.nameOnlySceneStudiosTx(ctx, tx, fresh.LibraryID, slices.Sorted(maps.Keys(scenes))); err != nil {
				return -1, nil, err
			}
		}
		for _, position := range batch {
			if _, failure := database.applyPerformerRepairActionTx(ctx, tx, fresh.LibraryID, fresh.Actions[position], now, studios); failure != nil {
				if ctx.Err() != nil {
					return -1, nil, ctx.Err()
				}
				return position, failure, nil
			}
		}
	}
	return -1, nil, nil
}
