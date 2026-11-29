package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// VR reclassification storage. A dry run walks a library's
// scanner-managed presentations and stores every change the VR rules would
// make as a proposal: the presentation, the layout and evidence origin it has,
// and the layout it would get. An apply stores exactly its dry run's
// proposals, each only while the presentation still has the layout and
// evidence origin the proposal was made from, so nothing the report did not
// show changes. Both record a checkpoint (cursor and counts) in the same
// transaction as each batch, so a retried run resumes with true totals.

// VRProposal is one change a dry run proposes.
type VRProposal struct {
	PresentationID, SceneID, SourceID, RelativePath string
	Rule                                            string
	FromKind, FromProjection, FromStereoLayout      string
	FromLensProfile, FromOrigin                     string
	ToKind, ToProjection, ToStereoLayout            string
	ToEyeOrder, ToFlatViewMode, ToLensProfile       string
	ToHorizontalFOV, ToVerticalFOV                  float64
	ToOrigin, ToValue                               string
	Confidence                                      float64
	Width, Height                                   int64
	// BlobID, Width, Height, EvidenceTag, and EvidenceLibrary are the media
	// and the evidence outside the file the proposal was made from; an apply
	// skips the proposal when any of them changed.
	BlobID          string
	EvidenceTag     string
	EvidenceLibrary bool
}

func (proposal VRProposal) change() vrChange {
	return vrChange{presentationID: proposal.PresentationID, fromKind: proposal.FromKind,
		fromProjection: proposal.FromProjection, fromStereo: proposal.FromStereoLayout,
		fromLens: proposal.FromLensProfile, fromOrigin: proposal.FromOrigin,
		to: inferredPresentation{Kind: proposal.ToKind, Projection: proposal.ToProjection,
			StereoLayout: proposal.ToStereoLayout, EyeOrder: proposal.ToEyeOrder, FlatViewMode: proposal.ToFlatViewMode,
			LensProfile: proposal.ToLensProfile, HorizontalFOV: proposal.ToHorizontalFOV,
			VerticalFOV: proposal.ToVerticalFOV, EvidenceOrigin: proposal.ToOrigin, EvidenceValue: proposal.ToValue,
			Confidence: proposal.Confidence}}
}

// VRRunProgress is a run's checkpoint: where its walk is and what it counted.
type VRRunProgress struct {
	Cursor   string
	Done     bool
	Examined int64
	Changed  int64
	// ByRule counts proposals (dry run) or applied changes (apply) by rule.
	ByRule map[string]int64
	// Skipped counts presentations left alone, by reason.
	Skipped map[string]int64
}

type vrRunCounts struct {
	ByRule  map[string]int64 `json:"byRule"`
	Skipped map[string]int64 `json:"skipped"`
}

const maxVRReclassificationBatch = 500

func vrBatchLimit(limit int) int {
	if limit <= 0 || limit > maxVRReclassificationBatch {
		return maxVRReclassificationBatch
	}
	return limit
}

// VRReclassificationProgress reads a run's checkpoint; a run that has not
// committed a batch has the zero progress.
func (database *Database) VRReclassificationProgress(ctx context.Context, jobID string) (VRRunProgress, error) {
	return database.vrRunProgress(ctx, database.sql, jobID)
}

type vrQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (database *Database) vrRunProgress(ctx context.Context, querier vrQuerier, jobID string) (VRRunProgress, error) {
	return database.readVRRunProgress(ctx, querier, jobID, "")
}

