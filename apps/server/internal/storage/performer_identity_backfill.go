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

// The performer identity backfill runs the cross-provider identity check over a
// library's existing performers once, as a dry run or an apply. It walks the performers in ID
// order (byte order, the same under any database collation) in bounded batches. A record holding
// several StashDB people is split first, and the performers the split creates are
// checked right after it and left out of the walk. A pair is counted once: when the walk reaches
// its first record, so the counts are pairs, not performers.
//
// It is a maintenance operation: Core is stopped and the velvet-performer-identity
// tool runs a dry run and then the apply against the database (docs/operations/
// performer-identity-backfill.md). A dry run describes the apply: every batch runs
// exactly as the apply's would, in one transaction for the whole run, rolled back once at the end,
// so each batch reads what the earlier ones did. An apply commits each walked performer on its
// own: its split, merges and proposals, the actions they record, the performers the run must
// remember and the checkpoint commit in one transaction (actions and checkpoint
// were written per batch, after the batch's merges had committed, so an interrupted apply lost the
// actions of what it had done). Given its dry run, the apply compares each walked performer's
// actions with the dry run's at the same positions before it commits, and stops at the first that
// differs, with that performer rolled back. Both record their actions (splits, merges, redirects
// followed, proposals, records left whole) in order, so a dry run and its apply compare action for
// action.

// MaxPerformerIdentityBackfillBatch bounds one backfill batch.
const MaxPerformerIdentityBackfillBatch = 200

// PerformerIdentityBackfillProgress is a backfill run's checkpoint: how far it walked and what it
// found. Merged, Proposed and Skipped count pairs; Repointed counts redirects followed.
type PerformerIdentityBackfillProgress struct {
	Examined  int64            `json:"examined"`
	Done      bool             `json:"done"`
	Merged    int64            `json:"merged"`
	Proposed  int64            `json:"proposed"`
	Repointed int64            `json:"repointed"`
	Skipped   map[string]int64 `json:"skipped"`
	// Split counts records holding several people's IDs that were split, SplitPeople
	// the performers the splits created, and Ambiguous the records left whole because their IDs
	// could not be told apart.
	Split       int64 `json:"split"`
	SplitPeople int64 `json:"splitPeople"`
	Ambiguous   int64 `json:"ambiguous"`
	// Actions counts the actions recorded (PerformerIdentityBackfillActions).
	Actions int64 `json:"actions"`
	cursor  string
	run     performerIdentityRunState
}

// performerIdentityRunState is what an apply remembers between walked performers.
type performerIdentityRunState struct {
	// Reconciled are performers checked out of walk order: the ones a split created, and merge
	// survivors that sort after the walk position. A decision about one is not counted again.
	// Stored as the run's members, one row each.
	Reconciled []string `json:"-"`
	// Created are the performers the run's splits created, checked after their split and not
	// walked, each with the name its actions give it: the provider IDs it was created with. Stored
	// as the run's members.
	Created map[string]string `json:"-"`
	// Started is when the run began: every walked performer of an apply checks at that time, as
	// its dry run (one transaction) does, so a pair the run itself proposed is still its own to
	// decide again, not one waiting for an administrator.
	Started string `json:"started,omitempty"`
}

// performerIdentityRunSets is a run state as sets. changed are the members added since the last
// commit, written with it.
type performerIdentityRunSets struct {
	reconciled map[string]bool
	created    map[string]string
	started    string
	changed    map[string]bool
}

func (state performerIdentityRunState) sets() performerIdentityRunSets {
	sets := performerIdentityRunSets{reconciled: map[string]bool{}, created: maps.Clone(state.Created), started: state.Started,
		changed: map[string]bool{}}
	if sets.created == nil {
		sets.created = map[string]string{}
	}
	for _, id := range state.Reconciled {
		sets.reconciled[id] = true
	}
	return sets
}

