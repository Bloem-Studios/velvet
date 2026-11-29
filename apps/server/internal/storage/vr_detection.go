package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/filenameparser"
	"github.com/Velvet-Project/velvet-server/internal/namekey"
)

// VR detection beyond the file itself.
//
// A presentation is VR when probed spherical metadata or an explicit filename
// says so (inferPresentationWithEvidence). Two more kinds of evidence count
// when neither says anything:
//
//   - the scene carries a VR tag: a tag whose name, or a recorded alias, has
//     the name match key of one of the configured VR tag names
//     (DefaultVRTagNames unless SetVRTagNames replaced them);
//   - the file sits in a library source marked "VR library".
//
// Neither is enough alone: the frame must also be VR-shaped, and the shape
// chooses the layout (vrEvidenceLayout). Probed metadata, explicit filenames,
// reviewed evidence, and presentations the scanner does not manage are never
// changed by these rules.

// Projection evidence origins of the rules above. A presentation with one of
// these origins is re-evaluated when its evidence changes, and goes back to
// flat when the evidence goes.
const (
	vrOriginTag            = "tag"
	vrOriginLibrary        = "library"
	vrOriginTagLibrary     = "tag_library"
	vrOriginFilenameCanvas = "filename_canvas"
	// vrOriginManual is an administrator's projection
	// (SetPresentationProjection). It outranks every inferred origin for its
	// bytes and is replaced when the bytes change.
	vrOriginManual = "manual"
)

// DefaultVRTagNames are the tag names that mark a scene VR when the server
// configuration names none. They are StashDB's VR tags.
var DefaultVRTagNames = []string{"Virtual Reality", "180°"}

// maxVRTagNames bounds the configured VR tag names.
const maxVRTagNames = 32

// vrEvidence is VR evidence from outside the file.
type vrEvidence struct {
	// Tag is the name of the scene's matching VR tag, or "".
	Tag string
	// Library is true when an available location of the file is in a
	// source marked as a VR library.
	Library bool
}

func isVRContextOrigin(origin string) bool {
	switch origin {
	case vrOriginTag, vrOriginLibrary, vrOriginTagLibrary, vrOriginFilenameCanvas:
		return true
	}
	return false
}

// vrFrameShape names a frame that can hold a VR picture: "wide" is 2:1 (a
// side-by-side VR180 pair, or one mono 360 sphere) and "square" is 1:1 (one
// mono VR180 eye, or a top-bottom 360 pair). 16:9 and every other shape is
// "". Small frames are never VR-shaped.
func vrFrameShape(width, height int64) string {
	if width < 1920 || height <= 0 {
		return ""
	}
	switch {
	case width*50 >= height*99 && width*50 <= height*101:
		return "wide"
	case width*50 >= height*49 && width*50 <= height*51:
		return "square"
	}
	return ""
}

type vrLayout struct {
	projection, stereo, origin string
	confidence                 float64
	// value is the evidence value; it names a stereo word the frame
	// contradicted and the rule ignored.
	value string
}

// vrEvidenceLayout applies the tag, VR library, and stereo-word rules to a
// file that probed metadata and its filename leave flat. With a VR tag or a
// VR library, a 2:1 frame is side-by-side VR180 and a square frame is mono
// VR180, or top-bottom 360 when the name carries a 360 or a top-bottom word.
// A bare 360, a mono word, or probed mono never turns a 2:1 frame into mono
// 360: only explicit 360 evidence does, and explicit evidence is already
// decided by the filename rule. Without a tag or VR library, a stereo word is
// evidence only in the frame it describes: side-by-side words in a 2:1
// frame, top-bottom words in a square one.
func vrEvidenceLayout(inspection InspectionResult, hint filenameparser.VRHint, evidence vrEvidence) (vrLayout, bool) {
	shape := vrFrameShape(inspection.Width, inspection.Height)
	if shape == "" {
		return vrLayout{}, false
	}
	stereo := hint.StereoLayout
	if raw := strings.TrimSpace(inspection.StereoMode); raw != "" {
		stereo = normalizeStereoMode(raw, "", filenameparser.VRHint{})
	}
	var layout vrLayout
	switch {
	case evidence.Tag != "" && evidence.Library:
		layout.origin, layout.confidence = vrOriginTagLibrary, 0.8
	case evidence.Tag != "":
		layout.origin, layout.confidence = vrOriginTag, 0.7
	case evidence.Library:
		layout.origin, layout.confidence = vrOriginLibrary, 0.6
	case shape == "wide" && stereo == "side_by_side", shape == "square" && stereo == "top_bottom":
		layout.origin, layout.confidence = vrOriginFilenameCanvas, 0.5
	default:
		return vrLayout{}, false
	}
	// A stereo word the frame contradicts (two stacked eyes in a 2:1 frame,
	// two side-by-side eyes in a square one) is dropped, not the tag or VR
	// library evidence; the evidence value records the ignored word.
	ignored := ""
	if (shape == "wide" && stereo == "top_bottom") || (shape == "square" && stereo == "side_by_side") {
		ignored, stereo = stereo, ""
	}
	switch shape {
	case "wide":
		layout.projection, layout.stereo = "equirectangular_180", "side_by_side"
	case "square":
		if hint.Degrees == 360 || stereo == "top_bottom" {
			layout.projection, layout.stereo = "equirectangular_360", "top_bottom"
		} else {
			layout.projection, layout.stereo = "equirectangular_180", "mono"
		}
	}
	layout.value = layout.projection
	if ignored != "" {
		layout.value = layout.projection + "; ignored " + ignored + " word"
	}
	return layout, true
}

// SetVRTagNames replaces the tag names that mark a scene VR. Blank and
// repeated names (by name match key) are dropped and at most 32 are kept; an
// empty list turns the tag rule off.
func (database *Database) SetVRTagNames(names []string) {
	cleaned := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		key := namekey.Key(name)
		if key == "" || seen[key] || len(cleaned) == maxVRTagNames {
			continue
		}
		seen[key] = true
		cleaned = append(cleaned, name)
	}
	database.vrTagNames.Store(&cleaned)
}

// VRTagNames returns the tag names that mark a scene VR.
func (database *Database) VRTagNames() []string {
	if names := database.vrTagNames.Load(); names != nil {
		return slices.Clone(*names)
	}
	return slices.Clone(DefaultVRTagNames)
}

