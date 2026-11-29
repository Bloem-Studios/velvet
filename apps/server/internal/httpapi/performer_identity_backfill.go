package httpapi

import (
	"context"
	"net/http"
	"strconv"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type startPerformerIdentityBackfillRequest struct {
	Mode string `json:"mode"`
}

// startLibraryPerformerIdentityBackfill refuses: the cross-provider performer identity backfill
// is a maintenance operation, run with velvet-performer-identity while
// Core is stopped. Its runs are operational jobs, and their actions are listed below.
func (handler *Handler) startLibraryPerformerIdentityBackfill(response http.ResponseWriter, request *http.Request) {
	if !handler.requireJobs(response, request, CommandManageCatalog) {
		return
	}
	var input startPerformerIdentityBackfillRequest
	if err := decodeJSONBody(response, request, &input); err != nil ||
		(input.Mode != jobservice.PerformerIdentityDryRun && input.Mode != jobservice.PerformerIdentityApply) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The request body is not valid.")
		return
	}
	writeAPIError(response, request, http.StatusConflict, "performer_identity_backfill_maintenance",
		"The performer identity backfill is a maintenance operation: stop Core and run velvet-performer-identity against "+
			"the database, as docs/operations/performer-identity-backfill.md describes.")
}

// performerIdentityBackfillActionReader reads a backfill run's recorded actions.
type performerIdentityBackfillActionReader interface {
	PerformerIdentityBackfillActions(ctx context.Context, jobID string, after int64, limit int) ([]storage.PerformerIdentityBackfillAction, error)
}

// listPerformerIdentityBackfillActions pages through what a backfill run did, or a dry run would
// do, in order: an administrator reads a dry run's actions before an apply.
func (handler *Handler) listPerformerIdentityBackfillActions(response http.ResponseWriter, request *http.Request) {
	if !handler.requireJobs(response, request, CommandManageCatalog) {
		return
	}
	reader, ok := handler.jobRecords.(performerIdentityBackfillActionReader)
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable",
			"The performer identity backfill is unavailable.")
		return
	}
	job, err := handler.jobRecords.GetJob(request.Context(), request.PathValue("libraryId"), request.PathValue("jobId"))
	if err != nil {
		handler.writeJobError(response, request, err)
		return
	}
	if job.Type != storage.JobTypePerformerIdentityBackfill {
		writeAPIError(response, request, http.StatusNotFound, "job_not_found", "The job was not found.")
		return
	}
	after, limit := int64(0), 500
	if value := request.URL.Query().Get("after"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 0 {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "after must be a sequence number.")
			return
		}
		after = parsed
	}
	if value := request.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > storage.PerformerIdentityBackfillActionPage {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 1000.")
			return
		}
		limit = parsed
	}
	actions, err := reader.PerformerIdentityBackfillActions(request.Context(), job.ID, after, limit+1)
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "The actions could not be read.")
		return
	}
	more := len(actions) > limit
	if more {
		actions = actions[:limit]
	}
	items := make([]map[string]any, 0, len(actions))
	for _, action := range actions {
		items = append(items, map[string]any{"seq": action.Seq, "action": action.Action})
	}
	body := map[string]any{"items": items, "hasMore": more}
	if more {
		body["nextAfter"] = actions[len(actions)-1].Seq
	}
	writeJSON(response, http.StatusOK, body)
}
