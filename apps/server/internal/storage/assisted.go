package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

var (
	ErrAssistedPreviewInvalid  = errors.New("invalid assisted preview")
	ErrAssistedPreviewNotFound = errors.New("assisted preview not found")
)

const (
	maximumAssistedProposals = 5000
	maximumAssistedTargets   = 10000
)

type AssistedLocationInput struct {
	SourceID     string
	RelativePath string
}

type AssistedSceneInput struct {
	SceneID         string
	Title           string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Managed         bool
	Locations       []AssistedLocationInput
	RelationshipIDs []string
	ExistingClaims  []AssistedExistingClaim
}

type AssistedExistingClaim struct {
	Kind, Field, TargetEntityID, Provider, ProviderVersion, EvidenceDigest string
}

type AssistedTarget struct {
	ID       string
	Kind     CatalogEntityKind
	Name     string
	ParentID string
}

type AssistedPreviewCounts struct {
	Scenes, Proposals, Conflicts, Fields, Relations int64
}

type AssistedProposalEvidence struct {
	Origin, Version, InputDigest, Filename, MatchedValue string
}

type AssistedProposal struct {
	ID, SceneID, Kind, Field, TargetEntityID, TargetKind, TargetName string
	ValueJSON                                                        json.RawMessage
	Confidence                                                       float64
	Conflict                                                         bool
	ConflictReason                                                   string
	RelationshipPresent                                              bool
	Evidence                                                         AssistedProposalEvidence
}

type AssistedPreview struct {
	ID, LibraryID, Type, Parser, ParserVersion, EvidenceDigest string
	ScopeJSON                                                  json.RawMessage
	Counts                                                     AssistedPreviewCounts
	Proposals                                                  []AssistedProposal
	CreatedAt                                                  time.Time
}

type CreateAssistedPreviewParams struct {
	LibraryID, Type, Parser, ParserVersion, EvidenceDigest string
	ScopeJSON                                              json.RawMessage
	Counts                                                 AssistedPreviewCounts
	Proposals                                              []AssistedProposal
}

type AssistedApplyResult struct {
	PreviewID, EvidenceDigest                          string
	AppliedClaims, AppliedRelationships, UpdatedTitles int64
	SkippedConflicts                                   int64
	PhysicalChanges, OutboundSubmissions               int64
}