// vrTagKeys maps the name match key of each VR tag name to the name.
func (database *Database) vrTagKeys() map[string]string {
	keys := map[string]string{}
	for _, name := range database.VRTagNames() {
		if key := namekey.Key(name); key != "" {
			keys[key] = name
		}
	}
	return keys
}

// vrTagNamesTx returns which of entityIDs are VR tags, each with the
// configured name it matched: a tag whose name has a VR tag name's match key,
// or that has a recorded alias (an aliases claim or override) with one. It
// reads only the named entities, so its cost follows the tags a caller holds,
// not the library.
func (database *Database) vrTagNamesTx(ctx context.Context, tx *sql.Tx, entityIDs []string) (map[string]string, error) {
	keys := database.vrTagKeys()
	tags := map[string]string{}
	if len(keys) == 0 || len(entityIDs) == 0 {
		return tags, nil
	}
	arguments := []any{CatalogEntityTag}
	for _, id := range entityIDs {
		arguments = append(arguments, id)
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT id, name FROM catalog_entities
		WHERE kind = ? AND id IN (`+placeholderList(len(entityIDs))+`)`), arguments...)
	if err != nil {
		return nil, fmt.Errorf("read vr tag candidates: %w", err)
	}
	unmatched := []any{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan vr tag candidate: %w", err)
		}
		if configured, ok := keys[namekey.Key(name)]; ok {
			tags[id] = configured
		} else {
			unmatched = append(unmatched, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate vr tag candidates: %w", err)
	}
	_ = rows.Close()
	if len(unmatched) == 0 {
		return tags, nil
	}
	aliasArguments := append(append([]any{}, unmatched...), unmatched...)
	aliasRows, err := tx.QueryContext(ctx, database.bind(`SELECT entity_id, value_json FROM relational_metadata_claims
		WHERE field_name = 'aliases' AND entity_id IN (`+placeholderList(len(unmatched))+`)
		UNION ALL
		SELECT entity_id, value_json FROM metadata_overrides
		WHERE field_name = 'aliases' AND active_key = 'active' AND entity_id IN (`+placeholderList(len(unmatched))+`)`),
		aliasArguments...)
	if err != nil {
		return nil, fmt.Errorf("read vr tag aliases: %w", err)
	}
	defer aliasRows.Close()
	for aliasRows.Next() {
		var id, value string
		if err := aliasRows.Scan(&id, &value); err != nil {
			return nil, fmt.Errorf("scan vr tag alias: %w", err)
		}
		if _, known := tags[id]; known {
			continue
		}
		for _, key := range akaMatchKeys(value) {
			if configured, ok := keys[key]; ok {
				tags[id] = configured
				break
			}
		}
	}
	if err := aliasRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate vr tag aliases: %w", err)
	}
	return tags, nil
}

// sceneVRTagsTx returns, for each scene that has one, the configured name of
// its VR tag (the first by name when it has several).
func (database *Database) sceneVRTagsTx(ctx context.Context, tx *sql.Tx, sceneIDs []string) (map[string]string, error) {
	result := map[string]string{}
	if len(sceneIDs) == 0 || len(database.vrTagKeys()) == 0 {
		return result, nil
	}
	arguments := []any{CatalogEntityTag}
	for _, id := range sceneIDs {
		arguments = append(arguments, id)
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT relationship.scene_id, relationship.entity_id
		FROM scene_entity_relationships relationship
		JOIN catalog_entities entity ON entity.id = relationship.entity_id AND entity.kind = ?
		WHERE relationship.scene_id IN (`+placeholderList(len(sceneIDs))+`)`), arguments...)
	if err != nil {
		return nil, fmt.Errorf("list scene tags: %w", err)
	}
	type link struct{ sceneID, tagID string }
	links := []link{}
	tagIDs := []string{}
	seen := map[string]bool{}
	for rows.Next() {
		var item link
		if err := rows.Scan(&item.sceneID, &item.tagID); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan scene tag: %w", err)
		}
		links = append(links, item)
		if !seen[item.tagID] {
			seen[item.tagID] = true
			tagIDs = append(tagIDs, item.tagID)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate scene tags: %w", err)
	}
	_ = rows.Close()
	sort.Strings(tagIDs)
	tags, err := database.vrTagNamesTx(ctx, tx, tagIDs)
	if err != nil {
		return nil, err
	}
	for _, item := range links {
		if name, ok := tags[item.tagID]; ok && (result[item.sceneID] == "" || name < result[item.sceneID]) {
			result[item.sceneID] = name
		}
	}
	return result, nil
}

func placeholderList(count int) string {
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

// vrEvidenceTx reads the VR evidence outside one managed rendition's file:
// its scene's VR tag and whether the blob is in a VR library source.
func (database *Database) vrEvidenceTx(ctx context.Context, tx *sql.Tx, libraryID, sceneID,
	blobID string) (vrEvidence, error) {
	var evidence vrEvidence
	var count int
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM file_locations location
		JOIN library_sources source ON source.id = location.source_id
		WHERE location.library_id = ? AND location.blob_id = ? AND location.available = ? AND source.vr_library = ?`),
		libraryID, blobID, true, true).Scan(&count); err != nil {
		return vrEvidence{}, fmt.Errorf("read vr library evidence: %w", err)
	}
	evidence.Library = count > 0
	if sceneID == "" {
		return evidence, nil
	}
	tags, err := database.sceneVRTagsTx(ctx, tx, []string{sceneID})
	if err != nil {
		return vrEvidence{}, err
	}
	evidence.Tag = tags[sceneID]
	return evidence, nil
}

// vrCandidate is one scanner-managed presentation the VR rules may change.
type vrCandidate struct {
	presentationID, sceneID                            string
	kind, projection, stereo, eyeOrder, flatView, lens string
	horizontalFOV, verticalFOV                         float64
	origin, review                                     string
	// evidenceSource is the decision source the evidence was decided from
	// (vrDecisionSource), "" when unknown.
	evidenceSource string
	renditions     []*vrCandidateRendition
}

// vrDecisionSource names what a VR decision describes: the scanner-managed
// rendition the rules read (the strongest available one,
// evaluateVRCandidate) and its blob. A transfer of that rendition to new
// bytes, or another rendition becoming the strongest, changes it; a rename,
// a rescan, a tag, a review, or a rendition the rules do not read does not.
func vrDecisionSource(renditionID, blobID string) string {
	if renditionID == "" || blobID == "" {
		return ""
	}
	return renditionID + ":" + blobID
}

// recordEvidenceSourceTx records on a presentation's projection evidence the
// source its decision was made from. Every run-time evidence writer calls it
// with the source it read, never one read again afterwards, so a decision
// whose bytes moved meanwhile keeps the old source and the request the move
// queued corrects it.
func (database *Database) recordEvidenceSourceTx(ctx context.Context, tx *sql.Tx, presentationID,
	source string) error {
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE projection_evidence SET evidence_source = ?
		WHERE presentation_id = ?`), source, presentationID); err != nil {
		return fmt.Errorf("record projection evidence source: %w", err)
	}
	return nil
}

