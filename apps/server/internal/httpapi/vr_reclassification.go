package httpapi

import (
	"context"
	"encoding/csv"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// libraryVRReclassifications is the optional job-service capability behind
// the library VR reclassification routes.
type libraryVRReclassifications interface {
	StartVRReclassification(context.Context, string, string, string) (storage.Job, bool, error)
	VRReclassificationStatus(context.Context, string) (jobservice.VRReclassificationStatus, error)
	VRReclassificationReport(context.Context, string, string) (jobservice.VRReclassificationReport, error)
	VRReclassificationProposals(context.Context, string, string, string, string, int) ([]storage.VRProposal, string, error)
	CancelVRReclassification(context.Context, string, string) (storage.Job, error)
}

type startVRReclassificationRequest struct {
	Mode     string `json:"mode"`
	DryRunID string `json:"dryRunId"`
}

// vrReclassificationRunResponse is a run as the VR reclassification routes
// read it; the jobs routes read the same run as its OperationalJob.
type vrReclassificationRunResponse struct {
	ID          string                            `json:"id"`
	LibraryID   string                            `json:"libraryId"`
	Mode        string                            `json:"mode"`
	DryRunID    *string                           `json:"dryRunId"`
	Status      storage.JobStatus                 `json:"status"`
	Progress    jobProgressResponse               `json:"progress"`
	Error       jobErrorResponse                  `json:"error"`
	Result      *vrReclassificationResultResponse `json:"result"`
	CreatedAt   time.Time                         `json:"createdAt"`
	StartedAt   *time.Time                        `json:"startedAt"`
	CompletedAt *time.Time                        `json:"completedAt"`
	UpdatedAt   time.Time                         `json:"updatedAt"`
}

type vrReclassificationStatusResponse struct {
	LibraryID string                         `json:"libraryId"`
	DryRun    *vrReclassificationRunResponse `json:"dryRun"`
	Apply     *vrReclassificationRunResponse `json:"apply"`
}

type vrReclassificationCountResponse struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

type vrReclassificationResultResponse struct {
	Examined  int64                             `json:"examined"`
	Changed   int64                             `json:"changed"`
	Proposals int64                             `json:"proposals"`
	ByRule    []vrReclassificationCountResponse `json:"byRule"`
	Skipped   []vrReclassificationCountResponse `json:"skipped"`
}

type vrReclassificationLayoutResponse struct {
	Kind         string `json:"kind"`
	Projection   string `json:"projection"`
	StereoLayout string `json:"stereoLayout"`
	LensProfile  string `json:"lensProfile"`
	Origin       string `json:"origin"`
}

type vrReclassificationProposalResponse struct {
	PresentationID string                           `json:"presentationId"`
	SceneID        string                           `json:"sceneId"`
	SourceID       string                           `json:"sourceId"`
	RelativePath   string                           `json:"relativePath"`
	Rule           string                           `json:"rule"`
	From           vrReclassificationLayoutResponse `json:"from"`
	To             vrReclassificationLayoutResponse `json:"to"`
	Confidence     float64                          `json:"confidence"`
	Width          int64                            `json:"width"`
	Height         int64                            `json:"height"`
}

type vrReclassificationReportResponse struct {
	Run vrReclassificationRunResponse `json:"run"`
	// Checkpoint is the run's committed progress, also while it runs.
	Checkpoint vrReclassificationResultResponse     `json:"checkpoint"`
	Samples    []vrReclassificationProposalResponse `json:"samples"`
}

func vrReclassificationResult(examined, changed, proposals int64, byRule,
	skipped map[string]int64) vrReclassificationResultResponse {
	return vrReclassificationResultResponse{Examined: examined, Changed: changed, Proposals: proposals,
		ByRule: vrReclassificationCounts(byRule), Skipped: vrReclassificationCounts(skipped)}
}

func toVRReclassificationRunResponse(job storage.Job) vrReclassificationRunResponse {
	request := jobservice.VRReclassificationRequestOf(job)
	response := vrReclassificationRunResponse{ID: job.ID, LibraryID: job.LibraryID, Mode: request.Mode,
		Status: job.Status, Progress: jobProgressResponse{Current: job.Progress.Current, Total: job.Progress.Total,
			Unit: job.Progress.Unit},
		Error:     jobErrorResponse{Code: job.Error.Code, Message: job.Error.Message},
		CreatedAt: job.CreatedAt, StartedAt: job.StartedAt, CompletedAt: job.CompletedAt, UpdatedAt: job.UpdatedAt}
	if request.DryRunJobID != "" {
		dryRunID := request.DryRunJobID
		response.DryRunID = &dryRunID
	}
	if result := jobservice.VRReclassificationResultOf(job); result != nil {
		counts := vrReclassificationResult(result.Examined, result.Changed, result.Proposals, result.ByRule,
			result.Skipped)
		response.Result = &counts
	}
	return response
}

func toVRReclassificationProposal(proposal storage.VRProposal) vrReclassificationProposalResponse {
	return vrReclassificationProposalResponse{PresentationID: proposal.PresentationID, SceneID: proposal.SceneID,
		SourceID: proposal.SourceID, RelativePath: proposal.RelativePath, Rule: proposal.Rule,
		From: vrReclassificationLayoutResponse{Kind: proposal.FromKind, Projection: proposal.FromProjection,
			StereoLayout: proposal.FromStereoLayout, LensProfile: proposal.FromLensProfile, Origin: proposal.FromOrigin},
		To: vrReclassificationLayoutResponse{Kind: proposal.ToKind, Projection: proposal.ToProjection,
			StereoLayout: proposal.ToStereoLayout, LensProfile: proposal.ToLensProfile, Origin: proposal.ToOrigin},
		Confidence: proposal.Confidence, Width: proposal.Width, Height: proposal.Height}
}

func optionalVRReclassificationRun(job *storage.Job) *vrReclassificationRunResponse {
	if job == nil {
		return nil
	}
	response := toVRReclassificationRunResponse(*job)
	return &response
}

func (handler *Handler) vrReclassifications(response http.ResponseWriter, request *http.Request) (libraryVRReclassifications, bool) {
	if !handler.requireJobs(response, request, CommandManageCatalog) {
		return nil, false
	}
	operations, ok := handler.jobs.(libraryVRReclassifications)
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable",
			"VR reclassification is unavailable.")
		return nil, false
	}
	return operations, true
}

