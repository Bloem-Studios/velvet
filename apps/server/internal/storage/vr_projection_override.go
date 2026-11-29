package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// An administrator's correction of a presentation's projection.
// A wrong filename marker ("scene_vr180.mp4" that is flat) wins over weaker
// evidence for the same bytes, and a review only freezes the current layout,
// so an administrator can set the layout (origin "manual", accepted), which
// outranks every inferred origin until the bytes change, or reset it, which
// drops the manual or reviewed evidence and runs the detector again. Both are
// VR layout writers (lockVRLayoutTx), and both carry the revision the
// administrator read and are refused when anything about the projection
// changed since.

var (
	// ErrPresentationProjectionNotFound reports a presentation that is not
	// in the library.
	ErrPresentationProjectionNotFound = errors.New("presentation not found")
	// ErrPresentationProjectionInvalid reports a layout Core does not model.
	ErrPresentationProjectionInvalid = errors.New("invalid presentation projection")
	// ErrPresentationNotScannerManaged reports a reset of a presentation the
	// scanner does not manage, which has no file evidence to detect from.
	ErrPresentationNotScannerManaged = errors.New("presentation is not scanner managed")
	// ErrPresentationOffline reports a reset of a scanner-managed
	// presentation none of whose files is available to detect from.
	ErrPresentationOffline = errors.New("presentation has no available file")
)

// PresentationProjectionOverride is the layout an administrator sets.
type PresentationProjectionOverride struct {
	Kind, Projection, StereoLayout, EyeOrder, LensProfile string
}

// PresentationProjectionState is a presentation's layout and its evidence.
// Revision changes with any field of either, the review included; a review,
// set, or reset names the revision it was made from.
type PresentationProjectionState struct {
	PresentationID                                        string
	Kind, Projection, StereoLayout, EyeOrder, LensProfile string
	HorizontalFOV, VerticalFOV                            float64
	Evidence                                              *ProjectionEvidence
	Revision                                              string
}

// projectionOverrideLayout validates an administrator's layout and fills in
// what Core derives from it: the field of view and the flat view mode.
func projectionOverrideLayout(override PresentationProjectionOverride) (inferredPresentation, error) {
	layout := inferredPresentation{Kind: strings.TrimSpace(override.Kind),
		Projection: strings.TrimSpace(override.Projection), StereoLayout: strings.TrimSpace(override.StereoLayout),
		EyeOrder: strings.TrimSpace(override.EyeOrder), LensProfile: strings.TrimSpace(override.LensProfile),
		EvidenceOrigin: vrOriginManual, Confidence: 1}
	switch layout.StereoLayout {
	case "mono", "side_by_side", "top_bottom":
	default:
		return layout, ErrPresentationProjectionInvalid
	}
	if len(layout.LensProfile) > 80 {
		return layout, ErrPresentationProjectionInvalid
	}
	switch layout.Kind {
	case "flat":
		if layout.Projection != "rectilinear" || layout.StereoLayout != "mono" || layout.LensProfile != "" ||
			(layout.EyeOrder != "" && layout.EyeOrder != "not_applicable") {
			return layout, ErrPresentationProjectionInvalid
		}
		layout.EyeOrder, layout.FlatViewMode = "not_applicable", "native"
	case "vr":
		switch {
		case layout.Projection == "equirectangular_180":
			layout.HorizontalFOV, layout.VerticalFOV = 180, 180
		case layout.Projection == "equirectangular_360", layout.Projection == "cubemap_360":
			layout.HorizontalFOV, layout.VerticalFOV = 360, 180
		case strings.HasPrefix(layout.Projection, "fisheye_"):
			degrees, err := strconv.Atoi(strings.TrimPrefix(layout.Projection, "fisheye_"))
			if err != nil || degrees < 120 || degrees > 240 {
				return layout, ErrPresentationProjectionInvalid
			}
			layout.HorizontalFOV, layout.VerticalFOV = float64(degrees), float64(degrees)
		default:
			return layout, ErrPresentationProjectionInvalid
		}
		if layout.LensProfile != "" && !strings.HasPrefix(layout.Projection, "fisheye_") {
			return layout, ErrPresentationProjectionInvalid
		}
		switch layout.EyeOrder {
		case "":
			layout.EyeOrder = "unspecified"
		case "unspecified", "left_first", "right_first":
		case "not_applicable":
			if layout.StereoLayout != "mono" {
				return layout, ErrPresentationProjectionInvalid
			}
		default:
			return layout, ErrPresentationProjectionInvalid
		}
		layout.FlatViewMode = "viewport"
	default:
		return layout, ErrPresentationProjectionInvalid
	}
	layout.EvidenceValue = layout.Projection
	if err := validatePresentationRendering(defaultPresentationRendering(layout.Projection, layout.StereoLayout,
		layout.EyeOrder, layout.LensProfile, layout.HorizontalFOV, layout.VerticalFOV), layout.Projection,
		layout.HorizontalFOV, layout.VerticalFOV); err != nil {
		return layout, ErrPresentationProjectionInvalid
	}
	return layout, nil
}

