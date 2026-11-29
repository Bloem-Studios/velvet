package metadata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestProviderSearchReusesTheCachedResponse(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = writer.Write([]byte(`{"data":{"searchScene":[]}}`))
	}))
	t.Cleanup(upstream.Close)
	service := New(nil, Config{HTTPClient: upstream.Client(), ResponseCache: newMemoryResponseCache(), CacheTTL: time.Hour})
	outbound := adapterRequest{method: http.MethodPost, url: upstream.URL, headers: make(http.Header),
		body: []byte(`{"operationName":"SearchScene","query":"query SearchScene($term: String!) { searchScene(term: $term) { id } }","variables":{"term":"Example"}}`)}
	provider := storage.MetadataProvider{ID: "provider-1", MaxResultBytes: 1 << 20}
	first, err := service.request(context.Background(), provider, outbound)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.request(context.Background(), provider, outbound)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || string(first) != string(second) || string(second) != `{"data":{"searchScene":[]}}` {
		t.Fatalf("cached search was not reused: calls=%d first=%s second=%s", calls.Load(), first, second)
	}
}

func TestProviderFailureIsNotCached(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writer.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(upstream.Close)
	service := New(nil, Config{HTTPClient: upstream.Client(), ResponseCache: newMemoryResponseCache(), CacheTTL: time.Hour})
	outbound := adapterRequest{method: http.MethodPost, url: upstream.URL, headers: make(http.Header),
		body: []byte(`{"operationName":"FindScene","query":"query FindScene { findScene { id } }","variables":{}}`)}
	provider := storage.MetadataProvider{ID: "provider-1", MaxResultBytes: 1 << 20}
	if _, err := service.request(context.Background(), provider, outbound); err == nil {
		t.Fatal("upstream failure was accepted")
	}
	if _, err := service.request(context.Background(), provider, outbound); err == nil {
		t.Fatal("repeated upstream failure was accepted")
	}
	if calls.Load() != 2 {
		t.Fatalf("failed lookup was cached: calls=%d", calls.Load())
	}
}