// lockVRRunProgressTx creates a run's checkpoint row when it has none, then
// locks and reads it, so two overlapping attempts of a run never both record
// the same batch.
func (database *Database) lockVRRunProgressTx(ctx context.Context, tx *sql.Tx, jobID string) (VRRunProgress, error) {
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO vr_reclassification_checkpoints
		(job_id, cursor_id, done, examined, changed, counts_json, updated_at) VALUES (?, '', ?, 0, 0, ?, ?)
		ON CONFLICT (job_id) DO NOTHING`), jobID, false, `{"byRule":{},"skipped":{}}`,
		formatTime(time.Now().UTC())); err != nil {
		return VRRunProgress{}, fmt.Errorf("create vr reclassification checkpoint: %w", err)
	}
	return database.readVRRunProgress(ctx, tx, jobID, database.projectionWriteLock())
}

func (database *Database) readVRRunProgress(ctx context.Context, querier vrQuerier, jobID,
	lock string) (VRRunProgress, error) {
	progress := VRRunProgress{ByRule: map[string]int64{}, Skipped: map[string]int64{}}
	var countsJSON string
	err := querier.QueryRowContext(ctx, database.bind(`SELECT cursor_id, done, examined, changed, counts_json
		FROM vr_reclassification_checkpoints WHERE job_id = ?`+lock), jobID).Scan(&progress.Cursor, &progress.Done,
		&progress.Examined, &progress.Changed, &countsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return progress, nil
	}
	if err != nil {
		return VRRunProgress{}, fmt.Errorf("read vr reclassification checkpoint: %w", err)
	}
	var counts vrRunCounts
	if err := json.Unmarshal([]byte(countsJSON), &counts); err != nil {
		return VRRunProgress{}, fmt.Errorf("decode vr reclassification checkpoint: %w", err)
	}
	for key, value := range counts.ByRule {
		progress.ByRule[key] = value
	}
	for key, value := range counts.Skipped {
		progress.Skipped[key] = value
	}
	return progress, nil
}

func (database *Database) saveVRRunProgressTx(ctx context.Context, tx *sql.Tx, jobID string, progress VRRunProgress) error {
	counts, err := json.Marshal(vrRunCounts{ByRule: progress.ByRule, Skipped: progress.Skipped})
	if err != nil {
		return fmt.Errorf("encode vr reclassification checkpoint: %w", err)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO vr_reclassification_checkpoints
		(job_id, cursor_id, done, examined, changed, counts_json, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (job_id) DO UPDATE SET cursor_id = excluded.cursor_id, done = excluded.done,
		examined = excluded.examined, changed = excluded.changed, counts_json = excluded.counts_json,
		updated_at = excluded.updated_at`), jobID, progress.Cursor, progress.Done, progress.Examined,
		progress.Changed, string(counts), formatTime(time.Now().UTC())); err != nil {
		return fmt.Errorf("store vr reclassification checkpoint: %w", err)
	}
	return nil
}