// beginPresentationProjectionTx opens a transaction, takes the VR layout
// lock, checks the presentation belongs to the library, locks it and its
// evidence, and checks the expected revision.
func (database *Database) beginPresentationProjectionTx(ctx context.Context, libraryID, presentationID string,
	expected ProjectionEvidenceExpectation) (*sql.Tx, lockedProjection, error) {
	tx, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, lockedProjection{}, fmt.Errorf("begin presentation projection: %w", err)
	}
	if err := database.lockVRLayoutTx(ctx, tx); err != nil {
		_ = tx.Rollback()
		return nil, lockedProjection{}, err
	}
	var count int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM presentations presentation
		JOIN editions edition ON edition.id = presentation.edition_id
		JOIN scenes scene ON scene.id = edition.scene_id
		WHERE presentation.id = ? AND scene.library_id = ?`), presentationID, libraryID).Scan(&count); err != nil {
		_ = tx.Rollback()
		return nil, lockedProjection{}, fmt.Errorf("find presentation: %w", err)
	}
	if count == 0 {
		_ = tx.Rollback()
		return nil, lockedProjection{}, ErrPresentationProjectionNotFound
	}
	locked, err := database.lockProjectionTx(ctx, tx, presentationID)
	if err != nil {
		_ = tx.Rollback()
		return nil, lockedProjection{}, err
	}
	if !locked.found {
		_ = tx.Rollback()
		return nil, lockedProjection{}, ErrPresentationProjectionNotFound
	}
	if locked.revision() != expected.Revision {
		_ = tx.Rollback()
		return nil, lockedProjection{}, ErrProjectionEvidenceChanged
	}
	return tx, locked, nil
}

// SetPresentationProjection stores an administrator's layout for a
// presentation, with evidence origin "manual" and review "accepted". It is
// refused with ErrProjectionEvidenceChanged when the projection's revision is
// not the expected one.
func (database *Database) SetPresentationProjection(ctx context.Context, libraryID, presentationID string,
	override PresentationProjectionOverride, expected ProjectionEvidenceExpectation) (PresentationProjectionState, error) {
	layout, err := projectionOverrideLayout(override)
	if err != nil {
		return PresentationProjectionState{}, err
	}
	presentationID = strings.TrimSpace(presentationID)
	tx, _, err := database.beginPresentationProjectionTx(ctx, strings.TrimSpace(libraryID), presentationID, expected)
	if err != nil {
		return PresentationProjectionState{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := database.storeVRLayoutTx(ctx, tx, presentationID, layout); err != nil {
		return PresentationProjectionState{}, err
	}
	now := formatTime(time.Now().UTC())
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM projection_evidence WHERE presentation_id = ?`),
		presentationID); err != nil {
		return PresentationProjectionState{}, fmt.Errorf("replace projection evidence: %w", err)
	}
	if _, err := tx.ExecContext(ctx, database.bind(`INSERT INTO projection_evidence
		(presentation_id, value, origin, confidence, review_status, observed_at, updated_at)
		VALUES (?, ?, ?, ?, 'accepted', ?, ?)`), presentationID, layout.EvidenceValue, vrOriginManual, 1.0, now,
		now); err != nil {
		return PresentationProjectionState{}, fmt.Errorf("store manual projection evidence: %w", err)
	}
	// The correction is for the rendition the rules read and its bytes,
	// whether or not its file is available now.
	source, err := database.presentationCorrectionSourceTx(ctx, tx, strings.TrimSpace(libraryID), presentationID)
	if err != nil {
		return PresentationProjectionState{}, err
	}
	if err := database.recordEvidenceSourceTx(ctx, tx, presentationID, source); err != nil {
		return PresentationProjectionState{}, err
	}
	if err := database.enqueueVRCatalogChangeTx(ctx, tx); err != nil {
		return PresentationProjectionState{}, err
	}
	if err := tx.Commit(); err != nil {
		return PresentationProjectionState{}, fmt.Errorf("commit presentation projection: %w", err)
	}
	return database.GetPresentationProjection(ctx, libraryID, presentationID)
}

