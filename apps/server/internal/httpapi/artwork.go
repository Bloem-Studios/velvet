package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type artworkRequest struct {
	IdempotencyKey string `json:"idempotencyKey"`
	RenditionID    string `json:"renditionId"`
	TimestampMS    *int64 `json:"timestampMs"`
}

type artworkSelectionRequest struct {
	AssetID string `json:"assetId"`
}

type artworkResponse struct {
	Framing          *storage.ArtworkFraming   `json:"framing,omitempty"`
	FramingSourceURL string                    `json:"framingSourceUrl,omitempty"`
	LibraryID        string                    `json:"libraryId"`
	TargetKind       storage.ArtworkTargetKind `json:"targetKind"`
	TargetID         string                    `json:"targetId"`
	Role             string                    `json:"role"`
	AssetID          string                    `json:"assetId"`
	RecipeVersion    string                    `json:"recipeVersion"`
	Status           string                    `json:"status"`
	URL              string                    `json:"url"`
	// Tone is how a transparent logo at URL reads: light, dark
	// or mixed; absent for anything else.
	Tone string `json:"tone,omitempty"`
	// CropRejected is set on a studio's mark when an administrator rejected
	// the emblem Velvet cut from its logo.
	CropRejected bool                       `json:"cropRejected,omitempty"`
	CreatedAt    *time.Time                 `json:"createdAt"`
	UpdatedAt    *time.Time                 `json:"updatedAt"`
	Candidates   []artworkCandidateResponse `json:"candidates,omitempty"`
}

type artworkCandidateResponse struct {
	AssetID  string `json:"assetId"`
	Source   string `json:"source"`
	Status   string `json:"status"`
	URL      string `json:"url"`
	Tone     string `json:"tone,omitempty"`
	Width    int64  `json:"width"`
	Height   int64  `json:"height"`
	Selected bool   `json:"selected"`
}

func (handler *Handler) startArtwork(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireArtwork(response, request, CommandManageCatalog)
	if !ok {
		return
	}
	var body artworkRequest
	if !handler.decodeCatalogBody(response, request, &body) {
		return
	}
	artwork, asset, job, created, err := handler.jobs.StartArtwork(request.Context(), request.PathValue("libraryId"),
		jobservice.StartArtworkParams{TargetKind: storage.ArtworkTargetKind(request.PathValue("targetKind")),
			TargetID: request.PathValue("targetId"), Role: request.PathValue("role"),
			IdempotencyKey: body.IdempotencyKey, Actor: principal.Subject,
			RenditionID: body.RenditionID, TimestampMS: body.TimestampMS})
	if err != nil {
		handler.writeArtworkError(response, request, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
	}
	writeJSON(response, status, map[string]any{"artwork": toArtworkResponse(artwork),
		"asset": toGeneratedAssetResponse(asset, nil), "job": toJobResponse(job), "created": created})
}

func (handler *Handler) getArtwork(response http.ResponseWriter, request *http.Request) {
	artwork, err := handler.artwork.GetArtwork(request.Context(), request.PathValue("libraryId"),
		storage.ArtworkTargetKind(request.PathValue("targetKind")), request.PathValue("targetId"), request.PathValue("role"))
	if err != nil {
		handler.writeArtworkError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, toArtworkResponse(artwork))
}

func (handler *Handler) selectArtwork(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireArtworkStore(response, request)
	if !ok {
		return
	}
	var body artworkSelectionRequest
	if !handler.decodeCatalogBody(response, request, &body) {
		return
	}
	artwork, err := handler.artwork.SelectArtwork(request.Context(), request.PathValue("libraryId"),
		storage.ArtworkTargetKind(request.PathValue("targetKind")), request.PathValue("targetId"),
		request.PathValue("role"), body.AssetID, principal.Subject)
	if err != nil {
		handler.writeArtworkError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, toArtworkResponse(artwork))
}

func (handler *Handler) resetArtwork(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireArtworkStore(response, request); !ok {
		return
	}
	err := handler.artwork.ResetArtwork(request.Context(), request.PathValue("libraryId"),
		storage.ArtworkTargetKind(request.PathValue("targetKind")), request.PathValue("targetId"), request.PathValue("role"))
	if err != nil {
		handler.writeArtworkError(response, request, err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

// StudioMarkStore rejects, and undoes the rejection of, the emblem Velvet
// cut from a studio's logo as its square mark.
type StudioMarkStore interface {
	RejectStudioMarkCrop(context.Context, string, string, string) (storage.CatalogArtwork, error)
	UndoStudioMarkCropRejection(context.Context, string, string) (storage.CatalogArtwork, error)
}

// rejectStudioMarkCrop rejects the studio's cut emblem: its mark falls back
// to a provider's square image or none, and no emblem is cut for it again
// until the rejection is undone.
func (handler *Handler) rejectStudioMarkCrop(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireArtworkStore(response, request)
	if !ok {
		return
	}
	store, ok := handler.artwork.(StudioMarkStore)
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable",
			"Studio marks are not available.")
		return
	}
	artwork, err := store.RejectStudioMarkCrop(request.Context(), request.PathValue("libraryId"),
		request.PathValue("studioId"), principal.Subject)
	if err != nil {
		handler.writeArtworkError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, toArtworkResponse(artwork))
}

// undoStudioMarkCropRejection lets an emblem be cut for the studio again.
func (handler *Handler) undoStudioMarkCropRejection(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireArtworkStore(response, request); !ok {
		return
	}
	store, ok := handler.artwork.(StudioMarkStore)
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable",
			"Studio marks are not available.")
		return
	}
	artwork, err := store.UndoStudioMarkCropRejection(request.Context(), request.PathValue("libraryId"),
		request.PathValue("studioId"))
	if err != nil {
		handler.writeArtworkError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, toArtworkResponse(artwork))
}

