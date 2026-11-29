package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

type scrubberPriorityStub struct {
	calls [][]string
}

func (stub *scrubberPriorityStub) PrioritizeSceneScrubbers(_ context.Context, libraryID string, sceneIDs []string,
	_ time.Time) (int, error) {
	stub.calls = append(stub.calls, append([]string{libraryID}, sceneIDs...))
	return len(sceneIDs), nil
}

func scrubberViewer(subject string) identityResolverStub {
	return identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: subject,
		Roles: []string{"user"}}}
}

func TestScrubberPriorityIsAViewerRequestScopedToTheLibrary(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	store := &scrubberPriorityStub{}
	path := "/api/v1/libraries/" + library.ID + "/scrubber-priority"
	anonymous := httpapi.NewTestHandler(t, httpapi.Dependencies{Libraries: database, ScrubberPriority: store})
	performJSONRequest(t, anonymous.Routes(), http.MethodPost, path,
		map[string]any{"sceneIds": []string{scene.ID}}, http.StatusUnauthorized)

	viewer := httpapi.NewTestHandler(t, httpapi.Dependencies{Libraries: database, ScrubberPriority: store,
		Identity: scrubberViewer("scrubber-viewer")}).Routes()
	upper := strings.ToUpper(scene.ID)
	answer := performJSONRequest(t, viewer, http.MethodPost, path,
		map[string]any{"sceneIds": []string{upper}}, http.StatusAccepted)
	if answer["prioritized"] != float64(1) || len(store.calls) != 1 ||
		strings.Join(store.calls[0], ",") != library.ID+","+scene.ID {
		t.Fatalf("answer %v, store calls %v", answer, store.calls)
	}
	// A library the caller cannot list reads as missing, and nothing is asked of storage.
	performJSONRequest(t, viewer, http.MethodPost,
		"/api/v1/libraries/00000000-0000-4000-8000-00000000abcd/scrubber-priority",
		map[string]any{"sceneIds": []string{scene.ID}}, http.StatusNotFound)
	tooMany := make([]string, 49)
	for index := range tooMany {
		tooMany[index] = fmt.Sprintf("00000000-0000-4000-8000-%012d", index)
	}
	for _, body := range []any{
		map[string]any{"sceneIds": []string{}},
		map[string]any{"sceneIds": tooMany},
		map[string]any{"sceneIds": []string{"not-a-scene"}},
		map[string]any{"sceneIds": []string{scene.ID}, "account": "someone"},
	} {
		performJSONRequest(t, viewer, http.MethodPost, path, body, http.StatusBadRequest)
	}
	if len(store.calls) != 1 {
		t.Fatalf("rejected requests reached storage: %v", store.calls)
	}

	unavailable := httpapi.NewTestHandler(t, httpapi.Dependencies{Libraries: database,
		Identity: scrubberViewer("scrubber-viewer")}).Routes()
	performJSONRequest(t, unavailable, http.MethodPost, path,
		map[string]any{"sceneIds": []string{scene.ID}}, http.StatusServiceUnavailable)
}

func TestScrubberPriorityIsRateLimitedPerPrincipal(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	store := &scrubberPriorityStub{}
	path := "/api/v1/libraries/" + library.ID + "/scrubber-priority"
	body := map[string]any{"sceneIds": []string{scene.ID}}
	first := httpapi.NewTestHandler(t, httpapi.Dependencies{Libraries: database, ScrubberPriority: store,
		Identity: scrubberViewer("busy-viewer")})
	for range 30 {
		performJSONRequest(t, first.Routes(), http.MethodPost, path, body, http.StatusAccepted)
	}
	limited := performJSONRequest(t, first.Routes(), http.MethodPost, path, body, http.StatusTooManyRequests)
	if limited["error"].(map[string]any)["code"] != "scrubber_priority_rate_limited" || len(store.calls) != 30 {
		t.Fatalf("limited answer %v after %d calls", limited, len(store.calls))
	}
}

func TestScrubberPriorityFollowsTheImagePolicy(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	store := &scrubberPriorityStub{}
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{Libraries: database, ClientPolicies: database,
		Audit: database, Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "policy-admin", Roles: []string{"admin"}}}})
	performJSONRequest(t, admin.Routes(), http.MethodPut, "/api/v1/client-policy/scopes/library/"+library.ID,
		map[string]any{"expectedRevision": 0, "policy": map[string]any{"imagesAllowed": false}}, http.StatusOK)
	viewer := httpapi.NewTestHandler(t, httpapi.Dependencies{Libraries: database, ClientPolicies: database,
		ScrubberPriority: store, Identity: scrubberViewer("policy-viewer")})
	denied := performJSONRequest(t, viewer.Routes(), http.MethodPost, "/api/v1/libraries/"+library.ID+"/scrubber-priority",
		map[string]any{"sceneIds": []string{scene.ID}}, http.StatusForbidden)
	if denied["error"].(map[string]any)["code"] != "images_disabled_by_policy" || len(store.calls) != 0 {
		t.Fatalf("denied answer %v, store calls %v", denied, store.calls)
	}
}
