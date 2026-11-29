package stashimport

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConnectedCatalogPaginationSupportsLargeStashLibrariesWithBoundedPages(t *testing.T) {
	const total = 100_001
	var requests atomic.Int64
	client := stashGraphQLClient{endpoint: "http://stash.local/graphql", apiKey: "secret",
		client: &http.Client{Transport: roundTripFuncInternal(func(request *http.Request) (*http.Response, error) {
			requests.Add(1)
			var body struct {
				Variables struct {
					Page    int `json:"page"`
					PerPage int `json:"perPage"`
				} `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			if body.Variables.PerPage != 500 {
				t.Fatalf("perPage = %d, want bounded 500-record pages", body.Variables.PerPage)
			}
			start := (body.Variables.Page - 1) * body.Variables.PerPage
			remaining := total - start
			if remaining < 0 {
				remaining = 0
			}
			if remaining > body.Variables.PerPage {
				remaining = body.Variables.PerPage
			}
			items := make([]string, remaining)
			for index := range items {
				items[index] = fmt.Sprintf(`{"id":"%d"}`, start+index+1)
			}
			payload := fmt.Sprintf(`{"data":{"findScenes":{"count":%d,"scenes":[%s]}}}`,
				total, strings.Join(items, ","))
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(payload)), Request: request}, nil
		})}}

	items, err := fetchPaged[struct {
		ID string `json:"id"`
	}](context.Background(), client, "VelvetStashScenes", "query", "findScenes", "scenes")
	if err != nil {
		t.Fatalf("fetch large catalog: %v", err)
	}
	if len(items) != total || requests.Load() != 201 {
		t.Fatalf("items=%d requests=%d, want %d items in 201 bounded pages", len(items), requests.Load(), total)
	}
}

func TestConnectedCatalogRejectsOperationWidePageBytes(t *testing.T) {
	// Each response is below the existing 16 MiB page cap. Together they exceed
	// the connected import's retained snapshot budget.
	const total = 4_001
	large := strings.Repeat("x", 15<<20)
	fullItems := `{"id":"first","details":"` + large + `"},` +
		strings.Repeat(`{"id":"small"},`, 498) + `{"id":"last"}`
	full := fmt.Sprintf(`{"data":{"findScenes":{"count":%d,"scenes":[%s]}}}`, total, fullItems)
	last := fmt.Sprintf(`{"data":{"findScenes":{"count":%d,"scenes":[{"id":"last","details":"%s"}]}}}`, total, large)
	client := stashGraphQLClient{endpoint: "http://stash.local/graphql", apiKey: "secret",
		client: &http.Client{Transport: roundTripFuncInternal(func(request *http.Request) (*http.Response, error) {
			var body struct {
				Variables struct {
					Page int `json:"page"`
				} `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				return nil, err
			}
			payload := full
			if body.Variables.Page == 9 {
				payload = last
			}
			return &http.Response{StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(payload)), Request: request}, nil
		})}}
	_, err := fetchPaged[struct {
		ID      string `json:"id"`
		Details string `json:"details"`
	}](context.Background(), client, "VelvetStashScenes", "query", "findScenes", "scenes")
	if err == nil || !strings.Contains(err.Error(), "operation byte budget") {
		t.Fatalf("connected import accepted more than its operation byte budget: %v", err)
	}
}

func TestConnectedCatalogPaginationFetchesIndependentPagesWithBoundedConcurrency(t *testing.T) {
	const total = 1_500
	var inFlight atomic.Int64
	var maxInFlight atomic.Int64
	pagesStarted := make(chan struct{})
	var pagesStartedOnce sync.Once
	client := stashGraphQLClient{endpoint: "http://stash.local/graphql", apiKey: "secret",
		client: &http.Client{Transport: roundTripFuncInternal(func(request *http.Request) (*http.Response, error) {
			var body struct {
				Variables struct {
					Page    int `json:"page"`
					PerPage int `json:"perPage"`
				} `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			current := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				maximum := maxInFlight.Load()
				if current <= maximum || maxInFlight.CompareAndSwap(maximum, current) {
					break
				}
			}
			if body.Variables.Page > 1 {
				if current >= 2 {
					pagesStartedOnce.Do(func() { close(pagesStarted) })
				}
				select {
				case <-pagesStarted:
				case <-request.Context().Done():
					return nil, request.Context().Err()
				}
			}
			start := (body.Variables.Page - 1) * body.Variables.PerPage
			items := make([]string, body.Variables.PerPage)
			for index := range items {
				items[index] = fmt.Sprintf(`{"id":"%d"}`, start+index+1)
			}
			payload := fmt.Sprintf(`{"data":{"findScenes":{"count":%d,"scenes":[%s]}}}`,
				total, strings.Join(items, ","))
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(payload)), Request: request}, nil
		})}}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	items, err := fetchPaged[struct {
		ID string `json:"id"`
	}](ctx, client, "VelvetStashScenes", "query", "findScenes", "scenes")
	if err != nil {
		t.Fatalf("fetch pages concurrently: %v", err)
	}
	if len(items) != total {
		t.Fatalf("items=%d, want %d", len(items), total)
	}
	if maximum := maxInFlight.Load(); maximum < 2 || maximum > 4 {
		t.Fatalf("maximum concurrent requests=%d, want between 2 and 4", maximum)
	}
}

type roundTripFuncInternal func(*http.Request) (*http.Response, error)

func (function roundTripFuncInternal) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}