// backfillMultiRenditionEvidenceSourcesTx records, for the evidence of every
// presentation with several scanner-managed renditions that has no decision
// source yet, the rendition the rules read, chosen whether or not its file is
// available (vrCorrectionSource). The migration that adds evidence sources
// runs it once; such presentations are rare, so it reads them in batches.
func (database *Database) backfillMultiRenditionEvidenceSourcesTx(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT library_id, presentation_id FROM scanner_renditions
		WHERE managed = ? GROUP BY library_id, presentation_id HAVING COUNT(*) > 1
		ORDER BY library_id, presentation_id`), true)
	if err != nil {
		return fmt.Errorf("list multi-rendition presentations: %w", err)
	}
	byLibrary := map[string][]string{}
	libraries := []string{}
	for rows.Next() {
		var libraryID, presentationID string
		if err := rows.Scan(&libraryID, &presentationID); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan multi-rendition presentation: %w", err)
		}
		if _, seen := byLibrary[libraryID]; !seen {
			libraries = append(libraries, libraryID)
		}
		byLibrary[libraryID] = append(byLibrary[libraryID], presentationID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate multi-rendition presentations: %w", err)
	}
	_ = rows.Close()
	for _, libraryID := range libraries {
		presentationIDs := byLibrary[libraryID]
		for start := 0; start < len(presentationIDs); start += 500 {
			batch := presentationIDs[start:min(len(presentationIDs), start+500)]
			arguments := make([]any, 0, len(batch))
			for _, id := range batch {
				arguments = append(arguments, id)
			}
			candidates, err := database.loadVRCandidatesTx(ctx, tx, libraryID,
				`sr.presentation_id IN (`+placeholderList(len(batch))+`)`, arguments...)
			if err != nil {
				return err
			}
			sceneIDs := []string{}
			for _, candidate := range candidates {
				sceneIDs = append(sceneIDs, candidate.sceneID)
			}
			slices.Sort(sceneIDs)
			tags, err := database.sceneVRTagsTx(ctx, tx, slices.Compact(sceneIDs))
			if err != nil {
				return err
			}
			for _, candidate := range candidates {
				if candidate.evidenceSource != "" || (candidate.origin == "" && candidate.review == "") {
					continue
				}
				if err := database.recordEvidenceSourceTx(ctx, tx, candidate.presentationID,
					vrCorrectionSource(candidate, tags[candidate.sceneID])); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type vrCandidateRendition struct {
	renditionID, blobID, label string
	inspection                 InspectionResult
	locations                  []vrCandidateLocation
}

type vrCandidateLocation struct {
	sourceID, path       string
	vrLibrary, available bool
}

// vrCandidateEvaluation is what the VR rules make of one candidate.
type vrCandidateEvaluation struct {
	inference   inferredPresentation
	evidence    vrEvidence
	location    vrCandidateLocation
	renditionID string
	blobID      string
	width       int64
	height      int64
	available   bool
}

// loadVRCandidatesTx reads the scanner-managed presentations of a library
// that filter (over scanner_renditions sr) selects, with their renditions'
// inspection and available locations, ordered by presentation id.
func (database *Database) loadVRCandidatesTx(ctx context.Context, tx *sql.Tx, libraryID, filter string,
	filterArguments ...any) ([]*vrCandidate, error) {
	arguments := append([]any{InspectionCompleted, libraryID, true}, filterArguments...)
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT sr.presentation_id, sr.scene_id, sr.rendition_id, sr.blob_id,
		p.kind, p.projection, p.stereo_layout, p.eye_order, p.flat_view_mode, COALESCE(p.lens_profile, ''),
		p.horizontal_fov, p.vertical_fov, COALESCE(e.origin, ''), COALESCE(e.review_status, ''),
		COALESCE(e.evidence_source, ''), r.width, r.height, COALESCE(r.duration_ms, 0), r.label, COALESCE(i.projection, ''), COALESCE(i.stereo_mode, '')
		FROM scanner_renditions sr
		JOIN presentations p ON p.id = sr.presentation_id
		JOIN renditions r ON r.id = sr.rendition_id
		LEFT JOIN projection_evidence e ON e.presentation_id = sr.presentation_id
		LEFT JOIN media_inspections i ON i.blob_id = sr.blob_id AND i.status = ?
		WHERE sr.library_id = ? AND sr.managed = ? AND `+filter+`
		ORDER BY sr.presentation_id, sr.rendition_id`), arguments...)
	if err != nil {
		return nil, fmt.Errorf("list vr reclassification candidates: %w", err)
	}
	candidates := []*vrCandidate{}
	byBlob := map[string][]*vrCandidateRendition{}
	for rows.Next() {
		var candidate vrCandidate
		rendition := &vrCandidateRendition{}
		if err := rows.Scan(&candidate.presentationID, &candidate.sceneID, &rendition.renditionID, &rendition.blobID,
			&candidate.kind, &candidate.projection, &candidate.stereo, &candidate.eyeOrder, &candidate.flatView,
			&candidate.lens, &candidate.horizontalFOV, &candidate.verticalFOV, &candidate.origin, &candidate.review,
			&candidate.evidenceSource, &rendition.inspection.Width, &rendition.inspection.Height, &rendition.inspection.DurationMS,
			&rendition.label, &rendition.inspection.Projection, &rendition.inspection.StereoMode); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan vr reclassification candidate: %w", err)
		}
		rendition.inspection.BlobID = rendition.blobID
		if last := len(candidates) - 1; last >= 0 && candidates[last].presentationID == candidate.presentationID {
			candidates[last].renditions = append(candidates[last].renditions, rendition)
		} else {
			candidate.renditions = []*vrCandidateRendition{rendition}
			candidates = append(candidates, &candidate)
		}
		byBlob[rendition.blobID] = append(byBlob[rendition.blobID], rendition)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate vr reclassification candidates: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close vr reclassification candidates: %w", err)
	}
	if len(byBlob) == 0 {
		return candidates, nil
	}
	blobIDs := make([]string, 0, len(byBlob))
	for blobID := range byBlob {
		blobIDs = append(blobIDs, blobID)
	}
	sort.Strings(blobIDs)
	locationArguments := []any{libraryID}
	for _, blobID := range blobIDs {
		locationArguments = append(locationArguments, blobID)
	}
	locations, err := tx.QueryContext(ctx, database.bind(`SELECT location.blob_id, location.source_id,
		location.relative_path, source.vr_library, location.available FROM file_locations location
		JOIN library_sources source ON source.id = location.source_id
		WHERE location.library_id = ? AND location.blob_id IN (`+placeholderList(len(blobIDs))+`)
		ORDER BY location.blob_id, location.source_id, location.relative_path`), locationArguments...)
	if err != nil {
		return nil, fmt.Errorf("list vr reclassification locations: %w", err)
	}
	defer locations.Close()
	for locations.Next() {
		var blobID string
		var location vrCandidateLocation
		if err := locations.Scan(&blobID, &location.sourceID, &location.path, &location.vrLibrary,
			&location.available); err != nil {
			return nil, fmt.Errorf("scan vr reclassification location: %w", err)
		}
		for _, rendition := range byBlob[blobID] {
			rendition.locations = append(rendition.locations, location)
		}
	}
	if err := locations.Err(); err != nil {
		return nil, fmt.Errorf("iterate vr reclassification locations: %w", err)
	}
	return candidates, nil
}