// state lists the sets. Every reconciled performer stays, as a dry run's one walk keeps it: a
// performer a later split creates may be compared with a survivor the walk has passed (forgetting it counted that pair again in the apply).
func (sets performerIdentityRunSets) state() performerIdentityRunState {
	reconciled := slices.Collect(maps.Keys(sets.reconciled))
	slices.Sort(reconciled)
	return performerIdentityRunState{Reconciled: reconciled, Created: maps.Clone(sets.created), Started: sets.started}
}

// reconcile remembers a performer checked out of walk order.
func (sets performerIdentityRunSets) reconcile(id string) {
	if !sets.reconciled[id] {
		sets.reconciled[id], sets.changed[id] = true, true
	}
}

// create remembers a performer a split created, under the name its actions give it.
func (sets performerIdentityRunSets) create(id, name string) {
	sets.created[id], sets.changed[id] = name, true
}

// ref names a performer in an action: its ID, or for one the run's splits created (whose ID is new
// in every run), the provider IDs it was created with.
func (sets performerIdentityRunSets) ref(id string) string {
	if name, created := sets.created[id]; created {
		return name
	}
	return id
}

type performerIdentityBackfillCounts struct {
	Merged      int64                     `json:"merged"`
	Proposed    int64                     `json:"proposed"`
	Repointed   int64                     `json:"repointed"`
	Skipped     map[string]int64          `json:"skipped"`
	Split       int64                     `json:"split"`
	SplitPeople int64                     `json:"splitPeople"`
	Ambiguous   int64                     `json:"ambiguous"`
	Actions     int64                     `json:"actions"`
	Run         performerIdentityRunState `json:"run"`
}

// CountLibraryPerformers counts a library's performers: a backfill's progress total.
func (database *Database) CountLibraryPerformers(ctx context.Context, libraryID string) (int64, error) {
	var count int64
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM catalog_entities
		WHERE library_id = ? AND kind = ?`), libraryID, CatalogEntityPerformer).Scan(&count); err != nil {
		return 0, fmt.Errorf("count library performers: %w", err)
	}
	return count, nil
}

// PerformerIdentityBackfillProgress reads a run's checkpoint (zero before its first batch).
func (database *Database) PerformerIdentityBackfillProgress(ctx context.Context, jobID string) (PerformerIdentityBackfillProgress, error) {
	var progress PerformerIdentityBackfillProgress
	var counts string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT cursor_id, done, examined, counts_json
		FROM performer_identity_backfill_checkpoints WHERE job_id = ?`), jobID).Scan(&progress.cursor, &progress.Done,
		&progress.Examined, &counts)
	if errors.Is(err, sql.ErrNoRows) {
		return PerformerIdentityBackfillProgress{Skipped: map[string]int64{}}, nil
	}
	if err != nil {
		return PerformerIdentityBackfillProgress{}, fmt.Errorf("read performer identity backfill checkpoint: %w", err)
	}
	var decoded performerIdentityBackfillCounts
	if err := json.Unmarshal([]byte(counts), &decoded); err != nil {
		return PerformerIdentityBackfillProgress{}, fmt.Errorf("decode performer identity backfill checkpoint: %w", err)
	}
	progress.Merged, progress.Proposed, progress.Repointed = decoded.Merged, decoded.Proposed, decoded.Repointed
	progress.Split, progress.SplitPeople, progress.Ambiguous = decoded.Split, decoded.SplitPeople, decoded.Ambiguous
	progress.Skipped, progress.Actions, progress.run = decoded.Skipped, decoded.Actions, decoded.Run
	if progress.Skipped == nil {
		progress.Skipped = map[string]int64{}
	}
	members, err := database.sql.QueryContext(ctx, database.bind(`SELECT entity_id, created_ref
		FROM performer_identity_backfill_members WHERE job_id = ? ORDER BY entity_id COLLATE "C"`), jobID)
	if err != nil {
		return PerformerIdentityBackfillProgress{}, fmt.Errorf("read performer identity backfill members: %w", err)
	}
	defer members.Close()
	progress.run.Created = map[string]string{}
	for members.Next() {
		var id, created string
		if err := members.Scan(&id, &created); err != nil {
			return PerformerIdentityBackfillProgress{}, err
		}
		progress.run.Reconciled = append(progress.run.Reconciled, id)
		if created != "" {
			progress.run.Created[id] = created
		}
	}
	return progress, members.Err()
}