// ProposeVRReclassificationBatch walks the next batch of a dry run: it reads
// the batch in a read-only transaction, then stores the batch's proposals
// and the advanced checkpoint in one transaction. Repeating a batch after a
// crash stores the same proposals once and counts them once.
func (database *Database) ProposeVRReclassificationBatch(ctx context.Context, jobID, libraryID string,
	limit int) (VRRunProgress, error) {
	progress, err := database.VRReclassificationProgress(ctx, jobID)
	if err != nil || progress.Done {
		return progress, err
	}
	proposals, examined, skipped, next, err := database.proposeVRPage(ctx, strings.TrimSpace(libraryID),
		progress.Cursor, vrBatchLimit(limit))
	if err != nil {
		return VRRunProgress{}, err
	}
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return VRRunProgress{}, fmt.Errorf("begin vr proposals: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// The checkpoint is locked and read again under the write: only the
	// attempt that still finds the cursor it walked from records the batch.
	current, err := database.lockVRRunProgressTx(ctx, tx, jobID)
	if err != nil {
		return VRRunProgress{}, err
	}
	if current.Cursor != progress.Cursor || current.Done {
		return current, nil
	}
	for _, proposal := range proposals {
		if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO vr_reclassification_proposals
			(job_id, presentation_id, scene_id, source_id, relative_path, rule, from_kind, from_projection,
			from_stereo_layout, from_lens_profile, from_origin, to_kind, to_projection, to_stereo_layout, to_eye_order,
			to_flat_view_mode, to_lens_profile, to_horizontal_fov, to_vertical_fov, to_origin, to_value, confidence,
			width, height, blob_id, evidence_tag, evidence_library)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (job_id, presentation_id) DO NOTHING`), jobID, proposal.PresentationID, proposal.SceneID,
			proposal.SourceID, truncateRunes(proposal.RelativePath, 4096), proposal.Rule, proposal.FromKind,
			proposal.FromProjection, proposal.FromStereoLayout, proposal.FromLensProfile, proposal.FromOrigin,
			proposal.ToKind, proposal.ToProjection, proposal.ToStereoLayout, proposal.ToEyeOrder,
			proposal.ToFlatViewMode, proposal.ToLensProfile, proposal.ToHorizontalFOV, proposal.ToVerticalFOV,
			proposal.ToOrigin, truncateRunes(proposal.ToValue, 80), proposal.Confidence, proposal.Width,
			proposal.Height, proposal.BlobID, truncateRunes(proposal.EvidenceTag, 240), proposal.EvidenceLibrary); err != nil {
			return VRRunProgress{}, fmt.Errorf("store vr proposal: %w", err)
		}
		current.ByRule[proposal.Rule]++
	}
	current.Examined += examined
	current.Changed += int64(len(proposals))
	for reason, count := range skipped {
		current.Skipped[reason] += count
	}
	current.Cursor, current.Done = next, next == ""
	if err := database.saveVRRunProgressTx(ctx, tx, jobID, current); err != nil {
		return VRRunProgress{}, err
	}
	if err := tx.Commit(); err != nil {
		return VRRunProgress{}, fmt.Errorf("commit vr proposals: %w", err)
	}
	return current, nil
}

// proposeVRPage runs the VR rules over one batch of a library's
// scanner-managed presentations after cursor, in presentation id order, in a
// read-only transaction. It returns the proposals, how many presentations it
// examined, why it left the rest, and the cursor of the next batch ("" when
// the library is done).
func (database *Database) proposeVRPage(ctx context.Context, libraryID, cursor string,
	limit int) ([]VRProposal, int64, map[string]int64, string, error) {
	skipped := map[string]int64{}
	tx, err := database.sql.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, nil, "", fmt.Errorf("begin vr reclassification batch: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT DISTINCT presentation_id FROM scanner_renditions
		WHERE library_id = ? AND managed = ? AND presentation_id > ? ORDER BY presentation_id LIMIT ?`),
		libraryID, true, cursor, limit)
	if err != nil {
		return nil, 0, nil, "", fmt.Errorf("list vr reclassification batch: %w", err)
	}
	presentationIDs := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, 0, nil, "", fmt.Errorf("scan vr reclassification batch: %w", err)
		}
		presentationIDs = append(presentationIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, 0, nil, "", fmt.Errorf("iterate vr reclassification batch: %w", err)
	}
	_ = rows.Close()
	if len(presentationIDs) == 0 {
		return []VRProposal{}, 0, skipped, "", nil
	}
	next := ""
	if len(presentationIDs) == limit {
		next = presentationIDs[len(presentationIDs)-1]
	}
	arguments := make([]any, 0, len(presentationIDs))
	for _, id := range presentationIDs {
		arguments = append(arguments, id)
	}
	candidates, err := database.loadVRCandidatesTx(ctx, tx, libraryID,
		`sr.presentation_id IN (`+placeholderList(len(presentationIDs))+`)`, arguments...)
	if err != nil {
		return nil, 0, nil, "", err
	}
	sceneIDs := []string{}
	for _, candidate := range candidates {
		if !slices.Contains(sceneIDs, candidate.sceneID) {
			sceneIDs = append(sceneIDs, candidate.sceneID)
		}
	}
	tags, err := database.sceneVRTagsTx(ctx, tx, sceneIDs)
	if err != nil {
		return nil, 0, nil, "", err
	}
	proposals := []VRProposal{}
	for _, candidate := range candidates {
		evaluation := evaluateVRCandidate(candidate, tags[candidate.sceneID])
		change, reason := vrReclassificationDecision(candidate, evaluation)
		if !change {
			skipped[reason]++
			continue
		}
		to := evaluation.inference
		value := to.EvidenceValue
		if value == "" {
			value = to.Projection
		}
		proposals = append(proposals, VRProposal{PresentationID: candidate.presentationID,
			SceneID: candidate.sceneID, SourceID: evaluation.location.sourceID, RelativePath: evaluation.location.path,
			Rule: vrReclassificationRule(to), FromKind: candidate.kind, FromProjection: candidate.projection,
			FromStereoLayout: candidate.stereo, FromLensProfile: candidate.lens, FromOrigin: candidate.origin,
			ToKind: to.Kind, ToProjection: to.Projection, ToStereoLayout: to.StereoLayout, ToEyeOrder: to.EyeOrder,
			ToFlatViewMode: to.FlatViewMode, ToLensProfile: to.LensProfile, ToHorizontalFOV: to.HorizontalFOV,
			ToVerticalFOV: to.VerticalFOV, ToOrigin: to.EvidenceOrigin, ToValue: value, Confidence: to.Confidence,
			Width: evaluation.width, Height: evaluation.height, BlobID: evaluation.blobID,
			EvidenceTag: evaluation.evidence.Tag, EvidenceLibrary: evaluation.evidence.Library})
	}
	return proposals, int64(len(candidates)), skipped, next, nil
}

