package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	slowRequestThreshold     = 10 * time.Second
	slowRequestLogInterval   = 10 * time.Second
	slowRequestSampleTimeout = 750 * time.Millisecond
)

type requestWaitSampler interface {
	SampleRequestWaits(context.Context, *storage.RequestQueries) ([]storage.RequestWait, error)
}

type slowRequestDiagnostic struct {
	nextSample atomic.Int64
	nextLog    atomic.Int64
}

type slowRequestSample struct {
	waits  []storage.RequestWait
	status string
}

func takeSlowRequestSlot(slot *atomic.Int64) bool {
	now := time.Now().UnixNano()
	next := slot.Load()
	return now >= next && slot.CompareAndSwap(next, now+int64(slowRequestLogInterval))
}

func (diagnostic *slowRequestDiagnostic) track(request *http.Request, route string, started time.Time,
	threshold time.Duration, sampler requestWaitSampler) (*http.Request, func()) {
	ctx, queries := storage.TrackRequestQueries(request.Context())
	result := make(chan slowRequestSample, 1)
	sample := func() {
		if !takeSlowRequestSlot(&diagnostic.nextSample) {
			close(result)
			return
		}
		if sampler == nil {
			result <- slowRequestSample{status: "unavailable"}
			return
		}
		// Use a separate pool and deadline. The request may complete or be
		// cancelled while PostgreSQL is producing this snapshot.
		sampleCtx, cancel := context.WithTimeout(context.Background(), slowRequestSampleTimeout)
		defer cancel()
		waits, err := sampler.SampleRequestWaits(sampleCtx, queries)
		if err != nil {
			result <- slowRequestSample{status: "unavailable"}
			return
		}
		status := "sampled"
		if len(waits) == 0 {
			status = "no_active_query"
		}
		result <- slowRequestSample{waits: waits, status: status}
	}
	timer := time.AfterFunc(max(0, threshold-time.Since(started)), sample)
	return request.WithContext(ctx), func() {
		elapsed := time.Since(started)
		if timer.Stop() {
			if elapsed <= threshold {
				return
			}
			go sample()
		}
		if elapsed > threshold {
			go func() {
				if snapshot, ok := <-result; ok && takeSlowRequestSlot(&diagnostic.nextLog) {
					slog.Warn("slow API request", "route", route, "duration_ms", elapsed.Milliseconds(),
						"db_sample", snapshot.status, "db_waits", snapshot.waits)
				}
			}()
		}
	}
}

func (handler *Handler) trackSlowAPIRequest(request *http.Request, entry route, started time.Time) (*http.Request, func()) {
	path := entry.path
	if !strings.HasPrefix(path, "/api/") && path != "/graphql" {
		// Requests without a registered operation use a fixed template.
		switch {
		case strings.HasPrefix(request.URL.Path, "/api/"):
			path = "/api/{unmatched}"
		case request.URL.Path == "/graphql" || strings.HasPrefix(request.URL.Path, "/graphql/"):
			path = "/graphql"
		default:
			return request, func() {}
		}
	}
	sampler, _ := handler.jobRecords.(requestWaitSampler)
	return handler.slowRequests.track(request, path, started, slowRequestThreshold, sampler)
}
