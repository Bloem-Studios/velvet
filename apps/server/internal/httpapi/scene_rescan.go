package httpapi

import (
	"errors"
	"github.com/Velvet-Project/velvet-server/internal/sourceroot"
	"net/http"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func (handler *Handler) rescanCanonicalScene(response http.ResponseWriter, request *http.Request) {
	libraryID := request.PathValue("libraryId")
	sceneID := request.PathValue("sceneId")
	graph, err := handler.canonicalScenes.GetCanonicalSceneGraph(request.Context(), sceneID)
	if err != nil {
		if errors.Is(err, storage.ErrSceneNotFound) {
			writeAPIError(response, request, http.StatusNotFound, "scene_not_found", "The scene was not found.")
			return
		}
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "The scene could not be loaded.")
		return
	}
	if graph.Library.ID != libraryID {
		writeAPIError(response, request, http.StatusNotFound, "scene_not_found", "The scene was not found in this library.")
		return
	}

	paths := make(map[string]struct{})
	for _, edition := range graph.Editions {
		for _, presentation := range edition.Presentations {
			for _, rendition := range presentation.Renditions {
				location, resolveErr := handler.playbackSessions.ResolveRenditionOriginal(request.Context(), sceneID,
					rendition.Rendition.ID)
				if errors.Is(resolveErr, storage.ErrPlaybackSessionNotFound) {
					continue
				}
				if resolveErr != nil {
					writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
						"The scene media could not be resolved.")
					return
				}
				path, pathErr := sourceroot.Path(location.SourceRoot, location.RelativePath)
				if pathErr != nil {
					continue // an unresolved source has nothing to rescan
				}
				paths[path] = struct{}{}
			}
		}
	}
	if len(paths) == 0 {
		writeAPIError(response, request, http.StatusUnprocessableEntity, "scene_media_unavailable",
			"The scene has no available filesystem media to rescan.")
		return
	}

	jobs := make([]jobResponse, 0, len(paths))
	createdCount := 0
	for path := range paths {
		job, created, startErr := handler.jobs.StartPathScan(request.Context(), libraryID,
			jobservice.StartPathScanParams{Path: path, EventType: "scene-rescan", DeliveryID: newRequestID(), Interactive: true})
		if startErr != nil {
			handler.writeJobError(response, request, startErr)
			return
		}
		if created {
			createdCount++
		}
		jobs = append(jobs, toJobResponse(job))
	}
	status := http.StatusOK
	if createdCount > 0 {
		status = http.StatusAccepted
	}
	writeJSON(response, status, map[string]any{
		"jobs":   jobs,
		"queued": createdCount,
		"reused": len(jobs) - createdCount,
	})
}