// evaluateVRCandidate infers a candidate's presentation from its strongest
// available rendition, as the scanner would with the same evidence.
func evaluateVRCandidate(candidate *vrCandidate, tag string) vrCandidateEvaluation {
	return strongestVRRendition(candidate, tag, true)
}

// strongestVRRendition picks the rendition the VR rules read: among a
// candidate's scanner-managed renditions, the one whose inference with the
// scene's VR tag and VR library evidence is strongest (the first, in
// rendition id order, on a tie), each read at its location whose own
// evidence is strongest. With onlyAvailable it considers available locations
// only, as a decision does; without it, every known location, as the
// identity of an administrator's correction does, so a file that is offline
// now is still the file the correction is for. available reports whether an
// available rendition was chosen.
func strongestVRRendition(candidate *vrCandidate, tag string, onlyAvailable bool) vrCandidateEvaluation {
	var best vrCandidateEvaluation
	found := false
	for _, rendition := range candidate.renditions {
		locations := make([]vrCandidateLocation, 0, len(rendition.locations))
		for _, location := range rendition.locations {
			if location.available || !onlyAvailable {
				locations = append(locations, location)
			}
		}
		if len(locations) == 0 {
			if onlyAvailable {
				continue
			}
			locations = []vrCandidateLocation{{}}
		}
		location := locations[0]
		strongest := inferPresentation(rendition.inspection, location.path).Confidence
		library := false
		for _, other := range locations {
			library = library || other.vrLibrary
			if confidence := inferPresentation(rendition.inspection, other.path).Confidence; confidence > strongest {
				location, strongest = other, confidence
			}
		}
		evidence := vrEvidence{Tag: tag, Library: library}
		inference := inferPresentationWithEvidence(rendition.inspection, location.path, evidence)
		if !found || inference.Confidence > best.inference.Confidence {
			found = true
			best = vrCandidateEvaluation{inference: inference, evidence: evidence, location: location,
				renditionID: rendition.renditionID, blobID: rendition.blobID, width: rendition.inspection.Width,
				height: rendition.inspection.Height, available: onlyAvailable}
		}
	}
	return best
}

// vrCorrectionSource is the decision source an administrator's correction
// is for: the rendition the rules read, chosen whether or not its file is
// available now.
func vrCorrectionSource(candidate *vrCandidate, tag string) string {
	chosen := strongestVRRendition(candidate, tag, false)
	return vrDecisionSource(chosen.renditionID, chosen.blobID)
}

// vrEvidenceSameBytes reports whether a candidate's evidence was decided for
// the bytes the presentation has now. An unknown source counts as the same
// bytes: the drain adopts the current source on that pass, and only a byte
// change after that is detected. A manual correction is bound to the
// rendition and blob it was made for: it holds while that rendition keeps
// that blob, whichever rendition is available or strongest now, and its
// bytes changed when the rendition has another blob or is gone. Other
// evidence follows the source the rules read now.
func vrEvidenceSameBytes(candidate *vrCandidate, evaluation vrCandidateEvaluation) bool {
	if candidate.evidenceSource == "" {
		return true
	}
	if candidate.origin != vrOriginManual {
		return candidate.evidenceSource == evaluation.source()
	}
	renditionID, blobID, _ := strings.Cut(candidate.evidenceSource, ":")
	for _, rendition := range candidate.renditions {
		if rendition.renditionID == renditionID {
			return rendition.blobID == blobID
		}
	}
	return false
}

// vrSourceToRecord is the decision source the drain records for a
// candidate it did not change, or "" to leave it: an unknown source is
// adopted (a correction's rendition, chosen whether or not it is available;
// the rendition the rules read otherwise), and evidence other than a
// correction follows the rendition the rules read, so an unchanged decision
// over new bytes binds to them.
func vrSourceToRecord(candidate *vrCandidate, evaluation vrCandidateEvaluation, tag string) string {
	if candidate.origin == "" && candidate.review == "" {
		return ""
	}
	var source string
	switch {
	case candidate.origin == vrOriginManual:
		if candidate.evidenceSource != "" {
			return ""
		}
		source = vrCorrectionSource(candidate, tag)
	default:
		source = evaluation.source()
	}
	if source == candidate.evidenceSource {
		return ""
	}
	return source
}