// performerIdentityWalk checks performers for one run, in tx: a dry run's one transaction, or an
// apply's transaction for the performer it walks.
type performerIdentityWalk struct {
	database *Database
	tx       *sql.Tx
	progress *PerformerIdentityBackfillProgress
	run      performerIdentityRunSets
	actions  []string
	now      time.Time
}

// nextBatch lists up to limit performers after the walk's position.
func (walk *performerIdentityWalk) nextBatch(ctx context.Context, libraryID string, limit int) ([]string, error) {
	query := walk.database.bind(`SELECT id FROM catalog_entities
		WHERE library_id = ? AND kind = ? AND id COLLATE "C" > ? ORDER BY id COLLATE "C" LIMIT ?`)
	args := []any{libraryID, CatalogEntityPerformer, walk.progress.cursor, limit}
	var rows *sql.Rows
	var err error
	if walk.tx != nil {
		rows, err = walk.tx.QueryContext(ctx, query, args...)
	} else {
		rows, err = walk.database.sql.QueryContext(ctx, query, args...)
	}
	ids, err := scanStrings(rows, err)
	if err != nil {
		return nil, fmt.Errorf("read performers to check: %w", err)
	}
	return ids, nil
}

// check walks one performer: its split, its identity check, and the checks of the performers the
// split created.
func (walk *performerIdentityWalk) check(ctx context.Context, id string) error {
	progress, run := walk.progress, walk.run
	progress.cursor = id
	if _, created := run.created[id]; created {
		return nil // checked right after its split
	}
	// A performer merged away earlier in the walk: its pairs were its survivor's.
	if exists, err := walk.database.performerExistsIn(ctx, walk.tx, id); err != nil || !exists {
		return err
	}
	progress.Examined++
	created, err := walk.split(ctx, id)
	if err != nil {
		return err
	}
	outcome, _, err := walk.database.reconcilePerformerIdentity(ctx, walk.tx, id, walk.now, performerIdentityLockWait)
	if err != nil {
		return err
	}
	walk.record(id, outcome, !run.reconciled[id], false)
	for _, createdID := range created {
		outcome, _, err := walk.database.reconcilePerformerIdentity(ctx, walk.tx, createdID, walk.now, performerIdentityLockWait)
		if err != nil {
			return err
		}
		walk.record(id, outcome, true, true)
		run.reconcile(createdID)
	}
	return nil
}

// split splits one performer, recording it, and returns the performers the split created.
func (walk *performerIdentityWalk) split(ctx context.Context, id string) ([]string, error) {
	database, progress := walk.database, walk.progress
	plan, _, _, err := database.planPerformerSplitTx(ctx, walk.tx, id, false)
	if err != nil {
		return nil, err
	}
	switch {
	case plan.Ambiguous && len(plan.StaleIDs) == 0:
		// Left whole, and asked about in the possible-same-performer list.
		progress.Ambiguous++
		walk.act("ambiguous " + id)
		return nil, database.proposePerformerSplitReviewTx(ctx, walk.tx, id)
	case !plan.Splits() && len(plan.StaleIDs) == 0:
		return nil, nil
	}
	split, err := database.splitPerformerTx(ctx, walk.tx, id, false, walk.now)
	if err != nil {
		return nil, err
	}
	for _, stale := range plan.StaleIDs {
		walk.act("detach stale ID " + stale.Namespace + ":" + stale.ExternalID + " <- " + walk.run.ref(id))
	}
	if len(split.NewEntities) == 0 {
		if plan.Ambiguous {
			progress.Ambiguous++
			walk.act("ambiguous " + id)
			return nil, database.proposePerformerSplitReviewTx(ctx, walk.tx, id)
		}
		return nil, nil
	}
	progress.Split++
	progress.SplitPeople += int64(len(split.NewEntities))
	names := []string{}
	for _, createdID := range split.NewEntities {
		held, err := database.providerIDsIn(ctx, walk.tx, createdID)
		if err != nil {
			return nil, err
		}
		walk.run.create(createdID, "new["+strings.Join(held, ",")+"]")
		names = append(names, walk.run.created[createdID])
	}
	slices.Sort(names)
	walk.act("split " + id + " -> " + strings.Join(names, " ; "))
	return split.NewEntities, nil
}

