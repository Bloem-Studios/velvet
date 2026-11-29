package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// sceneNumberStore assigns and resolves stable numeric scene IDs.
type sceneNumberStore interface {
	EnsureSceneNumericID(context.Context, string) (int64, error)
	ResolveSceneNumericID(context.Context, int64) (string, error)
}

// sceneNumericID is the scene's stable number, assigned on first read, or 0
// when this server cannot number scenes. A failure leaves the number out
// rather than failing the scene read.
func (handler *Handler) sceneNumericID(ctx context.Context, sceneID string) int64 {
	numbers, ok := handler.canonicalScenes.(sceneNumberStore)
	if !ok {
		return 0
	}
	number, err := numbers.EnsureSceneNumericID(ctx, sceneID)
	if err != nil {
		return 0
	}
	return number
}

// resolveSceneNumber maps a scene number back to its scene.
func (handler *Handler) resolveSceneNumber(response http.ResponseWriter, request *http.Request) {
	if err := handler.authorize(request, CommandReadCatalogScene); err != nil {
		writeAuthorizationError(response, request, err)
		return
	}
	numbers, ok := handler.canonicalScenes.(sceneNumberStore)
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable", "Scene numbers are unavailable.")
		return
	}
	number, err := strconv.ParseInt(request.PathValue("numericId"), 10, 64)
	if err != nil || number < 1 {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The scene number is not valid.")
		return
	}
	sceneID, err := numbers.ResolveSceneNumericID(request.Context(), number)
	if errors.Is(err, storage.ErrSceneNumberNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "scene_not_found", "The scene was not found.")
		return
	}
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "The scene number could not be resolved.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"sceneId": sceneID, "numericId": number})
}