// source is the decision source of an available evaluation.
func (evaluation vrCandidateEvaluation) source() string {
	if !evaluation.available {
		return ""
	}
	return vrDecisionSource(evaluation.renditionID, evaluation.blobID)
}

func flatProjection(projection string) bool {
	switch strings.ToLower(strings.TrimSpace(projection)) {
	case "", "flat", "rectilinear", "2d":
		return true
	}
	return false
}

// vrReclassificationDecision says whether the VR rules change a candidate,
// or why they leave it. They change only unreviewed presentations whose
// evidence is the flat default or one of their own rules.
func vrReclassificationDecision(candidate *vrCandidate, evaluation vrCandidateEvaluation) (bool, string) {
	switch {
	case !evaluation.available:
		return false, "unavailable"
	case candidate.review == "accepted" || candidate.review == "rejected":
		return false, "reviewed"
	case strings.HasPrefix(candidate.origin, "ffprobe"):
		return false, "probed"
	case candidate.origin == "filename" || candidate.origin == "dimensions":
		return false, "explicit_evidence"
	}
	inference := evaluation.inference
	contextOrigin := isVRContextOrigin(candidate.origin)
	flat := flatProjection(candidate.projection)
	if !contextOrigin && !(flat && (candidate.origin == "" || candidate.origin == "technical_default")) {
		return false, "not_flat"
	}
	if inference.Kind != "vr" {
		if contextOrigin {
			return true, ""
		}
		if evaluation.evidence.Tag != "" || evaluation.evidence.Library {
			return false, "evidence_without_vr_frame"
		}
		return false, "no_vr_evidence"
	}
	if candidate.kind == inference.Kind && candidate.projection == inference.Projection &&
		candidate.stereo == inference.StereoLayout && strings.EqualFold(candidate.lens, inference.LensProfile) &&
		candidate.horizontalFOV == inference.HorizontalFOV && candidate.verticalFOV == inference.VerticalFOV &&
		candidate.eyeOrder == inference.EyeOrder {
		// The same layout on other evidence (a VR tag added in a VR
		// library) is still a change: the evidence record moves to it.
		if contextOrigin && candidate.origin != inference.EvidenceOrigin {
			return true, ""
		}
		return false, "unchanged"
	}
	return true, ""
}

// vrReclassificationRule names the rule behind a change.
func vrReclassificationRule(inference inferredPresentation) string {
	if inference.Kind != "vr" {
		return "revert_flat"
	}
	return inference.EvidenceOrigin
}

// VR layout writers. Only three paths change a presentation's VR
// layout or its projection evidence once the presentation exists: the
// re-evaluation drain (ReevaluateQueuedVRScenes), a reclassification apply
// (ApplyVRReclassificationBatch), and an administrator (review, set, or reset
// of one presentation). Each takes the one VR layout advisory lock first
// (lockVRLayoutTx per transaction; the drain for its whole pass,
// lockVRDrainPass), so they run one at a time, then locks presentations in
// ascending id order and each presentation's evidence after it, with FOR NO
// KEY UPDATE, which never blocks a row that only references a presentation
// (a playback session, a rendition). Every other path (tag edits, Auto Tag,
// merges, unmerges, repoints, scene combines, the scanner, inspection) only
// queues scenes (queueVRReevaluationTx), an insert that takes no lock anyone
// waits on. The scanner sets the first layout of a presentation it creates,
// which nothing else can hold yet. A writer relabels scanner renditions only
// when no scan holds them (SKIP LOCKED) and queues the scene otherwise, so a
// writer never waits on a scan; the drain relabels every scene it takes.

// vrLayoutLockKey is the advisory lock key of VR layout writers ("VRLA").
const vrLayoutLockKey = 0x56524c41

