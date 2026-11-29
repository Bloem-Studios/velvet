package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// scriptedHost is a user-data host whose provider declares every home-rails
// contract and answers each call with reply, recording the operations it was
// invoked for. It drives the real operation catalog.
type scriptedHost struct {
	mu         sync.Mutex
	operations []string
	reply      func(contract, operation string) map[string]any
}

func (*scriptedHost) Activated(context.Context) bool { return true }

func (*scriptedHost) Provider(context.Context) (userdata.Provider, error) {
	return userdata.Provider{ID: extensions.UserDataPluginID, Resources: map[string][]string{userdata.Resource: {
		userdata.ContractV1, userdata.ContractV2, userdata.ContractV3, userdata.ContractV4, userdata.ContractV5,
		userdata.ContractV6, userdata.ContractV7, userdata.ContractV8}}}, nil
}

func (host *scriptedHost) Invoke(_ context.Context, _ userdata.Provider, call userdata.Call) (userdata.Reply, error) {
	var sent struct {
		Contract  string `json:"contract"`
		Operation string `json:"operation"`
	}
	if err := json.Unmarshal(call.Payload, &sent); err != nil {
		return userdata.Reply{}, err
	}
	host.mu.Lock()
	host.operations = append(host.operations, sent.Operation)
	host.mu.Unlock()
	answer := host.reply(sent.Contract, sent.Operation)
	answer["contract"] = sent.Contract
	if _, held := answer["clearGenerations"]; !held {
		generations := map[string]int64{}
		for _, category := range userdata.CategoriesFor(sent.Contract) {
			generations[category] = 0
		}
		answer["clearGenerations"] = generations
	}
	payload, err := json.Marshal(answer)
	return userdata.Reply{OK: true, Payload: payload}, err
}

func (*scriptedHost) Persist(context.Context, userdata.Provider) error { return nil }

func (host *scriptedHost) invoked() []string {
	host.mu.Lock()
	defer host.mu.Unlock()
	return append([]string(nil), host.operations...)
}

// A put past the account's limit is the account's limit, not user data being
// unavailable: 409 clip_limit_reached (saved_search_limit_reached) naming the
// limit, with the account's generations, never 503 user_data_unavailable,
// which clients take as all of the account's user data being unavailable.
func TestAPutPastTheLimitAnswersItsLimitNotUnavailable(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	for _, example := range []struct {
		path, code, category string
		limit                int
		body                 map[string]any
	}{
		{"/api/v1/clips/clip-501", "clip_limit_reached", userdata.CategoryClips, 500,
			map[string]any{"sceneId": scene.ID, "startMs": 0, "endMs": 1000, "name": "One too many"}},
		{"/api/v1/saved-searches/search-101", "saved_search_limit_reached", userdata.CategorySavedSearches, 100,
			map[string]any{"name": "One too many", "page": "scenes"}},
	} {
		host := &scriptedHost{reply: func(string, string) map[string]any {
			return map[string]any{"status": "limit_reached", "category": example.category, "limit": example.limit}
		}}
		routes := accountCollectionsHandler(t, database, userdata.New(host), alicePrincipal, true)
		request := httptest.NewRequest(http.MethodPut, withGeneration(example.path), strings.NewReader(mustJSONBody(t, example.body)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, request)
		var body struct {
			Error struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		if response.Code != http.StatusConflict || json.Unmarshal(response.Body.Bytes(), &body) != nil ||
			body.Error.Code != example.code || body.Error.Details["limit"] != float64(example.limit) {
			t.Fatalf("%s: %d %s", example.path, response.Code, response.Body.String())
		}
		if !strings.Contains(response.Header().Get(userdata.ClearGenerationsHeader), userdata.CategoryClips+"=0") {
			t.Fatalf("%s: the refusal reports the account's generations: %q", example.path,
				response.Header().Get(userdata.ClearGenerationsHeader))
		}
	}
}

// A malformed clip never reaches the plugin and is the caller's mistake (400
// invalid_request), never 503: Core checks every bound before forwarding.
func TestAMalformedClipIsRefusedBeforeThePlugin(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	host := &scriptedHost{reply: func(string, string) map[string]any {
		return map[string]any{"item": nil}
	}}
	routes := accountCollectionsHandler(t, database, userdata.New(host), alicePrincipal, true)
	for name, body := range map[string]map[string]any{
		"a name too long":  {"sceneId": scene.ID, "startMs": 0, "endMs": 1000, "name": strings.Repeat("n", 201)},
		"no name":          {"sceneId": scene.ID, "startMs": 0, "endMs": 1000, "name": "  "},
		"an empty range":   {"sceneId": scene.ID, "startMs": 1000, "endMs": 1000, "name": "n"},
		"a reversed range": {"sceneId": scene.ID, "startMs": 2000, "endMs": 1000, "name": "n"},
		"past the bound":   {"sceneId": scene.ID, "startMs": 0, "endMs": 1_000_000_001, "name": "n"},
		"a negative start": {"sceneId": scene.ID, "startMs": -1, "endMs": 1000, "name": "n"},
	} {
		if answer := performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/clips/clip-1"), body,
			http.StatusBadRequest); apiErrorCode(answer) != "invalid_request" {
			t.Fatalf("%s: %#v", name, answer)
		}
	}
	if invoked := host.invoked(); len(invoked) != 0 {
		t.Fatalf("a malformed clip reached the plugin: %v", invoked)
	}
}

func mustJSONBody(t *testing.T, body any) string {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
