package httpapi

import (
	"net/http"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Timed-action choices (home-rails.v9) are the script variant a person picked
// per scene and axis. They are user data: Core checks the scene is in the
// caller's Account Scope (404 scene_not_found otherwise) and forwards.

type timedActionChoiceRequest struct {
	Variant *string `json:"variant"`
}

type timedActionChoiceResponse struct {
	Axis      string    `json:"axis"`
	Variant   string    `json:"variant"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func timedActionChoiceAnswer(choice userdata.TimedActionChoice) timedActionChoiceResponse {
	return timedActionChoiceResponse{Axis: choice.Axis, Variant: choice.Variant, UpdatedAt: choice.UpdatedAt}
}

func (handler *Handler) getTimedActionChoices(response http.ResponseWriter, request *http.Request) {
	result, ok := handler.forwardAccountCollection(response, request, userdata.Request{
		Operation: userdata.OpGetTimedActionChoices, SceneID: request.PathValue("sceneId")})
	if !ok {
		return
	}
	items := make([]timedActionChoiceResponse, 0, len(result.TimedActionChoices))
	for _, choice := range result.TimedActionChoices {
		items = append(items, timedActionChoiceAnswer(choice))
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

func (handler *Handler) putTimedActionChoice(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireOIDCHomeRails(response, request)
	if !ok {
		return
	}
	generation, ok := clearGenerationQuery(response, request)
	ok = ok && requireExpectedAccount(response, request, principal, queryExpectedAccount(request))
	var input timedActionChoiceRequest
	if !ok || !decodeAccountCollectionBody(response, request, &input) {
		return
	}
	result, ok := handler.invokeAccountCollection(response, request, principal, userdata.Request{
		Operation: userdata.OpPutTimedActionChoice, At: time.Now().UTC(), SceneID: request.PathValue("sceneId"),
		Axis: request.PathValue("axis"), Variant: input.Variant, ClearGeneration: generation})
	if !ok {
		return
	}
	if result.TimedActionChoice == nil {
		writeHomeRailError(response, request, userdata.ErrUnavailable)
		return
	}
	writeJSON(response, http.StatusOK, timedActionChoiceAnswer(*result.TimedActionChoice))
}

func (handler *Handler) deleteTimedActionChoice(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.forwardCheckedRemoval(response, request, userdata.Request{
		Operation: userdata.OpDeleteTimedActionChoice, SceneID: request.PathValue("sceneId"),
		Axis: request.PathValue("axis")}); ok {
		response.WriteHeader(http.StatusNoContent)
	}
}