// presentationCorrectionSourceTx is the decision source an administrator's
// correction of a presentation is for (vrCorrectionSource), or "" when the
// scanner does not manage it.
func (database *Database) presentationCorrectionSourceTx(ctx context.Context, tx *sql.Tx, libraryID,
	presentationID string) (string, error) {
	candidates, err := database.loadVRCandidatesTx(ctx, tx, libraryID, `sr.presentation_id = ?`, presentationID)
	if err != nil || len(candidates) == 0 {
		return "", err
	}
	tags, err := database.sceneVRTagsTx(ctx, tx, []string{candidates[0].sceneID})
	if err != nil {
		return "", err
	}
	return vrCorrectionSource(candidates[0], tags[candidates[0].sceneID]), nil
}

// ResetPresentationProjection drops a presentation's manual or reviewed
// evidence and runs the detector again under the writer locks, over the
// presentation's current files and evidence (filename evidence included), so
// a corrected filename takes effect. Only scanner-managed presentations can
// be reset (ErrPresentationNotScannerManaged), and only while one of their
// files is available (ErrPresentationOffline).
func (database *Database) ResetPresentationProjection(ctx context.Context, libraryID, presentationID string,
	expected ProjectionEvidenceExpectation) (PresentationProjectionState, error) {
	libraryID, presentationID = strings.TrimSpace(libraryID), strings.TrimSpace(presentationID)
	tx, _, err := database.beginPresentationProjectionTx(ctx, libraryID, presentationID, expected)
	if err != nil {
		return PresentationProjectionState{}, err
	}
	defer func() { _ = tx.Rollback() }()
	candidates, err := database.loadVRCandidatesTx(ctx, tx, libraryID, `sr.presentation_id = ?`, presentationID)
	if err != nil {
		return PresentationProjectionState{}, err
	}
	if len(candidates) == 0 {
		return PresentationProjectionState{}, ErrPresentationNotScannerManaged
	}
	tags, err := database.sceneVRTagsTx(ctx, tx, []string{candidates[0].sceneID})
	if err != nil {
		return PresentationProjectionState{}, err
	}
	evaluation := evaluateVRCandidate(candidates[0], tags[candidates[0].sceneID])
	if !evaluation.available {
		return PresentationProjectionState{}, ErrPresentationOffline
	}
	if err := database.storeVRLayoutTx(ctx, tx, presentationID, evaluation.inference); err != nil {
		return PresentationProjectionState{}, err
	}
	if _, err := tx.ExecContext(ctx, database.bind(`DELETE FROM projection_evidence WHERE presentation_id = ?`),
		presentationID); err != nil {
		return PresentationProjectionState{}, fmt.Errorf("drop projection evidence: %w", err)
	}
	if err := database.upsertProjectionEvidence(ctx, tx, presentationID, evaluation.inference, time.Now().UTC()); err != nil {
		return PresentationProjectionState{}, err
	}
	if err := database.recordEvidenceSourceTx(ctx, tx, presentationID, evaluation.source()); err != nil {
		return PresentationProjectionState{}, err
	}
	if err := database.enqueueVRCatalogChangeTx(ctx, tx); err != nil {
		return PresentationProjectionState{}, err
	}
	if err := tx.Commit(); err != nil {
		return PresentationProjectionState{}, fmt.Errorf("commit presentation projection reset: %w", err)
	}
	return database.GetPresentationProjection(ctx, libraryID, presentationID)
}