func (database *Database) ListAssistedSceneInputs(ctx context.Context, libraryID string, sceneIDs,
	sourceIDs []string, provider, providerVersion string, limit int) ([]AssistedSceneInput, error) {
	libraryID = strings.TrimSpace(libraryID)
	if libraryID == "" || limit < 1 || limit > 500 || invalidAssistedIDs(sceneIDs, 500) ||
		invalidAssistedIDs(sourceIDs, 100) || strings.TrimSpace(provider) == "" ||
		strings.TrimSpace(providerVersion) == "" {
		return nil, ErrAssistedPreviewInvalid
	}
	query := `SELECT s.id, s.title, s.created_at, s.updated_at,
		CASE WHEN sr.managed IS NULL THEN FALSE ELSE sr.managed END,
		fl.source_id, fl.relative_path
		FROM scenes s
		JOIN editions e ON e.scene_id = s.id
		JOIN presentations p ON p.edition_id = e.id
		JOIN renditions r ON r.presentation_id = p.id
		JOIN file_locations fl ON fl.library_id = s.library_id AND fl.blob_id = r.blob_id AND fl.available = TRUE
		LEFT JOIN scanner_renditions sr ON sr.library_id = s.library_id AND sr.scene_id = s.id
			AND sr.rendition_id = r.id AND sr.managed = TRUE
		WHERE s.library_id = ?`
	args := []any{libraryID}
	if len(sceneIDs) > 0 {
		query += " AND s.id IN (" + assistedPlaceholders(len(sceneIDs)) + ")"
		for _, id := range sceneIDs {
			args = append(args, strings.TrimSpace(id))
		}
	}
	if len(sourceIDs) > 0 {
		query += " AND fl.source_id IN (" + assistedPlaceholders(len(sourceIDs)) + ")"
		for _, id := range sourceIDs {
			args = append(args, strings.TrimSpace(id))
		}
	}
	query += " ORDER BY s.id, fl.relative_path, fl.source_id"
	rows, err := database.sql.QueryContext(ctx, database.bind(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list assisted scene inputs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	result := []AssistedSceneInput{}
	byID := map[string]int{}
	for rows.Next() {
		var sceneID, title, createdAt, updatedAt, sourceID, relativePath string
		var managed bool
		if err := rows.Scan(&sceneID, &title, &createdAt, &updatedAt, &managed, &sourceID, &relativePath); err != nil {
			return nil, fmt.Errorf("scan assisted scene input: %w", err)
		}
		index, exists := byID[sceneID]
		if !exists {
			if len(result) >= limit {
				return nil, ErrAssistedPreviewInvalid
			}
			created, err := parseTime(createdAt)
			if err != nil {
				return nil, fmt.Errorf("parse assisted scene created time: %w", err)
			}
			updated, err := parseTime(updatedAt)
			if err != nil {
				return nil, fmt.Errorf("parse assisted scene updated time: %w", err)
			}
			index = len(result)
			byID[sceneID] = index
			result = append(result, AssistedSceneInput{SceneID: sceneID, Title: title,
				CreatedAt: created, UpdatedAt: updated})
		}
		result[index].Managed = result[index].Managed || managed
		location := AssistedLocationInput{SourceID: sourceID, RelativePath: relativePath}
		if len(result[index].Locations) == 0 || result[index].Locations[len(result[index].Locations)-1] != location {
			result[index].Locations = append(result[index].Locations, location)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate assisted scene inputs: %w", err)
	}
	if err := database.loadAssistedExistingState(ctx, libraryID, provider, providerVersion, result, byID); err != nil {
		return nil, err
	}
	return result, nil
}

func (database *Database) loadAssistedExistingState(ctx context.Context, libraryID, provider,
	providerVersion string, scenes []AssistedSceneInput, byID map[string]int) error {
	if len(scenes) == 0 {
		return nil
	}
	ids := make([]string, len(scenes))
	for index := range scenes {
		ids[index] = scenes[index].SceneID
	}
	args := []any{libraryID}
	for _, id := range ids {
		args = append(args, id)
	}
	relationshipRows, err := database.sql.QueryContext(ctx, database.bind(`SELECT relationship.scene_id,
		relationship.entity_id FROM scene_entity_relationships relationship JOIN scenes scene
		ON scene.id = relationship.scene_id WHERE scene.library_id = ? AND relationship.scene_id IN (`+
		assistedPlaceholders(len(ids))+`) ORDER BY relationship.scene_id, relationship.entity_id`), args...)
	if err != nil {
		return fmt.Errorf("list assisted existing relationships: %w", err)
	}
	count := 0
	for relationshipRows.Next() {
		var sceneID, entityID string
		if err := relationshipRows.Scan(&sceneID, &entityID); err != nil {
			_ = relationshipRows.Close()
			return fmt.Errorf("scan assisted existing relationship: %w", err)
		}
		count++
		if count > maximumAssistedTargets {
			_ = relationshipRows.Close()
			return ErrAssistedPreviewInvalid
		}
		scenes[byID[sceneID]].RelationshipIDs = append(scenes[byID[sceneID]].RelationshipIDs, entityID)
	}
	if err := relationshipRows.Err(); err != nil {
		_ = relationshipRows.Close()
		return fmt.Errorf("iterate assisted existing relationships: %w", err)
	}
	if err := relationshipRows.Close(); err != nil {
		return fmt.Errorf("close assisted existing relationships: %w", err)
	}

	claimArgs := []any{provider, providerVersion}
	for _, id := range ids {
		claimArgs = append(claimArgs, id)
	}
	claimArgs = append(claimArgs, provider, providerVersion)
	for _, id := range ids {
		claimArgs = append(claimArgs, id)
	}
	claimRows, err := database.sql.QueryContext(ctx, database.bind(`SELECT 'field', scene_id,
		field_name, '', evidence_digest FROM scene_metadata_claims WHERE provider = ? AND provider_version = ?
		AND scene_id IN (`+assistedPlaceholders(len(ids))+`) UNION ALL SELECT 'relationship', scene_id,
		'', entity_id, evidence_digest FROM scene_catalog_entity_claims WHERE provider = ? AND provider_version = ?
		AND scene_id IN (`+assistedPlaceholders(len(ids))+`) ORDER BY 2, 1, 3, 4, 5`), claimArgs...)
	if err != nil {
		return fmt.Errorf("list assisted existing claims: %w", err)
	}
	count = 0
	for claimRows.Next() {
		var claim AssistedExistingClaim
		var sceneID string
		if err := claimRows.Scan(&claim.Kind, &sceneID, &claim.Field, &claim.TargetEntityID,
			&claim.EvidenceDigest); err != nil {
			_ = claimRows.Close()
			return fmt.Errorf("scan assisted existing claim: %w", err)
		}
		count++
		if count > maximumAssistedProposals {
			_ = claimRows.Close()
			return ErrAssistedPreviewInvalid
		}
		claim.Provider, claim.ProviderVersion = provider, providerVersion
		scenes[byID[sceneID]].ExistingClaims = append(scenes[byID[sceneID]].ExistingClaims, claim)
	}
	if err := claimRows.Err(); err != nil {
		_ = claimRows.Close()
		return fmt.Errorf("iterate assisted existing claims: %w", err)
	}
	if err := claimRows.Close(); err != nil {
		return fmt.Errorf("close assisted existing claims: %w", err)
	}
	return nil
}

func (database *Database) ListAssistedTargets(ctx context.Context, libraryID string,
	kinds []CatalogEntityKind) ([]AssistedTarget, error) {
	if strings.TrimSpace(libraryID) == "" || len(kinds) < 1 || len(kinds) > 3 {
		return nil, ErrAssistedPreviewInvalid
	}
	args := []any{strings.TrimSpace(libraryID)}
	query := `SELECT id, kind, name, COALESCE(parent_id, '') FROM catalog_entities
		WHERE library_id = ? AND kind IN (` + assistedPlaceholders(len(kinds)) + `)
		ORDER BY kind, name_key, id LIMIT ?`
	for _, kind := range kinds {
		if !validCatalogEntityKind(kind) || kind == CatalogEntityGroup {
			return nil, ErrAssistedPreviewInvalid
		}
		args = append(args, kind)
	}
	args = append(args, maximumAssistedTargets+1)
	rows, err := database.sql.QueryContext(ctx, database.bind(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list assisted targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	result := []AssistedTarget{}
	for rows.Next() {
		var target AssistedTarget
		if err := rows.Scan(&target.ID, &target.Kind, &target.Name, &target.ParentID); err != nil {
			return nil, fmt.Errorf("scan assisted target: %w", err)
		}
		result = append(result, target)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate assisted targets: %w", err)
	}
	if len(result) > maximumAssistedTargets {
		return nil, ErrAssistedPreviewInvalid
	}
	return result, nil
}

func (database *Database) CreateAssistedPreview(ctx context.Context,
	params CreateAssistedPreviewParams) (AssistedPreview, error) {
	if err := validateAssistedPreview(params); err != nil {
		return AssistedPreview{}, err
	}
	transaction, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return AssistedPreview{}, fmt.Errorf("begin assisted preview: %w", err)
	}
	defer func() { _ = transaction.Rollback() }()
	if err := database.requireAssistedLibrary(ctx, transaction, params.LibraryID); err != nil {
		return AssistedPreview{}, err
	}
	previewID, err := newUUIDv7()
	if err != nil {
		return AssistedPreview{}, fmt.Errorf("create assisted preview identifier: %w", err)
	}
	now := time.Now().UTC()
	_, err = transaction.ExecContext(ctx, database.bind(`INSERT INTO assisted_curation_previews
		(id, library_id, preview_type, parser_name, parser_version, scope_json, evidence_digest,
		scene_count, proposal_count, conflict_count, field_count, relation_count, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`), previewID, params.LibraryID, params.Type,
		params.Parser, params.ParserVersion, string(params.ScopeJSON), params.EvidenceDigest,
		params.Counts.Scenes, params.Counts.Proposals, params.Counts.Conflicts, params.Counts.Fields,
		params.Counts.Relations, formatTime(now))
	if err != nil {
		return AssistedPreview{}, fmt.Errorf("create assisted preview: %w", err)
	}
	proposals := make([]AssistedProposal, len(params.Proposals))
	for index, proposal := range params.Proposals {
		if err := database.requireAssistedScene(ctx, transaction, params.LibraryID, proposal.SceneID); err != nil {
			return AssistedPreview{}, err
		}
		if proposal.TargetEntityID != "" {
			if err := database.requireAssistedTarget(ctx, transaction, params.LibraryID, proposal.TargetEntityID); err != nil {
				return AssistedPreview{}, err
			}
		}
		proposalID, err := newUUID()
		if err != nil {
			return AssistedPreview{}, fmt.Errorf("create assisted proposal identifier: %w", err)
		}
		_, err = transaction.ExecContext(ctx, database.bind(`INSERT INTO assisted_curation_proposals
			(id, preview_id, scene_id, position, proposal_kind, field_name, target_entity_id,
			target_kind, target_name, relationship_present, value_json, confidence, conflict, conflict_reason,
			evidence_origin, evidence_version, evidence_input_digest, evidence_filename,
			evidence_matched_value, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			proposalID, previewID, proposal.SceneID, index, proposal.Kind, proposal.Field,
			assistedNullableString(proposal.TargetEntityID), proposal.TargetKind, proposal.TargetName,
			proposal.RelationshipPresent, string(proposal.ValueJSON), proposal.Confidence, proposal.Conflict,
			proposal.ConflictReason,
			proposal.Evidence.Origin, proposal.Evidence.Version, proposal.Evidence.InputDigest,
			proposal.Evidence.Filename, proposal.Evidence.MatchedValue, formatTime(now))
		if err != nil {
			return AssistedPreview{}, fmt.Errorf("create assisted proposal: %w", err)
		}
		proposal.ID = proposalID
		proposals[index] = proposal
	}
	if err := transaction.Commit(); err != nil {
		return AssistedPreview{}, fmt.Errorf("commit assisted preview: %w", err)
	}
	return AssistedPreview{ID: previewID, LibraryID: params.LibraryID, Type: params.Type,
		Parser: params.Parser, ParserVersion: params.ParserVersion, ScopeJSON: params.ScopeJSON,
		EvidenceDigest: params.EvidenceDigest, Counts: params.Counts, Proposals: proposals,
		CreatedAt: now}, nil
}

func (database *Database) GetAssistedPreview(ctx context.Context, libraryID, previewID string) (AssistedPreview, error) {
	var preview AssistedPreview
	var scopeJSON, createdAt string
	err := database.sql.QueryRowContext(ctx, database.bind(`SELECT id, library_id, preview_type,
		parser_name, parser_version, scope_json, evidence_digest, scene_count, proposal_count,
		conflict_count, field_count, relation_count, created_at FROM assisted_curation_previews
		WHERE library_id = ? AND id = ?`), strings.TrimSpace(libraryID), strings.TrimSpace(previewID)).
		Scan(&preview.ID, &preview.LibraryID, &preview.Type, &preview.Parser, &preview.ParserVersion,
			&scopeJSON, &preview.EvidenceDigest, &preview.Counts.Scenes, &preview.Counts.Proposals,
			&preview.Counts.Conflicts, &preview.Counts.Fields, &preview.Counts.Relations, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AssistedPreview{}, ErrAssistedPreviewNotFound
	}
	if err != nil {
		return AssistedPreview{}, fmt.Errorf("get assisted preview: %w", err)
	}
	preview.ScopeJSON = json.RawMessage(scopeJSON)
	preview.CreatedAt, err = parseTime(createdAt)
	if err != nil {
		return AssistedPreview{}, fmt.Errorf("parse assisted preview created time: %w", err)
	}
	rows, err := database.sql.QueryContext(ctx, database.bind(`SELECT id, scene_id, proposal_kind,
		field_name, COALESCE(target_entity_id, ''), target_kind, target_name, relationship_present, value_json,
		confidence, conflict, conflict_reason, evidence_origin, evidence_version,
		evidence_input_digest, evidence_filename, evidence_matched_value
		FROM assisted_curation_proposals WHERE preview_id = ? ORDER BY position, id`), preview.ID)
	if err != nil {
		return AssistedPreview{}, fmt.Errorf("list assisted proposals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	preview.Proposals = []AssistedProposal{}
	for rows.Next() {
		var proposal AssistedProposal
		var valueJSON string
		err := rows.Scan(&proposal.ID, &proposal.SceneID, &proposal.Kind, &proposal.Field,
			&proposal.TargetEntityID, &proposal.TargetKind, &proposal.TargetName,
			&proposal.RelationshipPresent, &valueJSON,
			&proposal.Confidence, &proposal.Conflict, &proposal.ConflictReason,
			&proposal.Evidence.Origin, &proposal.Evidence.Version, &proposal.Evidence.InputDigest,
			&proposal.Evidence.Filename, &proposal.Evidence.MatchedValue)
		if err != nil {
			return AssistedPreview{}, fmt.Errorf("scan assisted proposal: %w", err)
		}
		proposal.ValueJSON = json.RawMessage(valueJSON)
		preview.Proposals = append(preview.Proposals, proposal)
	}
	if err := rows.Err(); err != nil {
		return AssistedPreview{}, fmt.Errorf("iterate assisted proposals: %w", err)
	}
	return preview, nil
}

func (database *Database) ApplyAssistedPreview(
	ctx context.Context,
	jobID string,
	previewID string,
	actor string,
) (AssistedApplyResult, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" || len(actor) > 191 {
		return AssistedApplyResult{}, ErrAssistedPreviewInvalid
	}
	transaction, err := database.sql.BeginTx(ctx, nil)
	if err != nil {
		return AssistedApplyResult{}, fmt.Errorf("begin assisted preview apply: %w", err)
	}
	defer func() { _ = transaction.Rollback() }()
	var libraryID, jobType, jobStatus string
	if err := transaction.QueryRowContext(ctx, database.bind(
		`SELECT library_id, job_type, status FROM operational_jobs WHERE id = ?`), strings.TrimSpace(jobID)).
		Scan(&libraryID, &jobType, &jobStatus); errors.Is(err, sql.ErrNoRows) {
		return AssistedApplyResult{}, ErrJobNotFound
	} else if err != nil {
		return AssistedApplyResult{}, fmt.Errorf("get assisted apply job: %w", err)
	}
	if JobType(jobType) != JobTypeAssistedApply || JobStatus(jobStatus) != JobRunning {
		return AssistedApplyResult{}, ErrJobConflict
	}
	var parser, parserVersion, evidenceDigest string
	if err := transaction.QueryRowContext(ctx, database.bind(`SELECT parser_name, parser_version,
		evidence_digest FROM assisted_curation_previews WHERE library_id = ? AND id = ?`),
		libraryID, strings.TrimSpace(previewID)).Scan(&parser, &parserVersion, &evidenceDigest); errors.Is(err, sql.ErrNoRows) {
		return AssistedApplyResult{}, ErrAssistedPreviewNotFound
	} else if err != nil {
		return AssistedApplyResult{}, fmt.Errorf("get assisted apply preview: %w", err)
	}
	rows, err := transaction.QueryContext(ctx, database.bind(`SELECT id, scene_id, proposal_kind,
		field_name, COALESCE(target_entity_id, ''), relationship_present, value_json, confidence, conflict,
		evidence_origin, evidence_version, evidence_input_digest, evidence_filename,
		evidence_matched_value FROM assisted_curation_proposals
		WHERE preview_id = ? ORDER BY position, id`), previewID)
	if err != nil {
		return AssistedApplyResult{}, fmt.Errorf("list assisted apply proposals: %w", err)
	}
	proposals := []assistedApplyProposal{}
	for rows.Next() {
		var proposal assistedApplyProposal
		if err := rows.Scan(&proposal.id, &proposal.sceneID, &proposal.kind, &proposal.field,
			&proposal.targetID, &proposal.relationshipPresent, &proposal.valueJSON,
			&proposal.confidence, &proposal.conflict,
			&proposal.evidence.Origin, &proposal.evidence.Version, &proposal.evidence.InputDigest,
			&proposal.evidence.Filename, &proposal.evidence.MatchedValue); err != nil {
			_ = rows.Close()
			return AssistedApplyResult{}, fmt.Errorf("scan assisted apply proposal: %w", err)
		}
		proposals = append(proposals, proposal)
	}
	if err := rows.Close(); err != nil {
		return AssistedApplyResult{}, fmt.Errorf("close assisted apply proposals: %w", err)
	}
	result := AssistedApplyResult{PreviewID: previewID, EvidenceDigest: evidenceDigest}
	for _, proposal := range proposals {
		if err := ctx.Err(); err != nil {
			return AssistedApplyResult{}, err
		}
		if proposal.conflict {
			result.SkippedConflicts++
			continue
		}
		evidenceJSON, err := json.Marshal(map[string]string{
			"origin": proposal.evidence.Origin, "version": proposal.evidence.Version,
			"inputDigest": proposal.evidence.InputDigest, "filename": proposal.evidence.Filename,
			"matchedValue": proposal.evidence.MatchedValue, "proposalId": proposal.id,
		})
		if err != nil {
			return AssistedApplyResult{}, fmt.Errorf("encode assisted apply evidence: %w", err)
		}
		if proposal.kind == "field" {
			applied, titleUpdated, err := database.applyAssistedField(ctx, transaction, libraryID,
				jobID, previewID, parser, parserVersion, actor, proposal, evidenceJSON)
			if err != nil {
				return AssistedApplyResult{}, err
			}
			if applied {
				result.AppliedClaims++
			}
			if titleUpdated {
				result.UpdatedTitles++
			}
			continue
		}
		claimApplied, relationshipApplied, err := database.applyAssistedRelationship(ctx, transaction, libraryID, jobID,
			previewID, parser, parserVersion, actor, proposal, evidenceJSON)
		if err != nil {
			return AssistedApplyResult{}, err
		}
		if claimApplied {
			result.AppliedClaims++
		}
		if relationshipApplied {
			result.AppliedRelationships++
		}
	}
	if err := database.enqueueCatalogChangedTx(ctx, transaction, "catalog.assisted", json.RawMessage(`{"operation":"apply"}`)); err != nil {
		return AssistedApplyResult{}, err
	}
	if err := transaction.Commit(); err != nil {
		return AssistedApplyResult{}, fmt.Errorf("commit assisted preview apply: %w", err)
	}
	return result, nil
}

type assistedApplyProposal struct {
	id, sceneID, kind, field, targetID, valueJSON string
	confidence                                    float64
	conflict                                      bool
	relationshipPresent                           bool
	evidence                                      AssistedProposalEvidence
}

func (database *Database) applyAssistedField(ctx context.Context, transaction *sql.Tx, libraryID,
	jobID, previewID, parser, parserVersion, actor string, proposal assistedApplyProposal,
	evidenceJSON []byte) (bool, bool, error) {
	var existing int
	if err := transaction.QueryRowContext(ctx, database.bind(`SELECT COUNT(*) FROM scene_metadata_claims
		WHERE scene_id = ? AND field_name = ? AND provider = ? AND provider_version = ?
		AND evidence_digest = ?`), proposal.sceneID, proposal.field, parser, parserVersion,
		proposal.evidence.InputDigest).Scan(&existing); err != nil {
		return false, false, fmt.Errorf("find assisted field claim: %w", err)
	}
	if existing == 0 {
		id, err := newUUID()
		if err != nil {
			return false, false, fmt.Errorf("create assisted field claim identifier: %w", err)
		}
		if _, err := transaction.ExecContext(ctx, database.bind(`INSERT INTO scene_metadata_claims
			(id, scene_id, field_name, value_json, provider, provider_version, evidence_json,
			evidence_digest, confidence, authority, preview_id, job_id, actor, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`), id, proposal.sceneID, proposal.field,
			proposal.valueJSON, parser, parserVersion, string(evidenceJSON), proposal.evidence.InputDigest,
			proposal.confidence, 10, previewID, jobID, actor, formatTime(time.Now().UTC())); err != nil {
			return false, false, fmt.Errorf("create assisted field claim: %w", err)
		}
	}
	if proposal.field != "title" {
		return true, false, nil
	}
	var title string
	if err := json.Unmarshal([]byte(proposal.valueJSON), &title); err != nil || strings.TrimSpace(title) == "" {
		return false, false, ErrAssistedPreviewInvalid
	}
	var currentTitle, createdAt, updatedAt string
	var managed int
	if err := transaction.QueryRowContext(ctx, database.bind(`SELECT s.title, s.created_at, s.updated_at,
		EXISTS(SELECT 1 FROM scanner_renditions sr WHERE sr.library_id = ? AND sr.scene_id = s.id
		AND sr.managed = TRUE) FROM scenes s WHERE s.library_id = ? AND s.id = ?`),
		libraryID, libraryID, proposal.sceneID).Scan(&currentTitle, &createdAt, &updatedAt, &managed); err != nil {
		return false, false, fmt.Errorf("verify assisted title authority: %w", err)
	}
	if managed == 0 || createdAt != updatedAt {
		return true, existing > 0 && strings.TrimSpace(currentTitle) == strings.TrimSpace(title), nil
	}
	if _, err := transaction.ExecContext(ctx, database.bind(
		`UPDATE scenes SET title = ?, updated_at = ? WHERE library_id = ? AND id = ? AND updated_at = ?`),
		strings.TrimSpace(title), formatTime(time.Now().UTC()), libraryID, proposal.sceneID, updatedAt); err != nil {
		return false, false, fmt.Errorf("apply assisted scene title: %w", err)
	}
	return true, true, nil
}

func (database *Database) applyAssistedRelationship(ctx context.Context, transaction *sql.Tx, libraryID,
	jobID, previewID, parser, parserVersion, actor string, proposal assistedApplyProposal,
	evidenceJSON []byte) (bool, bool, error) {
	if proposal.targetID == "" {
		return false, false, ErrAssistedPreviewInvalid
	}
	if err := database.requireAssistedTarget(ctx, transaction, libraryID, proposal.targetID); err != nil {
		return false, false, err
	}
	return database.pinAssistedRelationshipClaimTx(ctx, transaction, jobID, previewID, parser, parserVersion, actor,
		proposal, evidenceJSON)
}

func validateAssistedPreview(params CreateAssistedPreviewParams) error {
	if strings.TrimSpace(params.LibraryID) == "" || (params.Type != "filename" && params.Type != "auto_tag") ||
		strings.TrimSpace(params.Parser) == "" || len(params.Parser) > 80 ||
		strings.TrimSpace(params.ParserVersion) == "" || len(params.ParserVersion) > 40 ||
		len(params.ScopeJSON) == 0 || len(params.ScopeJSON) > 64*1024 || !json.Valid(params.ScopeJSON) ||
		len(params.EvidenceDigest) != 64 || len(params.Proposals) > maximumAssistedProposals ||
		params.Counts.Proposals != int64(len(params.Proposals)) {
		return ErrAssistedPreviewInvalid
	}
	for _, proposal := range params.Proposals {
		if strings.TrimSpace(proposal.SceneID) == "" ||
			(proposal.Kind != "field" && proposal.Kind != "relationship") ||
			len(proposal.Field) > 80 || len(proposal.TargetKind) > 24 || len(proposal.TargetName) > 160 ||
			len(proposal.ValueJSON) > 8*1024 || !json.Valid(proposal.ValueJSON) ||
			math.IsNaN(proposal.Confidence) || math.IsInf(proposal.Confidence, 0) ||
			proposal.Confidence < 0 || proposal.Confidence > 1 ||
			len(proposal.ConflictReason) > 500 || len(proposal.Evidence.Origin) > 40 ||
			len(proposal.Evidence.Version) > 40 || len(proposal.Evidence.InputDigest) != 64 ||
			len(proposal.Evidence.Filename) > 500 || len(proposal.Evidence.MatchedValue) > 160 {
			return ErrAssistedPreviewInvalid
		}
	}
	return nil
}

func invalidAssistedIDs(values []string, maximum int) bool {
	if len(values) > maximum {
		return true
	}
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			return true
		}
		seen[value] = true
	}
	return false
}

func assistedPlaceholders(count int) string {
	values := make([]string, count)
	for index := range values {
		values[index] = "?"
	}
	return strings.Join(values, ",")
}

func assistedNullableString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.TrimSpace(value)
}

func (database *Database) requireAssistedLibrary(ctx context.Context, transaction *sql.Tx, libraryID string) error {
	var count int
	if err := transaction.QueryRowContext(ctx, database.bind(
		`SELECT COUNT(*) FROM libraries WHERE id = ?`), libraryID).Scan(&count); err != nil {
		return fmt.Errorf("verify assisted library: %w", err)
	}
	if count != 1 {
		return ErrLibraryNotFound
	}
	return nil
}

func (database *Database) requireAssistedScene(ctx context.Context, transaction *sql.Tx, libraryID, sceneID string) error {
	var count int
	if err := transaction.QueryRowContext(ctx, database.bind(
		`SELECT COUNT(*) FROM scenes WHERE library_id = ? AND id = ?`), libraryID, sceneID).Scan(&count); err != nil {
		return fmt.Errorf("verify assisted scene ownership: %w", err)
	}
	if count != 1 {
		return ErrAssistedPreviewInvalid
	}
	return nil
}

func (database *Database) requireAssistedTarget(ctx context.Context, transaction *sql.Tx, libraryID, entityID string) error {
	var count int
	if err := transaction.QueryRowContext(ctx, database.bind(
		`SELECT COUNT(*) FROM catalog_entities WHERE library_id = ? AND id = ?`), libraryID, entityID).Scan(&count); err != nil {
		return fmt.Errorf("verify assisted target ownership: %w", err)
	}
	if count != 1 {
		return ErrAssistedPreviewInvalid
	}
	return nil
}