// ApplyVRReclassificationBatch applies the next batch of a dry run's
// proposals for an apply run, in one transaction that also advances the
// apply's checkpoint and, when anything changed, announces the change. Each
// proposal is applied by applyVRChangeTx, under row locks, only while the
// presentation still matches what the dry run saw.
func (database *Database) ApplyVRReclassificationBatch(ctx context.Context, jobID, dryRunJobID string,
	limit int) (VRRunProgress, error) {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return VRRunProgress{}, fmt.Errorf("begin vr apply batch: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// An apply is a VR layout writer: the VR layout lock first, then each
	// presentation in ascending id order (the proposals' order).
	if err := database.lockVRLayoutTx(ctx, tx); err != nil {
		return VRRunProgress{}, err
	}
	progress, err := database.lockVRRunProgressTx(ctx, tx, jobID)
	if err != nil || progress.Done {
		return progress, err
	}
	proposals, err := database.listVRProposals(ctx, tx, dryRunJobID, "", progress.Cursor, vrBatchLimit(limit))
	if err != nil {
		return VRRunProgress{}, err
	}
	now := time.Now().UTC()
	applied := 0
	for _, proposal := range proposals {
		progress.Examined++
		change := proposal.change()
		change.verify = func() (string, string, error) { return database.verifyVRProposalTx(ctx, tx, proposal) }
		reason, err := database.applyVRChangeTx(ctx, tx, change, now)
		if err != nil {
			return VRRunProgress{}, err
		}
		if reason != "" {
			progress.Skipped[reason]++
			continue
		}
		applied++
		progress.Changed++
		progress.ByRule[proposal.Rule]++
	}
	if len(proposals) == vrBatchLimit(limit) {
		progress.Cursor = proposals[len(proposals)-1].PresentationID
	} else {
		progress.Done = true
	}
	if applied > 0 {
		if err := database.enqueueVRCatalogChangeTx(ctx, tx); err != nil {
			return VRRunProgress{}, err
		}
	}
	if err := database.saveVRRunProgressTx(ctx, tx, jobID, progress); err != nil {
		return VRRunProgress{}, err
	}
	if err := tx.Commit(); err != nil {
		return VRRunProgress{}, fmt.Errorf("commit vr apply batch: %w", err)
	}
	return progress, nil
}

// verifyVRProposalTx checks, under the writer locks, that a proposal still
// holds: the presentation's file is the same blob with the same frame, and
// the VR rules, run again over the current evidence, still propose the same
// presentation for the same reason. A different file at the same path is
// "media_changed"; a removed tag, a VR library turned off, or any other
// change in what the rules decide is "evidence_changed".
func (database *Database) verifyVRProposalTx(ctx context.Context, tx *sql.Tx,
	proposal VRProposal) (string, string, error) {
	var libraryID string
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT library_id FROM scenes WHERE id = ?`), proposal.SceneID).
		Scan(&libraryID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "missing", "", nil
		}
		return "", "", fmt.Errorf("read proposal scene: %w", err)
	}
	candidates, err := database.loadVRCandidatesTx(ctx, tx, libraryID, `sr.presentation_id = ?`, proposal.PresentationID)
	if err != nil {
		return "", "", err
	}
	if len(candidates) == 0 {
		return "missing", "", nil
	}
	tags, err := database.sceneVRTagsTx(ctx, tx, []string{candidates[0].sceneID})
	if err != nil {
		return "", "", err
	}
	evaluation := evaluateVRCandidate(candidates[0], tags[candidates[0].sceneID])
	if !evaluation.available || evaluation.blobID != proposal.BlobID || evaluation.width != proposal.Width ||
		evaluation.height != proposal.Height {
		return "media_changed", "", nil
	}
	to := evaluation.inference
	// The evidence outside the file counts where it supports the proposal:
	// the tag for a tag rule, the VR library setting for a library rule.
	supportsTag := proposal.ToOrigin == vrOriginTag || proposal.ToOrigin == vrOriginTagLibrary
	supportsLibrary := proposal.ToOrigin == vrOriginLibrary || proposal.ToOrigin == vrOriginTagLibrary
	if (supportsTag && evaluation.evidence.Tag != proposal.EvidenceTag) ||
		(supportsLibrary && evaluation.evidence.Library != proposal.EvidenceLibrary) ||
		to.Kind != proposal.ToKind || to.Projection != proposal.ToProjection ||
		to.StereoLayout != proposal.ToStereoLayout || !strings.EqualFold(to.LensProfile, proposal.ToLensProfile) ||
		to.EvidenceOrigin != proposal.ToOrigin {
		return "evidence_changed", "", nil
	}
	return "", evaluation.source(), nil
}

const vrProposalColumns = `presentation_id, scene_id, source_id, relative_path, rule, from_kind, from_projection,
	from_stereo_layout, from_lens_profile, from_origin, to_kind, to_projection, to_stereo_layout, to_eye_order,
	to_flat_view_mode, to_lens_profile, to_horizontal_fov, to_vertical_fov, to_origin, to_value, confidence, width,
	height, blob_id, evidence_tag, evidence_library`

type vrRowsQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func scanVRProposals(rows *sql.Rows) ([]VRProposal, error) {
	defer rows.Close()
	proposals := []VRProposal{}
	for rows.Next() {
		var item VRProposal
		if err := rows.Scan(&item.PresentationID, &item.SceneID, &item.SourceID, &item.RelativePath, &item.Rule,
			&item.FromKind, &item.FromProjection, &item.FromStereoLayout, &item.FromLensProfile, &item.FromOrigin,
			&item.ToKind, &item.ToProjection, &item.ToStereoLayout, &item.ToEyeOrder, &item.ToFlatViewMode,
			&item.ToLensProfile, &item.ToHorizontalFOV, &item.ToVerticalFOV, &item.ToOrigin, &item.ToValue,
			&item.Confidence, &item.Width, &item.Height, &item.BlobID, &item.EvidenceTag,
			&item.EvidenceLibrary); err != nil {
			return nil, fmt.Errorf("scan vr proposal: %w", err)
		}
		proposals = append(proposals, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate vr proposals: %w", err)
	}
	return proposals, nil
}

func (database *Database) listVRProposals(ctx context.Context, querier vrRowsQuerier, jobID, rule, after string,
	limit int) ([]VRProposal, error) {
	query := `SELECT ` + vrProposalColumns + ` FROM vr_reclassification_proposals WHERE job_id = ? AND presentation_id > ?`
	arguments := []any{jobID, after}
	if rule != "" {
		query += ` AND rule = ?`
		arguments = append(arguments, rule)
	}
	query += ` ORDER BY presentation_id LIMIT ?`
	arguments = append(arguments, limit)
	rows, err := querier.QueryContext(ctx, database.bind(query), arguments...)
	if err != nil {
		return nil, fmt.Errorf("list vr proposals: %w", err)
	}
	return scanVRProposals(rows)
}

// maxVRProposalPage bounds one page of a run's proposals.
const maxVRProposalPage = 1000

// ListVRProposals returns a page of a dry run's proposals in presentation id
// order, optionally of one rule, and the cursor of the next page ("" at the
// end).
func (database *Database) ListVRProposals(ctx context.Context, jobID, rule, after string,
	limit int) ([]VRProposal, string, error) {
	if limit <= 0 || limit > maxVRProposalPage {
		limit = maxVRProposalPage
	}
	proposals, err := database.listVRProposals(ctx, database.sql, jobID, rule, after, limit+1)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(proposals) > limit {
		proposals = proposals[:limit]
		next = proposals[limit-1].PresentationID
	}
	return proposals, next, nil
}

// VRProposalSamples returns up to perRule of a dry run's proposals for each
// rule, by rule and presentation id.
func (database *Database) VRProposalSamples(ctx context.Context, jobID string, perRule int) ([]VRProposal, error) {
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT `+vrProposalColumns+` FROM (
		SELECT proposal.*, ROW_NUMBER() OVER (PARTITION BY rule ORDER BY presentation_id) AS position
		FROM vr_reclassification_proposals proposal WHERE job_id = ?) ranked
		WHERE position <= ? ORDER BY rule, presentation_id`), jobID, perRule)
	if err != nil {
		return nil, fmt.Errorf("list vr proposal samples: %w", err)
	}
	return scanVRProposals(rows)
}