// vrProjectionAfterRead, when set by a test, runs after a projection read
// and before it is returned.
var vrProjectionAfterRead func()

// GetPresentationProjection reads a presentation's layout and evidence, and
// the revision of exactly what it returns: one statement reads all of it, so
// a change that commits meanwhile is either wholly in the result or wholly
// after it, and a write naming this revision is refused after such a change.
func (database *Database) GetPresentationProjection(ctx context.Context, libraryID,
	presentationID string) (PresentationProjectionState, error) {
	state := PresentationProjectionState{PresentationID: strings.TrimSpace(presentationID)}
	var read lockedProjection
	var evidencePresent bool
	var evidence ProjectionEvidence
	var observedAt, updatedAt string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT presentation.kind, presentation.projection,
		presentation.stereo_layout, presentation.eye_order, presentation.flat_view_mode,
		COALESCE(presentation.lens_profile, ''), presentation.horizontal_fov, presentation.vertical_fov,
		evidence.presentation_id IS NOT NULL, COALESCE(evidence.value, ''), COALESCE(evidence.origin, ''),
		COALESCE(evidence.confidence, 0), COALESCE(evidence.review_status, ''), COALESCE(evidence.observed_at, ''),
		COALESCE(evidence.updated_at, '')
		FROM presentations presentation
		JOIN editions edition ON edition.id = presentation.edition_id
		JOIN scenes scene ON scene.id = edition.scene_id
		LEFT JOIN projection_evidence evidence ON evidence.presentation_id = presentation.id
		WHERE presentation.id = ? AND scene.library_id = ?`), state.PresentationID, strings.TrimSpace(libraryID)).Scan(
		&read.kind, &read.projection, &read.stereo, &read.eyeOrder, &read.flatView, &read.lens, &read.horizontalFOV,
		&read.verticalFOV, &evidencePresent, &read.value, &read.origin, &read.confidence, &read.review, &observedAt,
		&updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return PresentationProjectionState{}, ErrPresentationProjectionNotFound
	}
	if err != nil {
		return PresentationProjectionState{}, fmt.Errorf("read presentation projection: %w", err)
	}
	if vrProjectionAfterRead != nil {
		vrProjectionAfterRead()
	}
	read.found, read.evidence = true, evidencePresent
	state.Kind, state.Projection, state.StereoLayout, state.EyeOrder, state.LensProfile = read.kind,
		read.projection, read.stereo, read.eyeOrder, read.lens
	state.HorizontalFOV, state.VerticalFOV = read.horizontalFOV, read.verticalFOV
	if evidencePresent {
		evidence = ProjectionEvidence{PresentationID: state.PresentationID, Value: read.value, Origin: read.origin,
			Confidence: read.confidence, ReviewStatus: read.review}
		if evidence.ObservedAt, err = parseTime(observedAt); err != nil {
			return PresentationProjectionState{}, err
		}
		if evidence.UpdatedAt, err = parseTime(updatedAt); err != nil {
			return PresentationProjectionState{}, err
		}
		state.Evidence = &evidence
	}
	state.Revision = read.revision()
	return state, nil
}
