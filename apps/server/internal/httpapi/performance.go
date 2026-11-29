package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/playback"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	maxJourneyTimingBody    = 16 << 10
	maxJourneyTimingSamples = 50
	maxJourneyTimingMS      = 600_000
	maxJourneyBuildLength   = 64
	// Per-principal admission for journey uploads: 60 requests per minute.
	journeyRateBurst      = 60
	journeyRateRefill     = time.Minute
	maxJourneyRateClients = 10_000
)

var journeyNames = map[string]struct{}{
	"app_ready": {}, "browse_page": {}, "search_results": {}, "scene_open": {},
	"play_first_frame": {}, "native_cold_start": {}, "xr_browse_to_play": {},
}

var journeyPlatforms = map[string]struct{}{
	"web": {}, "ios": {}, "ipados": {}, "tvos": {}, "visionos": {}, "macos": {},
	"android": {}, "androidtv": {}, "androidxr": {}, "quest": {},
}

var journeySummaryWindows = map[string]time.Duration{
	"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour,
}

// PerformanceJourneyStore persists numbers-only journey timing samples.
type PerformanceJourneyStore interface {
	RecordJourneyTimingSamples(context.Context, []storage.JourneyTimingSample, time.Time) error
	SummarizeJourneyTimings(context.Context, time.Time) ([]storage.JourneyTimingGroup, error)
}

// PlaybackStartupReporter receives first-segment-served marks and exposes the
// bounded in-memory startup stage window.
type PlaybackStartupReporter interface {
	FirstSegmentServed(sessionID string)
	Summary() playback.StartupSummary
}

// PlaybackDemandReporter learns which HLS segment each viewer fetched
// (playback.DemandTracker).
type PlaybackDemandReporter interface {
	SegmentRequested(sessionID string, sequence int)
	PlaylistRequested(sessionID string)
}

type performanceState struct {
	journeys        PerformanceJourneyStore
	journeysEnabled bool
	journeyLimiter  *principalRateLimiter
	playbackStartup PlaybackStartupReporter
	playbackDemand  PlaybackDemandReporter
	pprofEnabled    bool
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(response, request)
	})
}

func (handler *Handler) recordJourneyTimings(response http.ResponseWriter, request *http.Request) {
	if !handler.performance.journeysEnabled {
		writeAPIError(response, request, http.StatusNotFound, "performance_journeys_disabled",
			"Journey timing collection is disabled on this server.")
		return
	}
	principal, authorized := handler.requireAuthorization(response, request, CommandReadCatalog)
	if !authorized {
		return
	}
	if allowed, retryAfter := handler.performance.journeyLimiter.allow(PrincipalAdmissionKey(principal),
		time.Now()); !allowed {
		response.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
		writeAPIError(response, request, http.StatusTooManyRequests, "performance_rate_limited",
			"Too many journey timing uploads; retry later.")
		return
	}
	samples, err := decodeJourneyTimingSamples(http.MaxBytesReader(response, request.Body, maxJourneyTimingBody))
	if err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The journey timing payload is invalid.")
		return
	}
	if err := handler.performance.journeys.RecordJourneyTimingSamples(request.Context(), samples, time.Now()); err != nil {
		if errors.Is(err, storage.ErrInvalidJourneyTiming) {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The journey timing payload is invalid.")
			return
		}
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Journey timings could not be recorded.")
		return
	}
	response.WriteHeader(http.StatusAccepted)
}

type journeyTimingGroupResponse struct {
	Journey     string   `json:"journey"`
	Platform    string   `json:"platform"`
	Count       int      `json:"count"`
	P50MS       *float64 `json:"p50Ms"`
	P75MS       *float64 `json:"p75Ms"`
	P95MS       *float64 `json:"p95Ms"`
	ServerP75MS *float64 `json:"serverP75Ms,omitempty"`
}