// note remembers the survivors a check's merges put after the walk position.
func (walk *performerIdentityWalk) note(walker string, outcome PerformerIdentityOutcome) {
	for _, merge := range outcome.Merged {
		if merge.SurvivorID > walker {
			walk.run.reconcile(merge.SurvivorID)
		}
	}
}

// act records one action.
func (walk *performerIdentityWalk) act(action string) {
	walk.actions = append(walk.actions, action)
	walk.progress.Actions++
}

// record counts one check's outcome and records its actions, the same way in a dry run and an
// apply; walker is the walk position (the checked performer, or the record a created one was split
// from). Every merge counts (it happens once). A proposal or skip counts once per pair: a walked
// record's when the other sorts after it in the walk and has not been checked out of order (and
// counted) already; a created performer's unless the other was checked out of order before it
// (no walked record compared the two). A walked record already checked out of order counts
// nothing again. Examined counts each performer the run started with once: one a merge removes
// before the walk reaches it counts when it is removed (an apply never lists it again).
func (walk *performerIdentityWalk) record(walker string, outcome PerformerIdentityOutcome, counts, created bool) {
	progress, run := walk.progress, walk.run
	for _, redirect := range outcome.Repointed {
		progress.Repointed++
		walk.act("repoint " + run.ref(redirect.EntityID) + " " + redirect.Namespace + " " + redirect.From + " -> " + redirect.To)
	}
	for _, correction := range outcome.Rehomed {
		for _, alias := range correction.Aliases {
			walk.act("rehome " + alias.Namespace + ":" + alias.ExternalID + " " +
				run.ref(correction.SourceID) + " -> " + run.ref(correction.DestinationID))
		}
	}
	for _, merge := range outcome.Merged {
		progress.Merged++
		walk.act("merge " + run.ref(merge.SurvivorID) + " <- " + run.ref(merge.SourceID))
		if _, made := run.created[merge.SourceID]; merge.SourceID > walker && !made {
			progress.Examined++
		}
	}
	walk.note(walker, outcome)
	countable := func(other string) bool {
		return counts && !run.reconciled[other] && (created || other > walker)
	}
	for _, pair := range outcome.Proposed {
		if countable(pair.OtherID) {
			progress.Proposed++
			first, second := run.ref(pair.EntityID), run.ref(pair.OtherID)
			if second < first {
				first, second = second, first
			}
			walk.act("propose " + first + " ~ " + second)
		}
	}
	for _, skip := range outcome.Skipped {
		if countable(skip.OtherID) {
			progress.Skipped[skip.Reason]++
		}
	}
	// A parked redirect chain is one record's, counted under its reason, for review.
	for _, parked := range outcome.Parked {
		progress.Skipped[parked.Reason]++
	}
}

// PerformerIdentityApplyParams is one call of an apply: up to Limit more of a library's performers
// after the run's checkpoint.
type PerformerIdentityApplyParams struct {
	JobID, LibraryID string
	Limit            int
	// DryRunJobID is the dry run the apply repeats: each walked performer's actions are compared
	// with the dry run's at the same positions before they commit, and the first that differs
	// stops the apply (PerformerIdentityApplyDivergedError) with that performer rolled back. Empty
	// compares nothing.
	DryRunJobID string
	// Inputs is the dry run's fingerprint (PerformerIdentityInputs): an apply that has changed
	// nothing yet reads the library's again in its first transaction, holding the library's
	// identity lock, and changes nothing if it differs (PerformerIdentityInputsChangedError). Empty
	// checks nothing.
	Inputs string
}

