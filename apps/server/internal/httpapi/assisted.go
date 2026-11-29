package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/assisted"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type filenamePreviewRequest struct {
	SceneIDs []string `json:"sceneIds"`
}

type autoTagPreviewRequest struct {
	SceneIDs          []string `json:"sceneIds"`
	SourceIDs         []string `json:"sourceIds"`
	TargetKinds       []string `json:"targetKinds"`
	ExcludedEntityIDs []string `json:"excludedEntityIds"`
	IncludeAncestors  bool     `json:"includeAncestors"`
	DryRun            bool     `json:"dryRun"`
}

type assistedApplyRequest struct {
	IdempotencyKey string `json:"idempotencyKey"`
	ParentJobID    string `json:"parentJobId"`
}

func (handler *Handler) createFilenamePreview(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAssisted(response, request); !ok {
		return
	}
	var body filenamePreviewRequest
	if !handler.decodeCatalogBody(response, request, &body) {
		return
	}
	preview, err := handler.assisted.PreviewFilename(request.Context(), request.PathValue("libraryId"),
		assisted.FilenamePreviewParams{SceneIDs: body.SceneIDs})
	if err != nil {
		handler.writeAssistedError(response, request, err)
		return
	}
	writeJSON(response, http.StatusCreated, toAssistedPreviewResponse(preview))
}

func (handler *Handler) createAutoTagPreview(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAssisted(response, request); !ok {
		return
	}
	var body autoTagPreviewRequest
	if !handler.decodeCatalogBody(response, request, &body) {
		return
	}
	preview, err := handler.assisted.PreviewAutoTag(request.Context(), request.PathValue("libraryId"),
		assisted.AutoTagPreviewParams{SceneIDs: body.SceneIDs, SourceIDs: body.SourceIDs,
			TargetKinds: body.TargetKinds, ExcludedEntityIDs: body.ExcludedEntityIDs,
			IncludeAncestors: body.IncludeAncestors, DryRun: body.DryRun})
	if err != nil {
		handler.writeAssistedError(response, request, err)
		return
	}
	writeJSON(response, http.StatusCreated, toAssistedPreviewResponse(preview))
}

func (handler *Handler) getAssistedPreview(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAssisted(response, request); !ok {
		return
	}
	preview, err := handler.assisted.GetPreview(request.Context(), request.PathValue("libraryId"),
		request.PathValue("previewId"))
	if err != nil {
		handler.writeAssistedError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, toAssistedPreviewResponse(preview))
}

func (handler *Handler) applyAssistedPreview(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireAssisted(response, request)
	if !ok {
		return
	}
	previewID := request.PathValue("previewId")
	if _, err := handler.assisted.GetPreview(request.Context(), request.PathValue("libraryId"), previewID); err != nil {
		handler.writeAssistedError(response, request, err)
		return
	}
	var body assistedApplyRequest
	if !handler.decodeCatalogBody(response, request, &body) {
		return
	}
	if strings.TrimSpace(body.IdempotencyKey) == "" {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_assisted_apply",
			"An idempotency key is required.")
		return
	}
	job, created, err := handler.jobs.StartAssistedApply(request.Context(), request.PathValue("libraryId"),
		jobservice.StartAssistedApplyParams{PreviewID: previewID,
			IdempotencyKey: body.IdempotencyKey, ParentJobID: body.ParentJobID, Actor: principal.Subject})
	if err != nil {
		handler.writeJobError(response, request, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
	}
	writeJSON(response, status, toJobResponse(job))
}

func (handler *Handler) writeAssistedError(response http.ResponseWriter, request *http.Request, err error) {
	if errors.Is(err, assisted.ErrInvalidPreview) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_assisted_preview",
			"The assisted preview request is not valid.")
		return
	}
	if errors.Is(err, assisted.ErrPreviewNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "assisted_preview_not_found",
			"The assisted preview was not found.")
		return
	}
	if errors.Is(err, storage.ErrLibraryNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "library_not_found",
			"The library was not found.")
		return
	}
	writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
		"The assisted curation operation failed.")
}

func toAssistedPreviewResponse(preview assisted.Preview) map[string]any {
	proposals := make([]map[string]any, len(preview.Proposals))
	for index, proposal := range preview.Proposals {
		proposals[index] = map[string]any{
			"id": proposal.ID, "sceneId": proposal.SceneID, "kind": proposal.Kind,
			"field": proposal.Field, "targetEntityId": proposal.TargetEntityID,
			"targetKind": proposal.TargetKind, "targetName": proposal.TargetName,
			"value": proposal.ValueJSON, "confidence": proposal.Confidence,
			"conflict": proposal.Conflict, "conflictReason": proposal.ConflictReason,
			"evidence": map[string]any{"origin": proposal.Evidence.Origin,
				"version": proposal.Evidence.Version, "inputDigest": proposal.Evidence.InputDigest,
				"filename": proposal.Evidence.Filename, "matchedValue": proposal.Evidence.MatchedValue},
		}
	}
	return map[string]any{
		"id": preview.ID, "libraryId": preview.LibraryID, "type": preview.Type,
		"parser": preview.Parser, "parserVersion": preview.ParserVersion, "scope": preview.ScopeJSON,
		"evidenceDigest": preview.EvidenceDigest,
		"counts": map[string]any{"scenes": preview.Counts.Scenes, "proposals": preview.Counts.Proposals,
			"conflicts": preview.Counts.Conflicts, "fields": preview.Counts.Fields,
			"relations": preview.Counts.Relations},
		"proposals": proposals, "createdAt": preview.CreatedAt,
		"consequences": map[string]any{"metadataChanges": preview.Counts.Proposals - preview.Counts.Conflicts,
			"physicalChanges": 0, "outboundSubmissions": 0},
	}
}

func (handler *Handler) requireAssisted(response http.ResponseWriter, request *http.Request) (Principal, bool) {
	principal, err := handler.authorizePrincipal(request, CommandManageCatalog)
	if err != nil {
		writeAuthorizationError(response, request, err)
		return Principal{}, false
	}
	return principal, true
}