func (handler *Handler) getJourneyTimingSummary(response http.ResponseWriter, request *http.Request) {
	if !handler.performance.journeysEnabled {
		writeAPIError(response, request, http.StatusNotFound, "performance_journeys_disabled",
			"Journey timing collection is disabled on this server.")
		return
	}
	window := request.URL.Query().Get("window")
	if window == "" {
		window = "24h"
	}
	span, ok := journeySummaryWindows[window]
	if !ok {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "window must be 24h, 7d, or 30d.")
		return
	}
	generatedAt := time.Now().UTC()
	groups, err := handler.performance.journeys.SummarizeJourneyTimings(request.Context(), generatedAt.Add(-span))
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Journey timings could not be summarized.")
		return
	}
	journeys := make([]journeyTimingGroupResponse, 0, len(groups))
	for _, group := range groups {
		journeys = append(journeys, journeyTimingGroupResponse{Journey: group.Journey, Platform: group.Platform,
			Count: group.Count, P50MS: group.P50MS, P75MS: group.P75MS, P95MS: group.P95MS, ServerP75MS: group.ServerP75MS})
	}
	response.Header().Set("Cache-Control", "private, no-store")
	writeJSON(response, http.StatusOK, struct {
		Window      string                       `json:"window"`
		GeneratedAt string                       `json:"generatedAt"`
		Journeys    []journeyTimingGroupResponse `json:"journeys"`
	}{Window: window, GeneratedAt: generatedAt.Format(time.RFC3339), Journeys: journeys})
}

type playbackStartupStageResponse struct {
	Stage string   `json:"stage"`
	Count int      `json:"count"`
	P50MS *float64 `json:"p50Ms"`
	P75MS *float64 `json:"p75Ms"`
	P95MS *float64 `json:"p95Ms"`
}

func (handler *Handler) getPlaybackStartupSummary(response http.ResponseWriter, request *http.Request) {
	summary := handler.performance.playbackStartup.Summary()
	stages := make([]playbackStartupStageResponse, 0, len(summary.Stages))
	for _, stage := range summary.Stages {
		stages = append(stages, playbackStartupStageResponse{Stage: stage.Stage, Count: stage.Count,
			P50MS: stage.P50MS, P75MS: stage.P75MS, P95MS: stage.P95MS})
	}
	response.Header().Set("Cache-Control", "private, no-store")
	writeJSON(response, http.StatusOK, struct {
		GeneratedAt string                         `json:"generatedAt"`
		Capacity    int                            `json:"capacity"`
		SampleCount int                            `json:"sampleCount"`
		Stages      []playbackStartupStageResponse `json:"stages"`
	}{GeneratedAt: time.Now().UTC().Format(time.RFC3339), Capacity: summary.Capacity,
		SampleCount: summary.SampleCount, Stages: stages})
}

var errInvalidJourneyPayload = errors.New("invalid journey timing payload")