// requireArtworkStore guards artwork binding changes, which need no job service.
func (handler *Handler) requireArtworkStore(response http.ResponseWriter, request *http.Request) (Principal, bool) {
	return handler.requireAuthorization(response, request, CommandManageCatalog)
}

func (handler *Handler) requireArtwork(response http.ResponseWriter, request *http.Request, command Command) (Principal, bool) {
	return handler.requireAuthorization(response, request, command)
}

func (handler *Handler) writeArtworkError(response http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrArtworkNotFound), errors.Is(err, storage.ErrGeneratedAssetNotFound):
		writeAPIError(response, request, http.StatusNotFound, "artwork_not_found", "The artwork target or source was not found.")
	case errors.Is(err, storage.ErrArtworkInvalid), errors.Is(err, storage.ErrGeneratedAssetInvalid):
		writeAPIError(response, request, http.StatusBadRequest, "invalid_artwork_request", "The artwork request is not valid.")
	case errors.Is(err, storage.ErrJobConflict):
		writeAPIError(response, request, http.StatusConflict, "job_conflict", "The artwork job conflicts with an existing request.")
	default:
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "The artwork operation failed.")
	}
}

func toArtworkResponse(artwork storage.CatalogArtwork) artworkResponse {
	result := artworkResponse{LibraryID: artwork.LibraryID, TargetKind: artwork.TargetKind,
		TargetID: artwork.TargetID, Role: artwork.Role, AssetID: artwork.AssetID,
		RecipeVersion: artwork.RecipeVersion, Status: artwork.Status,
		URL: readyArtworkURL(artwork.LibraryID, artwork.AssetID, artwork.Status), CropRejected: artwork.CropRejected}
	if result.URL != "" {
		result.Tone = artwork.Tone
	}
	if artwork.Framing != nil {
		result.Framing = artwork.Framing
		result.FramingSourceURL = readyArtworkURL(artwork.LibraryID, artwork.Framing.SourceAssetID, "ready")
	}
	if !artwork.CreatedAt.IsZero() {
		result.CreatedAt = &artwork.CreatedAt
	}
	if !artwork.UpdatedAt.IsZero() {
		result.UpdatedAt = &artwork.UpdatedAt
	}
	for _, candidate := range artwork.Candidates {
		item := artworkCandidateResponse{AssetID: candidate.AssetID, Source: candidate.Source,
			Status: candidate.Status, URL: readyArtworkURL(artwork.LibraryID, candidate.AssetID, candidate.Status),
			Width: candidate.Width, Height: candidate.Height, Selected: candidate.Selected}
		if item.URL != "" {
			item.Tone = candidate.Tone
		}
		result.Candidates = append(result.Candidates, item)
	}
	return result
}

func readyArtworkURL(libraryID, assetID, status string) string {
	if status != string(storage.GeneratedAssetReady) || assetID == "" {
		return ""
	}
	return generatedAssetContentURL(libraryID, assetID)
}

func generatedAssetContentURL(libraryID, assetID string) string {
	return "/api/v1/libraries/" + libraryID + "/generated-assets/" + assetID + "/content"
}
