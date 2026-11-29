package httpapi

import (
	"net/http"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Saved clips (home-rails.v8) are a scene, a range and a name: a
// range a person marked with the player's A-B loop and keeps in My
// Collection. They are user data, so Core stores none of them. It bounds each
// write, refuses one naming a scene outside the caller's Account Scope as a
// missing scene, and answers each clip under the scene it now reads as (after
// a scene identity merge, the canonical scene), keeping only in-scope ones.

type clipInputRequest struct {
	SceneID string `json:"sceneId"`
	StartMS int64  `json:"startMs"`
	EndMS   int64  `json:"endMs"`
	Name    string `json:"name"`
}

func (handler *Handler) listClips(response http.ResponseWriter, request *http.Request) {
	result, ok := handler.forwardAccountCollection(response, request, userdata.Request{Operation: userdata.OpListClips})
	if ok {
		writeJSON(response, http.StatusOK, map[string]any{"items": orEmpty(result.Clips)})
	}
}

func (handler *Handler) putClip(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireOIDCHomeRails(response, request)
	if !ok {
		return
	}
	generation, ok := clearGenerationQuery(response, request)
	// A write made for another account is refused before Account Scope and
	// the plugin.
	ok = ok && requireExpectedAccount(response, request, principal, queryExpectedAccount(request))
	var input clipInputRequest
	if !ok || !decodeAccountCollectionBody(response, request, &input) {
		return
	}
	result, ok := handler.invokeAccountCollection(response, request, principal, userdata.Request{
		Operation: userdata.OpPutClip, At: time.Now().UTC(), ClipID: request.PathValue("clipId"),
		Clip:            &userdata.ClipInput{SceneID: input.SceneID, StartMS: input.StartMS, EndMS: input.EndMS, Name: input.Name},
		ClearGeneration: generation})
	if !ok {
		return
	}
	if result.Clip == nil {
		// The scene left the caller's scope between the check and the answer.
		writeAPIError(response, request, http.StatusNotFound, "scene_not_found", "The scene was not found.")
		return
	}
	writeJSON(response, http.StatusOK, result.Clip)
}

func (handler *Handler) deleteClip(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.forwardCheckedRemoval(response, request, userdata.Request{
		Operation: userdata.OpDeleteClip, ClipID: request.PathValue("clipId")}); ok {
		response.WriteHeader(http.StatusNoContent)
	}
}
