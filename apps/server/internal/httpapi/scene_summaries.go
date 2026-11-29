package httpapi

import (
	"net/http"
	"regexp"
	"strings"
)

const maxSceneSummaryIDs = 50

var sceneSummaryID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

type sceneSummaryMatch struct {
	RequestedID string                         `json:"requestedId"`
	Scene       canonicalSceneListItemResponse `json:"scene"`
}

func (handler *Handler) listSceneSummaries(response http.ResponseWriter, request *http.Request) {
	raw := request.URL.Query().Get("ids")
	if len(raw) > maxSceneSummaryIDs*65-1 {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The scene IDs are not valid.")
		return
	}
	ids := strings.Split(raw, ",")
	if len(ids) > maxSceneSummaryIDs {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The scene IDs are not valid.")
		return
	}
	for _, id := range ids {
		if !sceneSummaryID.MatchString(id) {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The scene IDs are not valid.")
			return
		}
	}
	scope, ok := handler.resolveAccountScope(response, request)
	if !ok {
		return
	}
	scenes, err := handler.catalog.SceneSummaryMatches(request.Context(), ids, scope.LibraryIDs())
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Scene summaries could not be retrieved.")
		return
	}
	items := make([]sceneSummaryMatch, 0, len(scenes))
	for _, id := range ids {
		if scene, found := scenes[id]; found {
			items = append(items, sceneSummaryMatch{RequestedID: id, Scene: sceneListItem(scene)})
			delete(scenes, id)
		}
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}
