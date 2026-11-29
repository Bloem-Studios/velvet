package httpapi

import (
	"errors"
	"net/http"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type sceneFileLocationResponse struct {
	EditionID      string `json:"editionId"`
	PresentationID string `json:"presentationId"`
	RenditionID    string `json:"renditionId"`
	LocationID     string `json:"locationId"`
	SourceID       string `json:"sourceId"`
	SourceName     string `json:"sourceName"`
	RelativePath   string `json:"relativePath"`
	Available      bool   `json:"available"`
	SizeBytes      int64  `json:"sizeBytes"`
}

func (handler *Handler) listSceneFileLocations(response http.ResponseWriter, request *http.Request) {
	if err := handler.authorize(request, CommandAdmin); err != nil {
		writeAuthorizationError(response, request, err)
		return
	}
	files, err := handler.catalog.SceneFiles(request.Context(), request.PathValue("sceneId"))
	if errors.Is(err, storage.ErrSceneNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "scene_not_found", "The scene was not found.")
		return
	}
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Scene file details could not be retrieved.")
		return
	}
	items := make([]sceneFileLocationResponse, 0, len(files))
	for _, file := range files {
		items = append(items, sceneFileLocationResponse{
			EditionID: file.EditionID, PresentationID: file.PresentationID,
			RenditionID: file.RenditionID, LocationID: file.LocationID,
			SourceID: file.SourceID, SourceName: file.SourceName,
			RelativePath: file.RelativePath, Available: file.Available, SizeBytes: file.SizeBytes,
		})
	}
	response.Header().Set("Cache-Control", "private, no-store")
	writeJSON(response, http.StatusOK, struct {
		Items []sceneFileLocationResponse `json:"items"`
	}{Items: items})
}