// PerformerIdentityApplyDivergedError stops an apply whose actions are not its dry run's: Seq is
// the first position that differs, and DryRun and Apply the actions there ("" for none).
type PerformerIdentityApplyDivergedError struct {
	Seq           int64
	DryRun, Apply string
}

func (err *PerformerIdentityApplyDivergedError) Error() string {
	return fmt.Sprintf("the apply's action %d is %q, its dry run's is %q", err.Seq, err.Apply, err.DryRun)
}

// PerformerIdentityInputsChangedError stops an apply whose library changed since its dry run.
type PerformerIdentityInputsChangedError struct{ Changed []string }

func (err *PerformerIdentityInputsChangedError) Error() string {
	return "the library changed since the performer identity dry run: " + strings.Join(err.Changed, ", ")
}

// PerformerIdentityBackfillBatch applies the backfill to up to limit more of the library's
// performers after the run's checkpoint, comparing nothing (ApplyPerformerIdentityBackfill).
func (database *Database) PerformerIdentityBackfillBatch(ctx context.Context, jobID, libraryID string, limit int) (PerformerIdentityBackfillProgress, error) {
	return database.ApplyPerformerIdentityBackfill(ctx, PerformerIdentityApplyParams{JobID: jobID, LibraryID: libraryID, Limit: limit})
}

// ApplyPerformerIdentityBackfill applies the backfill to up to params.Limit more of the library's
// performers after the run's checkpoint, each in a transaction of its own with its actions, the
// performers the run must remember and the checkpoint (see the comment at the top of this file).
func (database *Database) ApplyPerformerIdentityBackfill(ctx context.Context, params PerformerIdentityApplyParams) (PerformerIdentityBackfillProgress, error) {
	if params.JobID == "" || params.LibraryID == "" {
		return PerformerIdentityBackfillProgress{}, ErrInvalidJob
	}
	limit := params.Limit
	if limit < 1 || limit > MaxPerformerIdentityBackfillBatch {
		limit = MaxPerformerIdentityBackfillBatch
	}
	progress, err := database.PerformerIdentityBackfillProgress(ctx, params.JobID)
	if err != nil || progress.Done {
		return progress, err
	}
	walk := &performerIdentityWalk{database: database, progress: &progress, run: progress.run.sets(), now: time.Now().UTC()}
	if started, err := parseTime(walk.run.started); err == nil && walk.run.started != "" {
		walk.now = started
	} else {
		walk.run.started = formatTime(walk.now)
	}
	var expected []string
	if params.DryRunJobID != "" {
		if expected, err = database.allPerformerIdentityBackfillActions(ctx, params.DryRunJobID); err != nil {
			return PerformerIdentityBackfillProgress{}, err
		}
	}
	ids, err := walk.nextBatch(ctx, params.LibraryID, limit)
	if err != nil {
		return PerformerIdentityBackfillProgress{}, err
	}
	for _, id := range ids {
		if err := walk.apply(ctx, params, id, expected); err != nil {
			return PerformerIdentityBackfillProgress{}, err
		}
	}
	if len(ids) < limit {
		// The walk ended: an apply with fewer actions than its dry run diverged too.
		if params.DryRunJobID != "" && progress.Actions < int64(len(expected)) {
			return PerformerIdentityBackfillProgress{}, &PerformerIdentityApplyDivergedError{Seq: progress.Actions + 1,
				DryRun: expected[progress.Actions]}
		}
		progress.Done = true
		progress.run = walk.run.state()
		if err := database.writePerformerIdentityBackfillCheckpoint(ctx, database.sql, params.JobID, progress); err != nil {
			return PerformerIdentityBackfillProgress{}, err
		}
	}
	progress.run = walk.run.state()
	return progress, nil
}