// lockVRLayoutTx takes the VR layout advisory lock until the transaction
// ends.
func (database *Database) lockVRLayoutTx(ctx context.Context, tx *sql.Tx) error {
	// The bound applies to this one wait; the lock wait in effect before it
	// is restored afterwards.
	var previous string
	if err := tx.QueryRowContext(ctx, `SELECT current_setting('lock_timeout')`).Scan(&previous); err != nil {
		return fmt.Errorf("read lock wait: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '`+vrWriterLockTimeout+`'`); err != nil {
		return fmt.Errorf("bound vr layout lock wait: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(`+strconv.Itoa(vrLayoutLockKey)+`)`); err != nil {
		if lockNotAvailable(err) {
			return ErrVRLayoutBusy
		}
		return fmt.Errorf("take vr layout lock: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('lock_timeout', $1, true)`, previous); err != nil {
		return fmt.Errorf("restore lock wait: %w", err)
	}
	return nil
}

// vrWriterLockTimeout bounds how long a writer waits for the VR layout lock,
// so a lock that is never released cannot block administrators and applies
// for ever.
var vrWriterLockTimeout = "10s"

// ErrVRLayoutBusy reports a VR layout writer that could not get the VR
// layout lock in time; the caller may retry.
var ErrVRLayoutBusy = errors.New("vr layout is busy")

// projectionWriteLock locks the rows a VR layout writer reads before it
// writes them: the presentation first, then its evidence.
func (database *Database) projectionWriteLock() string {
	return " FOR NO KEY UPDATE"
}

// lockedProjection is a presentation's layout and evidence, read under the
// writer locks.
type lockedProjection struct {
	found                          bool
	kind, projection, stereo, lens string
	eyeOrder, flatView             string
	horizontalFOV, verticalFOV     float64
	origin, value, review          string
	confidence                     float64
	evidence                       bool
}

// lockProjectionTx locks a presentation row and then its evidence row, in
// that order, and reads both.
func (database *Database) lockProjectionTx(ctx context.Context, tx *sql.Tx, presentationID string) (lockedProjection, error) {
	return database.readProjection(ctx, tx, presentationID, database.projectionWriteLock())
}

// readProjection reads a presentation's layout and evidence, with lock
// appended to both reads.
func (database *Database) readProjection(ctx context.Context, querier rowQuerier, presentationID,
	lock string) (lockedProjection, error) {
	var locked lockedProjection
	err := querier.QueryRowContext(ctx, database.bind(`SELECT kind, projection, stereo_layout, COALESCE(lens_profile, ''),
		eye_order, flat_view_mode, horizontal_fov, vertical_fov FROM presentations WHERE id = ?`+lock),
		presentationID).Scan(&locked.kind, &locked.projection, &locked.stereo,
		&locked.lens, &locked.eyeOrder, &locked.flatView, &locked.horizontalFOV, &locked.verticalFOV)
	if errors.Is(err, sql.ErrNoRows) {
		return locked, nil
	}
	if err != nil {
		return locked, fmt.Errorf("lock presentation: %w", err)
	}
	locked.found = true
	err = querier.QueryRowContext(ctx, database.bind(`SELECT origin, value, review_status, confidence FROM projection_evidence
		WHERE presentation_id = ?`+lock), presentationID).Scan(&locked.origin,
		&locked.value, &locked.review, &locked.confidence)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return locked, fmt.Errorf("lock projection evidence: %w", err)
	}
	locked.evidence = err == nil
	return locked, nil
}

func (locked lockedProjection) reviewed() bool {
	return locked.review == "accepted" || locked.review == "rejected"
}

// revision is a digest of everything a reviewer or administrator sees of a
// presentation's projection: the full layout and the evidence with its
// review. Any change to any of it changes the revision.
func (locked lockedProjection) revision() string {
	digest := sha256.Sum256([]byte(strings.Join([]string{locked.kind, locked.projection, locked.stereo,
		locked.eyeOrder, locked.flatView, locked.lens, strconv.FormatFloat(locked.horizontalFOV, 'g', -1, 64),
		strconv.FormatFloat(locked.verticalFOV, 'g', -1, 64), strconv.FormatBool(locked.evidence), locked.origin,
		locked.value, locked.review, strconv.FormatFloat(locked.confidence, 'g', -1, 64)}, "\x00")))
	return hex.EncodeToString(digest[:12])
}

// projectionEvidenceRank orders evidence origins by what they prove: an
// administrator's projection, probed metadata, an explicit filename, a VR tag
// in a VR library, one VR tag, VR library, or stereo-word canvas, and last
// the flat default or the retired dimensions rule.
func projectionEvidenceRank(origin string) int {
	switch {
	case origin == vrOriginManual:
		return 6
	case strings.HasPrefix(origin, "ffprobe"):
		return 5
	case origin == "filename":
		return 4
	case origin == vrOriginTagLibrary:
		return 3
	case isVRContextOrigin(origin):
		return 2
	case origin == "":
		return 0
	default:
		return 1
	}
}

// incomingProjectionWins decides whether evidence the rules infer now may
// replace the stored evidence. An administrator's manual projection holds
// for its bytes and is replaced when the bytes change; any other review
// always holds. For the same bytes, weaker evidence never replaces stronger
// (a plain-name replica never turns a filename-VR presentation flat, and a
// reprobe without spherical metadata never drops probed evidence), except
// that evidence the VR rules derived from the frame and the tag or VR library
// setting is always derived again; changed bytes replace whatever was
// inferred.
func incomingProjectionWins(stored lockedProjection, incomingOrigin string, sameBytes bool) bool {
	if stored.origin == vrOriginManual {
		return !sameBytes
	}
	if stored.reviewed() {
		return false
	}
	if !sameBytes || !stored.evidence || isVRContextOrigin(stored.origin) {
		return true
	}
	return projectionEvidenceRank(incomingOrigin) >= projectionEvidenceRank(stored.origin)
}

// lockPresentationsInOrderTx locks presentations in ascending id order.
func (database *Database) lockPresentationsInOrderTx(ctx context.Context, tx *sql.Tx, presentationIDs []string) error {
	if len(presentationIDs) == 0 {
		return nil
	}
	ids := slices.Clone(presentationIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for start := 0; start < len(ids); start += 500 {
		batch := ids[start:min(len(ids), start+500)]
		arguments := make([]any, 0, len(batch))
		for _, id := range batch {
			arguments = append(arguments, id)
		}
		rows, err := tx.QueryContext(ctx, database.bind(`SELECT id FROM presentations
			WHERE id IN (`+placeholderList(len(batch))+`) ORDER BY id FOR NO KEY UPDATE`), arguments...)
		if err != nil {
			return fmt.Errorf("lock presentations in order: %w", err)
		}
		for rows.Next() {
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return fmt.Errorf("lock presentations in order: %w", err)
		}
	}
	return nil
}

// ErrProjectionEvidenceChanged reports a review, correction, or reset of a
// projection that changed after the administrator read it.
var ErrProjectionEvidenceChanged = errors.New("projection evidence changed")

// ProjectionEvidenceExpectation is what an administrator saw: the revision
// of the presentation's projection (PresentationProjectionState.Revision).
type ProjectionEvidenceExpectation struct {
	Revision string
}

// vrChange is one presentation change the VR rules decided: the state it was
// decided from and the presentation it stores.
type vrChange struct {
	presentationID                                             string
	fromKind, fromProjection, fromStereo, fromLens, fromOrigin string
	to                                                         inferredPresentation
	// replaceReview lets the change replace a manual projection whose
	// bytes changed.
	replaceReview bool
	// source is the decision source the change was decided from.
	source string
	// verify, when set, runs under the writer locks after the state checks
	// and returns a reason to skip the change, or "" and the decision source
	// it verified, which the change records.
	verify func() (string, string, error)
}

func vrChangeFromCandidate(candidate *vrCandidate, inference inferredPresentation) vrChange {
	return vrChange{presentationID: candidate.presentationID, fromKind: candidate.kind,
		fromProjection: candidate.projection, fromStereo: candidate.stereo, fromLens: candidate.lens,
		fromOrigin: candidate.origin, to: inference}
}

// vrChangeBeforeLock and vrChangeAfterPresentationLock, when set by a test,
// run after a change was decided and before its rows are locked, and between
// the presentation lock and the evidence lock.
var (
	vrChangeBeforeLock            func(presentationID string)
	vrChangeAfterPresentationLock func(presentationID string)
)

// applyVRChangeTx stores one VR change: the presentation layout and its
// default rendering, the scanner renditions' labels, and the projection
// evidence. No rendition bytes, fingerprints, generated assets, or playback
// sessions change. The caller holds the VR layout lock. It locks the
// presentation and then the evidence row and checks, under the locks, that
// the presentation still has the layout and evidence origin the change was
// decided from and that no review exists (unless the change may replace it);
// otherwise it changes nothing and returns the reason. A presentation already
// at the change's result returns "already_applied".
func (database *Database) applyVRChangeTx(ctx context.Context, tx *sql.Tx, change vrChange,
	now time.Time) (string, error) {
	if vrChangeBeforeLock != nil {
		vrChangeBeforeLock(change.presentationID)
	}
	var locked lockedProjection
	err := tx.QueryRowContext(ctx, database.bind(`SELECT kind, projection, stereo_layout, COALESCE(lens_profile, '')
		FROM presentations WHERE id = ?`+database.projectionWriteLock()), change.presentationID).Scan(&locked.kind,
		&locked.projection, &locked.stereo, &locked.lens)
	if errors.Is(err, sql.ErrNoRows) {
		return "missing", nil
	}
	if err != nil {
		return "", fmt.Errorf("lock vr presentation: %w", err)
	}
	if vrChangeAfterPresentationLock != nil {
		vrChangeAfterPresentationLock(change.presentationID)
	}
	err = tx.QueryRowContext(ctx, database.bind(`SELECT origin, review_status FROM projection_evidence
		WHERE presentation_id = ?`+database.projectionWriteLock()), change.presentationID).Scan(&locked.origin,
		&locked.review)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("lock vr projection evidence: %w", err)
	}
	switch {
	case locked.reviewed() && !change.replaceReview:
		return "reviewed", nil
	case locked.kind == change.to.Kind && locked.projection == change.to.Projection &&
		locked.stereo == change.to.StereoLayout && strings.EqualFold(locked.lens, change.to.LensProfile) &&
		locked.origin == change.to.EvidenceOrigin:
		return "already_applied", nil
	case locked.kind != change.fromKind || locked.projection != change.fromProjection ||
		locked.stereo != change.fromStereo || !strings.EqualFold(locked.lens, change.fromLens):
		return "layout_changed", nil
	case locked.origin != change.fromOrigin:
		return "evidence_changed", nil
	}
	source := change.source
	if change.verify != nil {
		reason, verified, err := change.verify()
		if err != nil || reason != "" {
			return reason, err
		}
		source = verified
	}
	to := change.to
	if err := database.storeVRLayoutTx(ctx, tx, change.presentationID, to); err != nil {
		return "", err
	}
	if err := database.upsertProjectionEvidence(ctx, tx, change.presentationID, to, now); err != nil {
		return "", err
	}
	if err := database.recordEvidenceSourceTx(ctx, tx, change.presentationID, source); err != nil {
		return "", err
	}
	return "", nil
}

// storeVRLayoutTx writes a presentation layout, resets its rendering metadata
// to the defaults of that layout (eye regions, lens calibration), as the
// scanner does for a presentation it creates, and relabels its
// scanner-managed renditions. The caller holds the writer locks.
func (database *Database) storeVRLayoutTx(ctx context.Context, tx *sql.Tx, presentationID string,
	to inferredPresentation) error {
	if _, err := tx.ExecContext(ctx, database.bind(`UPDATE presentations SET kind = ?, projection = ?,
		horizontal_fov = ?, vertical_fov = ?, stereo_layout = ?, eye_order = ?, flat_view_mode = ?, lens_profile = ?,
		rendering_metadata_json = '{}' WHERE id = ?`), to.Kind, to.Projection, to.HorizontalFOV, to.VerticalFOV,
		to.StereoLayout, to.EyeOrder, to.FlatViewMode, to.LensProfile, presentationID); err != nil {
		return fmt.Errorf("store vr presentation layout: %w", err)
	}
	return database.relabelManagedRenditionsTx(ctx, tx, presentationID, to)
}

// relabelManagedRenditionsTx sets the labels of a presentation's
// scanner-managed renditions from its layout. A rendition a scan or
// inspection holds is skipped rather than waited on, and the scene is queued,
// so the drain relabels it after that scan commits.
func (database *Database) relabelManagedRenditionsTx(ctx context.Context, tx *sql.Tx, presentationID string,
	layout inferredPresentation) error {
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT rendition.id, rendition.width, rendition.height,
		rendition.label FROM renditions rendition
		JOIN scanner_renditions mapping ON mapping.rendition_id = rendition.id AND mapping.managed = ?
		WHERE rendition.presentation_id = ? FOR NO KEY UPDATE OF rendition SKIP LOCKED`), true, presentationID)
	if err != nil {
		return fmt.Errorf("list relabelled vr renditions: %w", err)
	}
	type relabel struct{ id, label string }
	relabels := []relabel{}
	held := 0
	for rows.Next() {
		var id, label string
		var inspection InspectionResult
		if err := rows.Scan(&id, &inspection.Width, &inspection.Height, &label); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan relabelled vr rendition: %w", err)
		}
		held++
		if next := renditionLabel(inspection, layout); next != label {
			relabels = append(relabels, relabel{id: id, label: next})
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate relabelled vr renditions: %w", err)
	}
	_ = rows.Close()
	for _, item := range relabels {
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE renditions SET label = ? WHERE id = ?`), item.label,
			item.id); err != nil {
			return fmt.Errorf("relabel vr rendition: %w", err)
		}
	}
	var total int
	var sceneID string
	if err := tx.QueryRowContext(ctx, database.bind(`SELECT COUNT(*), COALESCE(MIN(mapping.scene_id), '')
		FROM renditions rendition
		JOIN scanner_renditions mapping ON mapping.rendition_id = rendition.id AND mapping.managed = ?
		WHERE rendition.presentation_id = ?`), true, presentationID).Scan(&total, &sceneID); err != nil {
		return fmt.Errorf("count relabelled vr renditions: %w", err)
	}
	if total > held && sceneID != "" {
		return database.queueVRReevaluationTx(ctx, tx, []string{sceneID})
	}
	return nil
}

