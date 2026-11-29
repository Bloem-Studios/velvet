package httpapi

import (
	"github.com/Velvet-Project/velvet-server/internal/userdata"
	"net/http"
	"time"
)

func (handler *Handler) getRecommendationFeedback(response http.ResponseWriter, request *http.Request) {
	result, ok := handler.forwardAccountCollection(response, request, userdata.Request{Operation: userdata.OpGetRecommendationFeedback})
	if ok {
		response.Header().Set("Cache-Control", "private, no-store")
		writeJSON(response, 200, map[string]any{"items": orEmpty(result.Feedback)})
	}
}

// putRecommendationFeedback changes one feedback item, or resets them all. A
// change is a checked write and needs clearGeneration; a reset is a clear and
// takes none (a well-formed one is ignored).
func (handler *Handler) putRecommendationFeedback(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireOIDCHomeRails(response, request)
	var input userdata.FeedbackCommand
	if !ok || !decodeAccountCollectionBody(response, request, &input) {
		return
	}
	command := userdata.Request{Operation: userdata.OpPutRecommendationFeedback, At: time.Now().UTC(), Feedback: &input}
	if input.Action == "reset" {
		ok = optionalClearGenerationQuery(response, request)
	} else {
		command.ClearGeneration, ok = clearGenerationQuery(response, request)
	}
	// A change made for another account is refused before Account Scope and
	// the plugin.
	if !ok || !requireExpectedAccount(response, request, principal, queryExpectedAccount(request)) {
		return
	}
	result, ok := handler.invokeAccountCollection(response, request, principal, command)
	if ok {
		response.Header().Set("Cache-Control", "private, no-store")
		writeJSON(response, 200, map[string]any{"items": orEmpty(result.Feedback)})
	}
}
