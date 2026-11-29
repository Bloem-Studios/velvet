package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type authorizationAuditEventResponse struct {
	ID                 string    `json:"id"`
	ActorKind          string    `json:"actorKind"`
	ActorSubjectDigest string    `json:"actorSubjectDigest"`
	ActorRole          string    `json:"actorRole"`
	Action             string    `json:"action"`
	Outcome            string    `json:"outcome"`
	RequestID          string    `json:"requestId"`
	Target             string    `json:"target,omitempty"`
	CreatedAt          time.Time `json:"createdAt"`
}

func (handler *Handler) listAuthorizationAuditEvents(response http.ResponseWriter, request *http.Request) {
	limit := 50
	if value := request.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 200 {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
				"The audit page request is not valid.")
			return
		}
		limit = parsed
	}
	events, err := handler.audit.ListAuthorizationAuditEvents(request.Context(), limit)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidAuditEvent) {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
				"The audit page request is not valid.")
			return
		}
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
			"Authorization audit events could not be listed.")
		return
	}
	items := make([]authorizationAuditEventResponse, len(events))
	for index, event := range events {
		items[index] = authorizationAuditEventResponse{ID: event.ID, ActorKind: event.ActorKind,
			ActorSubjectDigest: event.ActorSubjectDigest, ActorRole: event.ActorRole,
			Action: event.Action, Outcome: event.Outcome, RequestID: event.RequestID,
			Target: event.Target, CreatedAt: event.CreatedAt}
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items, "nextCursor": nil})
}