func (handler *Handler) getLibraryVRReclassifications(response http.ResponseWriter, request *http.Request) {
	operations, ok := handler.vrReclassifications(response, request)
	if !ok {
		return
	}
	libraryID := request.PathValue("libraryId")
	if handler.libraries != nil {
		if _, err := handler.libraries.GetLibrary(request.Context(), libraryID); err != nil {
			writeVRReclassificationError(response, request, err)
			return
		}
	}
	status, err := operations.VRReclassificationStatus(request.Context(), libraryID)
	if err != nil {
		writeVRReclassificationError(response, request, err)
		return
	}
	writeJSON(response, http.StatusOK, vrReclassificationStatusResponse{LibraryID: libraryID,
		DryRun: optionalVRReclassificationRun(status.DryRun), Apply: optionalVRReclassificationRun(status.Apply)})
}

func (handler *Handler) startLibraryVRReclassification(response http.ResponseWriter, request *http.Request) {
	operations, ok := handler.vrReclassifications(response, request)
	if !ok {
		return
	}
	var input startVRReclassificationRequest
	if err := decodeJSONBody(response, request, &input); err != nil ||
		(input.Mode != jobservice.VRReclassificationDryRun && input.Mode != jobservice.VRReclassificationApply) ||
		(input.Mode == jobservice.VRReclassificationDryRun && input.DryRunID != "") {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The request body is not valid.")
		return
	}
	job, created, err := operations.StartVRReclassification(request.Context(), request.PathValue("libraryId"),
		input.Mode, input.DryRunID)
	if err != nil {
		writeVRReclassificationError(response, request, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
	}
	writeJSON(response, status, map[string]any{"run": toVRReclassificationRunResponse(job), "created": created})
}

func (handler *Handler) getLibraryVRReclassification(response http.ResponseWriter, request *http.Request) {
	operations, ok := handler.vrReclassifications(response, request)
	if !ok {
		return
	}
	report, err := operations.VRReclassificationReport(request.Context(), request.PathValue("libraryId"),
		request.PathValue("runId"))
	if err != nil {
		writeVRReclassificationError(response, request, err)
		return
	}
	proposals := int64(0)
	if report.Result != nil {
		proposals = report.Result.Proposals
	}
	body := vrReclassificationReportResponse{Run: toVRReclassificationRunResponse(report.Job),
		Checkpoint: vrReclassificationResult(report.Progress.Examined, report.Progress.Changed, proposals,
			report.Progress.ByRule, report.Progress.Skipped),
		Samples: make([]vrReclassificationProposalResponse, 0, len(report.Samples))}
	for _, sample := range report.Samples {
		body.Samples = append(body.Samples, toVRReclassificationProposal(sample))
	}
	writeJSON(response, http.StatusOK, body)
}

// vrProposalPageQuery reads the rule, cursor, and limit of a proposals page.
func vrProposalPageQuery(request *http.Request) (string, string, int, bool) {
	query := request.URL.Query()
	rule := strings.TrimSpace(query.Get("rule"))
	cursor := strings.TrimSpace(query.Get("cursor"))
	limit := 200
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 1000 {
			return "", "", 0, false
		}
		limit = parsed
	}
	if len(rule) > 64 || len(cursor) > 36 {
		return "", "", 0, false
	}
	return rule, cursor, limit, true
}

