package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// benchmarkRouteRequests is a representative mix of browse, playback,
// mutation, administrative, public, and unknown requests.
var benchmarkRouteRequests = []struct {
	method, target string
	command        Command
	protected      bool
}{
	{http.MethodGet, "/api/v1/libraries/00000000-0000-4000-8000-000000000001/scenes?limit=60", CommandReadCatalog, true},
	{http.MethodGet, "/api/v1/scenes/2f3c1d7e-1111-4222-8333-444455556666", CommandReadCatalog, true},
	{http.MethodGet, "/api/v1/libraries/00000000-0000-4000-8000-000000000001/search?q=beach", CommandReadCatalog, true},
	{http.MethodGet, "/api/v1/libraries/00000000-0000-4000-8000-000000000001/entity-directory?kind=performer", CommandReadCatalog, true},
	{http.MethodPost, "/api/v1/scenes/2f3c1d7e-1111-4222-8333-444455556666/playback-plans", CommandReadCatalog, true},
	{http.MethodGet, "/api/v1/playback-sessions/opaque/resources/segment-7", CommandReadCatalog, true},
	{http.MethodPost, "/api/v1/performance/journey-timings", CommandReadCatalog, true},
	{http.MethodPatch, "/api/v1/scenes/2f3c1d7e-1111-4222-8333-444455556666", CommandWriteCatalog, true},
	{http.MethodGet, "/api/v1/scenes/2f3c1d7e-1111-4222-8333-444455556666/renditions/r1/original", CommandDownloadOriginal, true},
	{http.MethodPost, "/api/v1/libraries/00000000-0000-4000-8000-000000000001/scans", CommandAdmin, true},
	{http.MethodGet, "/api/v1/audit/events", CommandAdmin, true},
	{http.MethodGet, "/api/v1/performance/journey-timings/summary", CommandAdmin, true},
	{http.MethodGet, "/api/v1/system/info", "", false},
	{http.MethodGet, "/api/v1/does-not-exist", "", false},
}

// BenchmarkAuthorizationRouteClassification measures pattern matching plus
// central command classification for one pass over the representative set.
func BenchmarkAuthorizationRouteClassification(b *testing.B) {
	handler := NewTestHandler(b, Dependencies{})
	routing := handler.newRouting()
	requests := make([]*http.Request, len(benchmarkRouteRequests))
	for index, item := range benchmarkRouteRequests {
		requests[index] = httptest.NewRequest(item.method, item.target, nil)
		entry, _ := routing.match(requests[index])
		command, protected := entry.access.command()
		if command != item.command || protected != item.protected {
			b.Fatalf("%s %s classified as %q/%v, want %q/%v", item.method, item.target, command, protected,
				item.command, item.protected)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for _, request := range requests {
			entry, _ := routing.match(request)
			_, _ = entry.access.command()
		}
	}
}