// enqueueVRCatalogChangeTx announces changed presentations, so derived VR
// data (VR filters, the entity directory's VR filter, featured categories)
// is read again. It is called once per transaction that changed any.
func (database *Database) enqueueVRCatalogChangeTx(ctx context.Context, tx *sql.Tx) error {
	return database.enqueueCatalogChangedTx(ctx, tx, "catalog.scenes",
		json.RawMessage(`{"operation":"update","reason":"vr_reclassification"}`))
}

// sceneTagsChangedTx is the tag rule's hook: metadata identify,
// Auto Tag, and an operator's tag edit call it, in their own transaction,
// with the entities they linked or unlinked. When one of them is a VR tag it
// queues the scene; the drain re-evaluates it after the change commits, on
// its next pass (about every five seconds). Tag renames, alias edits, and a
// changed VELVET_VR_TAG_NAMES wait for a reclassification run.
func (database *Database) sceneTagsChangedTx(ctx context.Context, tx *sql.Tx, sceneID string, entityIDs ...string) error {
	changed, err := database.vrTagNamesTx(ctx, tx, entityIDs)
	if err != nil || len(changed) == 0 {
		return err
	}
	return database.queueVRReevaluationTx(ctx, tx, []string{sceneID})
}

// vrReevaluationAfterLock, when set by a test, runs after a re-evaluation
// locked its presentations and before it reads their media and tags.
var vrReevaluationAfterLock func()