// CountVRProposals counts a dry run's proposals.
func (database *Database) CountVRProposals(ctx context.Context, jobID string) (int64, error) {
	var count int64
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM vr_reclassification_proposals
		WHERE job_id = ?`), jobID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count vr proposals: %w", err)
	}
	return count, nil
}

// CountScannerManagedPresentations counts a library's scanner-managed
// presentations, the ones a VR reclassification walks.
func (database *Database) CountScannerManagedPresentations(ctx context.Context, libraryID string) (int64, error) {
	if _, err := database.GetLibrary(ctx, libraryID); err != nil {
		return 0, err
	}
	var count int64
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(DISTINCT presentation_id)
		FROM scanner_renditions WHERE library_id = ? AND managed = ?`), strings.TrimSpace(libraryID), true).Scan(&count); err != nil {
		return 0, fmt.Errorf("count scanner-managed presentations: %w", err)
	}
	return count, nil
}

// CountUnmanagedScannerPresentations counts the presentations of a library
// the scanner found files for but does not manage: Stash-imported or
// operator-authored graphs it adopted. The VR rules never change them, and a
// VR reclassification reports how many it left alone.
func (database *Database) CountUnmanagedScannerPresentations(ctx context.Context, libraryID string) (int64, error) {
	var count int64
	if err := database.sql.QueryRowContext(ctx, database.bind(`SELECT COUNT(DISTINCT presentation_id)
		FROM scanner_renditions unmanaged WHERE unmanaged.library_id = ? AND unmanaged.managed = ?
		AND NOT EXISTS (SELECT 1 FROM scanner_renditions managed WHERE managed.library_id = unmanaged.library_id
			AND managed.presentation_id = unmanaged.presentation_id AND managed.managed = ?)`),
		strings.TrimSpace(libraryID), false, true).Scan(&count); err != nil {
		return 0, fmt.Errorf("count unmanaged scanner presentations: %w", err)
	}
	return count, nil
}