func (handler *Handler) listLibraryVRReclassificationProposals(response http.ResponseWriter, request *http.Request) {
	operations, ok := handler.vrReclassifications(response, request)
	if !ok {
		return
	}
	rule, cursor, limit, valid := vrProposalPageQuery(request)
	if !valid {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The proposal page is not valid.")
		return
	}
	proposals, next, err := operations.VRReclassificationProposals(request.Context(), request.PathValue("libraryId"),
		request.PathValue("runId"), rule, cursor, limit)
	if err != nil {
		writeVRReclassificationError(response, request, err)
		return
	}
	items := make([]vrReclassificationProposalResponse, 0, len(proposals))
	for _, proposal := range proposals {
		items = append(items, toVRReclassificationProposal(proposal))
	}
	var nextCursor *string
	if next != "" {
		nextCursor = &next
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items, "nextCursor": nextCursor})
}

// exportLibraryVRReclassificationProposals writes every proposal of a run as
// CSV, optionally of one rule, reading it in pages.
func (handler *Handler) exportLibraryVRReclassificationProposals(response http.ResponseWriter, request *http.Request) {
	operations, ok := handler.vrReclassifications(response, request)
	if !ok {
		return
	}
	rule := strings.TrimSpace(request.URL.Query().Get("rule"))
	if len(rule) > 64 {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The proposal filter is not valid.")
		return
	}
	libraryID, runID := request.PathValue("libraryId"), request.PathValue("runId")
	proposals, next, err := operations.VRReclassificationProposals(request.Context(), libraryID, runID, rule, "", 1000)
	if err != nil {
		writeVRReclassificationError(response, request, err)
		return
	}
	response.Header().Set("Content-Type", "text/csv; charset=utf-8")
	response.Header().Set("Content-Disposition", `attachment; filename="vr-reclassification-`+runID+`.csv"`)
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(http.StatusOK)
	writer := csv.NewWriter(response)
	_ = writer.Write([]string{"presentation_id", "scene_id", "source_id", "relative_path", "rule", "from_kind",
		"from_projection", "from_stereo_layout", "from_lens_profile", "from_origin", "to_kind", "to_projection",
		"to_stereo_layout", "to_lens_profile", "to_origin", "confidence", "width", "height"})
	for {
		for _, item := range proposals {
			_ = writer.Write([]string{item.PresentationID, item.SceneID, item.SourceID, csvSafe(item.RelativePath),
				item.Rule, item.FromKind, item.FromProjection, item.FromStereoLayout, item.FromLensProfile,
				item.FromOrigin, item.ToKind, item.ToProjection, item.ToStereoLayout, item.ToLensProfile, item.ToOrigin,
				strconv.FormatFloat(item.Confidence, 'f', -1, 64), strconv.FormatInt(item.Width, 10),
				strconv.FormatInt(item.Height, 10)})
		}
		writer.Flush()
		if next == "" || writer.Error() != nil {
			return
		}
		if proposals, next, err = operations.VRReclassificationProposals(request.Context(), libraryID, runID, rule,
			next, 1000); err != nil {
			return
		}
	}
}

// csvSafe keeps a spreadsheet from reading a path that starts with a formula
// character as a formula.
func csvSafe(value string) string {
	if value != "" && strings.ContainsRune("=+-@\t\r", rune(value[0])) {
		return "'" + value
	}
	return value
}

func (handler *Handler) cancelLibraryVRReclassification(response http.ResponseWriter, request *http.Request) {
	operations, ok := handler.vrReclassifications(response, request)
	if !ok {
		return
	}
	job, err := operations.CancelVRReclassification(request.Context(), request.PathValue("libraryId"),
		request.PathValue("runId"))
	if err != nil {
		writeVRReclassificationError(response, request, err)
		return
	}
	writeJSON(response, http.StatusAccepted, toVRReclassificationRunResponse(job))
}

func vrReclassificationCounts(counts map[string]int64) []vrReclassificationCountResponse {
	sorted := jobservice.SortedVRReclassificationCounts(counts)
	result := make([]vrReclassificationCountResponse, 0, len(sorted))
	for _, count := range sorted {
		result = append(result, vrReclassificationCountResponse{Name: count.Name, Count: count.Count})
	}
	return result
}

func writeVRReclassificationError(response http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrLibraryNotFound):
		writeAPIError(response, request, http.StatusNotFound, "library_not_found", "The library was not found.")
	case errors.Is(err, storage.ErrJobNotFound):
		writeAPIError(response, request, http.StatusNotFound, "vr_reclassification_not_found",
			"The VR reclassification run was not found.")
	case errors.Is(err, jobservice.ErrVRReclassificationDryRunRequired):
		writeAPIError(response, request, http.StatusConflict, "vr_reclassification_dry_run_required",
			"Applying needs a succeeded dry run of this library.")
	case errors.Is(err, storage.ErrJobConflict):
		writeAPIError(response, request, http.StatusConflict, "job_conflict",
			"The VR reclassification run changed. Read it again before retrying.")
	case errors.Is(err, jobservice.ErrVRReclassificationUnavailable), errors.Is(err, jobservice.ErrServiceClosed):
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable",
			"VR reclassification is unavailable on this server.")
	case errors.Is(err, storage.ErrInvalidJob):
		writeAPIError(response, request, http.StatusBadRequest, "invalid_job_request", "The job request is not valid.")
	default:
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
			"The VR reclassification failed.")
	}
}