// lockScenePresentationsTx locks, in id order, the scanner-managed
// presentations of scenes.
func (database *Database) lockScenePresentationsTx(ctx context.Context, tx *sql.Tx, sceneIDs []string) error {
	if len(sceneIDs) == 0 {
		return nil
	}
	arguments := make([]any, 0, len(sceneIDs)+1)
	arguments = append(arguments, true)
	for _, id := range sceneIDs {
		arguments = append(arguments, id)
	}
	rows, err := tx.QueryContext(ctx, database.bind(`SELECT DISTINCT presentation_id FROM scanner_renditions
		WHERE managed = ? AND scene_id IN (`+placeholderList(len(sceneIDs))+`)`), arguments...)
	if err != nil {
		return fmt.Errorf("list scene presentations to lock: %w", err)
	}
	presentationIDs := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan scene presentation to lock: %w", err)
		}
		presentationIDs = append(presentationIDs, id)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return fmt.Errorf("iterate scene presentations to lock: %w", err)
	}
	return database.lockPresentationsInOrderTx(ctx, tx, presentationIDs)
}

// vrDrainDecision decides what the drain does with one presentation: the
// rules as a scan would apply them (incomingProjectionWins), over the
// current files, frame, tags, and VR library setting. The bytes are the same
// when the evidence was decided from the source the rules read now (or from
// an unknown one), so an administrator's projection is replaced only for
// that presentation, and only when its own decision source changed after it
// was made, however late the drain runs; a presentation with no available
// file is left as it is, and the stale correction is still found on the next
// decision after its file is back.
func vrDrainDecision(candidate *vrCandidate, evaluation vrCandidateEvaluation) (vrChange, bool) {
	if !evaluation.available {
		return vrChange{}, false
	}
	stored := lockedProjection{found: true, evidence: candidate.origin != "" || candidate.review != "",
		origin: candidate.origin, review: candidate.review}
	inference := evaluation.inference
	sameBytes := vrEvidenceSameBytes(candidate, evaluation)
	if !incomingProjectionWins(stored, inference.EvidenceOrigin, sameBytes) {
		return vrChange{}, false
	}
	if candidate.kind == inference.Kind && candidate.projection == inference.Projection &&
		candidate.stereo == inference.StereoLayout && strings.EqualFold(candidate.lens, inference.LensProfile) &&
		candidate.horizontalFOV == inference.HorizontalFOV && candidate.verticalFOV == inference.VerticalFOV &&
		candidate.eyeOrder == inference.EyeOrder && candidate.origin == inference.EvidenceOrigin {
		return vrChange{}, false
	}
	change := vrChangeFromCandidate(candidate, inference)
	change.replaceReview = candidate.origin == vrOriginManual && !sameBytes
	change.source = evaluation.source()
	return change, true
}

// reevaluateVRScenesTx runs the VR rules over the scanner-managed
// presentations of scenes in one library and stores each change, and returns
// how many it stored. The caller holds the VR layout lock and has locked the
// scenes' presentations (lockScenePresentationsTx), so no other writer
// changes them; a tag edit or scan that commits meanwhile queued the scene
// again and is decided on the next pass.
func (database *Database) reevaluateVRScenesTx(ctx context.Context, tx *sql.Tx, libraryID string,
	sceneIDs []string) (int, error) {
	if len(sceneIDs) == 0 {
		return 0, nil
	}
	if vrReevaluationAfterLock != nil {
		vrReevaluationAfterLock()
	}
	arguments := make([]any, 0, len(sceneIDs))
	for _, id := range sceneIDs {
		arguments = append(arguments, id)
	}
	candidates, err := database.loadVRCandidatesTx(ctx, tx, libraryID,
		`sr.scene_id IN (`+placeholderList(len(sceneIDs))+`)`, arguments...)
	if err != nil || len(candidates) == 0 {
		return 0, err
	}
	tags, err := database.sceneVRTagsTx(ctx, tx, sceneIDs)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	applied := 0
	for _, candidate := range candidates {
		evaluation := evaluateVRCandidate(candidate, tags[candidate.sceneID])
		if change, ok := vrDrainDecision(candidate, evaluation); ok {
			reason, err := database.applyVRChangeTx(ctx, tx, change, now)
			if err != nil {
				return applied, err
			}
			if reason == "" {
				applied++
				continue
			}
		}
		// An unchanged or skipped decision still records the source it was
		// decided from, without changing the layout.
		if source := vrSourceToRecord(candidate, evaluation, tags[candidate.sceneID]); source != "" &&
			(evaluation.available || candidate.origin == vrOriginManual) {
			if err := database.recordEvidenceSourceTx(ctx, tx, candidate.presentationID, source); err != nil {
				return applied, err
			}
		}
		// A scan that refreshed a rendition labelled it from the layout it
		// read; the layout may have changed since, so the drain relabels.
		if err := database.relabelManagedRenditionsTx(ctx, tx, candidate.presentationID,
			inferredPresentation{Kind: candidate.kind, Projection: candidate.projection}); err != nil {
			return applied, err
		}
	}
	return applied, nil
}