// apply walks one performer in a transaction of its own and commits it with its actions, the
// run's new members and the checkpoint, unless its actions are not the dry run's.
func (walk *performerIdentityWalk) apply(ctx context.Context, params PerformerIdentityApplyParams, id string, expected []string) error {
	database, progress := walk.database, walk.progress
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin performer identity apply: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	walk.tx = tx
	defer func() { walk.tx = nil }()
	first := progress.Actions
	walk.actions = walk.actions[:0]
	// The dry run's fingerprint, checked right before the first change, under the library's
	// identity lock (it was checked when the apply was started, and the library
	// could change before the apply ran).
	if params.Inputs != "" && first == 0 && progress.Examined == 0 {
		if err := database.lockLibraryIdentitiesTx(ctx, tx, params.LibraryID); err != nil {
			return err
		}
		current, err := database.performerIdentityInputs(ctx, tx, params.LibraryID)
		if err != nil {
			return err
		}
		if current != params.Inputs {
			return &PerformerIdentityInputsChangedError{Changed: ChangedPerformerIdentityInputs(params.Inputs, current)}
		}
	}
	if err := walk.check(ctx, id); err != nil {
		return err
	}
	if params.DryRunJobID != "" {
		for index, action := range walk.actions {
			seq := first + int64(index) + 1
			if seq > int64(len(expected)) || expected[seq-1] != action {
				diverged := &PerformerIdentityApplyDivergedError{Seq: seq, Apply: action}
				if seq <= int64(len(expected)) {
					diverged.DryRun = expected[seq-1]
				}
				return diverged
			}
		}
	}
	if err := database.writePerformerIdentityBackfillActions(ctx, tx, params.JobID, first, walk.actions); err != nil {
		return err
	}
	if err := database.writePerformerIdentityBackfillMembers(ctx, tx, params.JobID, walk.run); err != nil {
		return err
	}
	progress.run = performerIdentityRunState{Started: walk.run.started}
	if err := database.writePerformerIdentityBackfillCheckpoint(ctx, tx, params.JobID, *progress); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit performer identity apply: %w", err)
	}
	clear(walk.run.changed)
	return nil
}

// PerformerIdentityBackfillDryRun runs a dry run of the library's backfill to its end in one
// transaction, rolled back once it is done, in batches of limit performers; between batches it
// calls between with the progress so far (the tool reports it and checks no one else is
// connected). It records the actions and the final checkpoint. A dry run interrupted before it
// ends starts again.
func (database *Database) PerformerIdentityBackfillDryRun(ctx context.Context, jobID, libraryID string, limit int,
	between func(PerformerIdentityBackfillProgress) error) (PerformerIdentityBackfillProgress, error) {
	if jobID == "" || libraryID == "" {
		return PerformerIdentityBackfillProgress{}, ErrInvalidJob
	}
	if limit < 1 || limit > MaxPerformerIdentityBackfillBatch {
		limit = MaxPerformerIdentityBackfillBatch
	}
	if _, err := database.sql.ExecContext(ctx, database.bind(`DELETE FROM performer_identity_backfill_actions WHERE job_id = ?`), jobID); err != nil {
		return PerformerIdentityBackfillProgress{}, fmt.Errorf("clear performer identity dry run actions: %w", err)
	}
	progress := PerformerIdentityBackfillProgress{Skipped: map[string]int64{}}
	walk := &performerIdentityWalk{database: database, progress: &progress, run: performerIdentityRunState{}.sets(),
		now: time.Now().UTC()}
	dry, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return PerformerIdentityBackfillProgress{}, fmt.Errorf("begin performer identity dry run: %w", err)
	}
	defer func() { _ = dry.Rollback() }()
	walk.tx = dry
	for !progress.Done {
		ids, err := walk.nextBatch(ctx, libraryID, limit)
		if err != nil {
			return PerformerIdentityBackfillProgress{}, err
		}
		for _, id := range ids {
			if err := walk.check(ctx, id); err != nil {
				return PerformerIdentityBackfillProgress{}, err
			}
		}
		progress.Done = len(ids) < limit
		if !progress.Done && between != nil {
			if err := between(progress); err != nil {
				return PerformerIdentityBackfillProgress{}, err
			}
		}
	}
	if err := dry.Rollback(); err != nil {
		return PerformerIdentityBackfillProgress{}, fmt.Errorf("roll back performer identity dry run: %w", err)
	}
	if err := database.writePerformerIdentityBackfillActions(ctx, database.sql, jobID, 0, walk.actions); err != nil {
		return PerformerIdentityBackfillProgress{}, err
	}
	progress.run = performerIdentityRunState{}
	if err := database.writePerformerIdentityBackfillCheckpoint(ctx, database.sql, jobID, progress); err != nil {
		return PerformerIdentityBackfillProgress{}, err
	}
	return progress, nil
}

