package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// PlaybackDeliveryReporter reads the direct/transcode share of recent
// playback plans and manages the remembered direct-play failures.
type PlaybackDeliveryReporter interface {
	SummarizePlaybackPlans(context.Context, time.Time, int) (storage.PlaybackDeliverySummary, error)
	CountDirectPlayFailures(context.Context, time.Time) (int64, error)
	ClearDirectPlayFailureScope(context.Context, storage.DirectPlayFailureScope,
		storage.RecordAuthorizationAuditEventParams) (int64, error)
}

// The database is the reporter the handler finds by assertion; a signature
// drift must fail the build.
var _ PlaybackDeliveryReporter = (*storage.Database)(nil)

type playbackDeliveryCountsResponse struct {
	Total          int64 `json:"total"`
	Direct         int64 `json:"direct"`
	Remux          int64 `json:"remux"`
	AudioOnly      int64 `json:"audioOnly"`
	VideoTranscode int64 `json:"videoTranscode"`
}

type playbackDeliveryReasonResponse struct {
	Code  string `json:"code"`
	Count int64  `json:"count"`
}

type playbackDeliveryWindowResponse struct {
	Window              string                           `json:"window"`
	All                 playbackDeliveryCountsResponse   `json:"all"`
	Immersive           playbackDeliveryCountsResponse   `json:"immersive"`
	DirectPlayFallbacks int64                            `json:"directPlayFallbacks"`
	TopReasons          []playbackDeliveryReasonResponse `json:"topReasons"`
}

type playbackDeliverySummaryResponse struct {
	GeneratedAt                  string                           `json:"generatedAt"`
	Windows                      []playbackDeliveryWindowResponse `json:"windows"`
	RememberedDirectPlayFailures int64                            `json:"rememberedDirectPlayFailures"`
}

func (handler *Handler) playbackDeliveryReporter() (PlaybackDeliveryReporter, bool) {
	reporter, ok := handler.playbackSessions.(PlaybackDeliveryReporter)
	return reporter, ok && reporter != nil
}

func toPlaybackDeliveryCounts(counts storage.PlaybackDeliveryCounts) playbackDeliveryCountsResponse {
	return playbackDeliveryCountsResponse{Total: counts.Total, Direct: counts.Direct, Remux: counts.Remux,
		AudioOnly: counts.AudioOnly, VideoTranscode: counts.VideoTranscode}
}

// getPlaybackDeliverySummary shows administrators how plays were delivered in
// the last 24 hours and 7 days, and why plans were not direct.
func (handler *Handler) getPlaybackDeliverySummary(response http.ResponseWriter, request *http.Request) {
	reporter, ok := handler.playbackDeliveryReporter()
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "playback_unavailable", "Playback delivery statistics are unavailable.")
		return
	}
	now := time.Now().UTC()
	result := playbackDeliverySummaryResponse{GeneratedAt: now.Format(time.RFC3339),
		Windows: make([]playbackDeliveryWindowResponse, 0, 2)}
	for _, window := range []struct {
		name     string
		duration time.Duration
	}{{"24h", 24 * time.Hour}, {"7d", 7 * 24 * time.Hour}} {
		summary, err := reporter.SummarizePlaybackPlans(request.Context(), now.Add(-window.duration), 10)
		if err != nil {
			writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Playback delivery statistics could not be read.")
			return
		}
		reasons := make([]playbackDeliveryReasonResponse, 0, len(summary.TopReasons))
		for _, reason := range summary.TopReasons {
			reasons = append(reasons, playbackDeliveryReasonResponse{Code: reason.Code, Count: reason.Count})
		}
		result.Windows = append(result.Windows, playbackDeliveryWindowResponse{Window: window.name,
			All: toPlaybackDeliveryCounts(summary.All), Immersive: toPlaybackDeliveryCounts(summary.Immersive),
			DirectPlayFallbacks: summary.DirectPlayFallbacks, TopReasons: reasons})
	}
	remembered, err := reporter.CountDirectPlayFailures(request.Context(), now)
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Playback delivery statistics could not be read.")
		return
	}
	result.RememberedDirectPlayFailures = remembered
	response.Header().Set("Cache-Control", "private, no-store")
	writeJSON(response, http.StatusOK, result)
}

// clearDirectPlayFailures forgets remembered failures, so the next plays try
// direct again: every device's and every hardware encoder's, or with
// ?scope=clients or ?scope=encoders only one of them.
func (handler *Handler) clearDirectPlayFailures(response http.ResponseWriter, request *http.Request) {
	principal, authorized := handler.requireAuthorization(response, request, CommandAdmin)
	if !authorized {
		return
	}
	scope := storage.DirectPlayFailuresAll
	switch value := request.URL.Query().Get("scope"); value {
	case "", "all":
	case "clients", "encoders":
		scope = storage.DirectPlayFailureScope(value)
	default:
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"scope must be all, clients or encoders.")
		return
	}
	reporter, ok := handler.playbackDeliveryReporter()
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "playback_unavailable", "Playback delivery statistics are unavailable.")
		return
	}
	// The delete and its audit event commit together.
	cleared, err := reporter.ClearDirectPlayFailureScope(request.Context(), scope,
		authorizationAuditParams(request, principal, "playback.direct_play_failures.clear", "succeeded", ""))
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Remembered direct-play failures could not be cleared.")
		return
	}
	response.Header().Set("Cache-Control", "private, no-store")
	writeJSON(response, http.StatusOK, map[string]int64{"cleared": cleared})
}