// decodeJourneyTimingSamples enforces the exact contract: case-sensitive keys,
// no additional properties at any level, typed non-null values, and one JSON
// document. encoding/json struct decoding folds key case, so objects are read
// as raw maps first.
func decodeJourneyTimingSamples(body io.Reader) ([]storage.JourneyTimingSample, error) {
	payload, err := io.ReadAll(body)
	if err != nil {
		return nil, errInvalidJourneyPayload
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	var envelope map[string]json.RawMessage
	if err := decoder.Decode(&envelope); err != nil || envelope == nil {
		return nil, errInvalidJourneyPayload
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errInvalidJourneyPayload
	}
	rawSamples, ok := envelope["samples"]
	if !ok || len(envelope) != 1 {
		return nil, errInvalidJourneyPayload
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(rawSamples, &items); err != nil || len(items) < 1 || len(items) > maxJourneyTimingSamples {
		return nil, errInvalidJourneyPayload
	}
	samples := make([]storage.JourneyTimingSample, 0, len(items))
	for _, item := range items {
		sample, err := decodeJourneyTimingSample(item)
		if err != nil {
			return nil, err
		}
		samples = append(samples, sample)
	}
	return samples, nil
}

func decodeJourneyTimingSample(item map[string]json.RawMessage) (storage.JourneyTimingSample, error) {
	if item == nil {
		return storage.JourneyTimingSample{}, errInvalidJourneyPayload
	}
	for key := range item {
		switch key {
		case "journey", "platform", "build", "durationMs", "serverMs":
		default:
			return storage.JourneyTimingSample{}, errInvalidJourneyPayload
		}
	}
	var sample storage.JourneyTimingSample
	var ok bool
	if sample.Journey, ok = journeyString(item["journey"]); !ok {
		return sample, errInvalidJourneyPayload
	}
	if _, known := journeyNames[sample.Journey]; !known {
		return sample, errInvalidJourneyPayload
	}
	if sample.Platform, ok = journeyString(item["platform"]); !ok {
		return sample, errInvalidJourneyPayload
	}
	if _, known := journeyPlatforms[sample.Platform]; !known {
		return sample, errInvalidJourneyPayload
	}
	if sample.Build, ok = journeyString(item["build"]); !ok || !validJourneyBuild(sample.Build) {
		return sample, errInvalidJourneyPayload
	}
	if sample.DurationMS, ok = journeyMilliseconds(item["durationMs"]); !ok {
		return sample, errInvalidJourneyPayload
	}
	if raw, present := item["serverMs"]; present {
		serverMS, ok := journeyMilliseconds(raw)
		if !ok {
			return sample, errInvalidJourneyPayload
		}
		sample.ServerMS = &serverMS
	}
	return sample, nil
}

func journeyString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func journeyMilliseconds(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 || !(raw[0] == '-' || raw[0] >= '0' && raw[0] <= '9') {
		return 0, false
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil || value < 0 || value > maxJourneyTimingMS {
		return 0, false
	}
	return value, true
}

func validJourneyBuild(value string) bool {
	if value == "" || len(value) > maxJourneyBuildLength {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '.' || character == '_' || character == '+' || character == '-') {
			return false
		}
	}
	return true
}

// principalRateLimiter is a bounded token bucket keyed by authenticated
// principal. Keys live only in memory and are never logged or persisted.
type principalRateLimiter struct {
	mu      sync.Mutex
	burst   float64
	refill  time.Duration
	maximum int
	clients map[string]principalRateBucket
}

type principalRateBucket struct {
	tokens     float64
	lastRefill time.Time
}

func newPrincipalRateLimiter(burst int, refill time.Duration, maximum int) *principalRateLimiter {
	return &principalRateLimiter{burst: float64(burst), refill: refill, maximum: maximum,
		clients: make(map[string]principalRateBucket)}
}

// allow spends one token, refilling burst tokens per refill period. When it
// refuses, it reports how long until one token is available.
func (limiter *principalRateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	if limiter == nil {
		return true, 0
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	bucket, exists := limiter.clients[key]
	if !exists {
		if len(limiter.clients) >= limiter.maximum {
			limiter.evict(now)
		}
		bucket = principalRateBucket{tokens: limiter.burst, lastRefill: now}
	}
	if elapsed := now.Sub(bucket.lastRefill); elapsed > 0 {
		bucket.tokens = min(limiter.burst, bucket.tokens+limiter.burst*float64(elapsed)/float64(limiter.refill))
		bucket.lastRefill = now
	}
	if bucket.tokens < 1 {
		limiter.clients[key] = bucket
		perToken := time.Duration(float64(limiter.refill) / limiter.burst)
		return false, time.Duration((1 - bucket.tokens) * float64(perToken))
	}
	bucket.tokens--
	limiter.clients[key] = bucket
	return true, 0
}

// refund returns one token an earlier allow spent for key, never above the
// burst. A bucket evicted meanwhile is already full, so there is nothing to
// return.
func (limiter *principalRateLimiter) refund(key string) {
	if limiter == nil {
		return
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if bucket, exists := limiter.clients[key]; exists {
		bucket.tokens = min(limiter.burst, bucket.tokens+1)
		limiter.clients[key] = bucket
	}
}

// evict drops fully refilled buckets first (they carry no state), then the
// least recently refilled bucket if the table is still full.
func (limiter *principalRateLimiter) evict(now time.Time) {
	var oldestKey string
	var oldest time.Time
	for key, bucket := range limiter.clients {
		if now.Sub(bucket.lastRefill) >= limiter.refill {
			delete(limiter.clients, key)
			continue
		}
		if oldestKey == "" || bucket.lastRefill.Before(oldest) {
			oldestKey, oldest = key, bucket.lastRefill
		}
	}
	if len(limiter.clients) >= limiter.maximum && oldestKey != "" {
		delete(limiter.clients, oldestKey)
	}
}