// PerformerIdentityBackfillAction is one recorded action of a backfill run, in order.
type PerformerIdentityBackfillAction struct {
	Seq    int64
	Action string
}

// PerformerIdentityBackfillActionPage is the most actions one page of the API lists.
const PerformerIdentityBackfillActionPage = 1000

// PerformerIdentityBackfillActions reads up to limit of a run's actions after seq after. A
// caller may ask for one more than a page, to tell whether another follows (a
// limit of a full page plus one was cut to a page, so a full page always looked like the last).
func (database *Database) PerformerIdentityBackfillActions(ctx context.Context, jobID string, after int64,
	limit int) ([]PerformerIdentityBackfillAction, error) {
	if limit < 1 || limit > PerformerIdentityBackfillActionPage+1 {
		limit = PerformerIdentityBackfillActionPage + 1
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT seq, action FROM performer_identity_backfill_actions
		WHERE job_id = ? AND seq > ? ORDER BY seq LIMIT ?`), jobID, after, limit)
	if err != nil {
		return nil, fmt.Errorf("read performer identity backfill actions: %w", err)
	}
	defer rows.Close()
	actions := []PerformerIdentityBackfillAction{}
	for rows.Next() {
		var action PerformerIdentityBackfillAction
		if err := rows.Scan(&action.Seq, &action.Action); err != nil {
			return nil, err
		}
		actions = append(actions, action)
	}
	return actions, rows.Err()
}

// allPerformerIdentityBackfillActions reads every action of a run, in order.
func (database *Database) allPerformerIdentityBackfillActions(ctx context.Context, jobID string) ([]string, error) {
	actions := []string{}
	for after := int64(0); ; {
		page, err := database.PerformerIdentityBackfillActions(ctx, jobID, after, PerformerIdentityBackfillActionPage)
		if err != nil {
			return nil, err
		}
		for _, action := range page {
			if action.Seq != int64(len(actions))+1 {
				return nil, fmt.Errorf("performer identity backfill %s is missing action %d", jobID, len(actions)+1)
			}
			actions = append(actions, action.Action)
			after = action.Seq
		}
		if len(page) < PerformerIdentityBackfillActionPage {
			return actions, nil
		}
	}
}

// performerIdentityExecer writes, through the pool or in a transaction.
type performerIdentityExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// writePerformerIdentityBackfillActions stores actions as the run's actions from first + 1 on.
func (database *Database) writePerformerIdentityBackfillActions(ctx context.Context, exec performerIdentityExecer, jobID string,
	first int64, actions []string) error {
	for start := 0; start < len(actions); start += 500 {
		end := min(start+500, len(actions))
		values, args := []string{}, []any{}
		for index, action := range actions[start:end] {
			values = append(values, "(?, ?, ?)")
			args = append(args, jobID, first+int64(start+index)+1, action)
		}
		if _, err := exec.ExecContext(ctx, database.bind(`INSERT INTO performer_identity_backfill_actions (job_id, seq, action)
			VALUES `+strings.Join(values, ", ")+` ON CONFLICT (job_id, seq) DO UPDATE SET action = excluded.action`), args...); err != nil {
			return fmt.Errorf("record performer identity backfill actions: %w", err)
		}
	}
	return nil
}

// writePerformerIdentityBackfillMembers stores the performers the run remembered since its last
// commit: one row each, so the checkpoint stays small however many it remembers (rewriting them all
// with every walked performer would write the whole set again each time).
func (database *Database) writePerformerIdentityBackfillMembers(ctx context.Context, exec performerIdentityExecer, jobID string,
	run performerIdentityRunSets) error {
	ids := slices.Sorted(maps.Keys(run.changed))
	for start := 0; start < len(ids); start += 500 {
		end := min(start+500, len(ids))
		values, args := []string{}, []any{}
		for _, id := range ids[start:end] {
			values = append(values, "(?, ?, ?)")
			args = append(args, jobID, id, run.created[id])
		}
		if _, err := exec.ExecContext(ctx, database.bind(`INSERT INTO performer_identity_backfill_members (job_id, entity_id, created_ref)
			VALUES `+strings.Join(values, ", ")+` ON CONFLICT (job_id, entity_id) DO UPDATE SET created_ref = excluded.created_ref`),
			args...); err != nil {
			return fmt.Errorf("record performer identity backfill members: %w", err)
		}
	}
	return nil
}

// providerIDsIn lists a performer's provider IDs ("namespace:id", sorted), read in tx when it is set.
func (database *Database) providerIDsIn(ctx context.Context, tx *sql.Tx, id string) ([]string, error) {
	query := database.bind(`SELECT namespace || ':' || external_id FROM catalog_entity_aliases WHERE entity_id = ?
		ORDER BY namespace || ':' || external_id COLLATE "C"`)
	var rows *sql.Rows
	var err error
	if tx != nil {
		rows, err = tx.QueryContext(ctx, query, id)
	} else {
		rows, err = database.sql.QueryContext(ctx, query, id)
	}
	ids, err := scanStrings(rows, err)
	if err != nil {
		return nil, fmt.Errorf("read a performer's provider IDs: %w", err)
	}
	return ids, nil
}

// performerExistsIn reports whether the performer exists, read in tx when it is set.
func (database *Database) performerExistsIn(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	query := `SELECT COUNT(*) FROM catalog_entities WHERE id = ?`
	var count int
	var err error
	if tx != nil {
		err = tx.QueryRowContext(ctx, database.bind(query), id).Scan(&count)
	} else {
		err = database.sql.QueryRowContext(ctx, database.bind(query), id).Scan(&count)
	}
	if err != nil {
		return false, fmt.Errorf("read a performer to check: %w", err)
	}
	return count > 0, nil
}

func (database *Database) writePerformerIdentityBackfillCheckpoint(ctx context.Context, exec performerIdentityExecer, jobID string,
	progress PerformerIdentityBackfillProgress) error {
	counts, err := json.Marshal(performerIdentityBackfillCounts{Merged: progress.Merged, Proposed: progress.Proposed,
		Repointed: progress.Repointed, Skipped: progress.Skipped, Split: progress.Split, SplitPeople: progress.SplitPeople,
		Ambiguous: progress.Ambiguous, Actions: progress.Actions, Run: performerIdentityRunState{Started: progress.run.Started}})
	if err != nil {
		return fmt.Errorf("encode performer identity backfill checkpoint: %w", err)
	}
	if _, err := exec.ExecContext(ctx, database.bind(`INSERT INTO performer_identity_backfill_checkpoints
		(job_id, cursor_id, done, examined, counts_json, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (job_id) DO UPDATE SET cursor_id = excluded.cursor_id, done = excluded.done,
		examined = excluded.examined, counts_json = excluded.counts_json, updated_at = excluded.updated_at`),
		jobID, progress.cursor, progress.Done, progress.Examined, string(counts), formatTime(time.Now().UTC())); err != nil {
		return fmt.Errorf("record performer identity backfill checkpoint: %w", err)
	}
	return nil
}
