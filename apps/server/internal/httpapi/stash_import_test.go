package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/stashimport"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type stashHTTPRoundTripFunc func(*http.Request) (*http.Response, error)

func (function stashHTTPRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}

func TestStashImportPublicSeamRequiresAdminAndReturnsVersionedDryRun(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Stash import HTTP"})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	body, _ := json.Marshal(map[string]any{"deploymentKey": "old-home", "archiveBase64": base64.StdEncoding.EncodeToString(stashHTTPArchive(t)),
		"sourceRemap": map[string]string{}, "pathRemap": map[string]string{}})

	for _, fixture := range []struct {
		role string
		want int
	}{{"user", http.StatusForbidden}, {"admin", http.StatusOK}} {
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
			Audit:        database,
			StashImports: stashimport.NewService(database),
			Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
				Subject: "stash-" + fixture.role, Roles: []string{fixture.role}}},
		})
		request := httptest.NewRequest(http.MethodPost, "/api/v1/libraries/"+library.ID+"/stash-imports/plan", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Velvet-API-Version", "v1")
		response := httptest.NewRecorder()
		handler.Routes().ServeHTTP(response, request)
		if response.Code != fixture.want {
			t.Fatalf("%s plan status = %d, body=%s", fixture.role, response.Code, response.Body.String())
		}
		if fixture.want == http.StatusOK && response.Header().Get("Velvet-API-Version") != "v1" {
			t.Fatalf("version header = %q", response.Header().Get("Velvet-API-Version"))
		}
	}
}

func TestStashConnectionPublicSeamRequiresAdminAndForwardsTheCredentialOnlyToStash(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Stash connection HTTP"})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	client := &http.Client{Transport: stashHTTPRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		if request.Method != http.MethodPost || request.Header.Get("ApiKey") != "secret" {
			t.Fatalf("unexpected upstream request: method=%s credential=%q", request.Method, request.Header.Get("ApiKey"))
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"data":{"version":{"version":"v0.31.1"},"configuration":{"general":{"stashes":[{"path":"/old/media"}]}}}}`)), Request: request}, nil
	})}
	body := []byte(`{"endpoint":"http://stash.local/graphql","apiKey":"secret"}`)

	for _, fixture := range []struct {
		role string
		want int
	}{{"user", http.StatusForbidden}, {"admin", http.StatusOK}} {
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
			Audit:        database,
			StashImports: stashimport.NewServiceWithHTTPClient(database, client),
			Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
				Subject: "stash-connection-" + fixture.role, Roles: []string{fixture.role}}},
		})
		request := httptest.NewRequest(http.MethodPost, "/api/v1/libraries/"+library.ID+"/stash-imports/connection/test", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Velvet-API-Version", "v1")
		response := httptest.NewRecorder()
		handler.Routes().ServeHTTP(response, request)
		if response.Code != fixture.want {
			t.Fatalf("%s connection status = %d, body=%s", fixture.role, response.Code, response.Body.String())
		}
		if fixture.want == http.StatusOK && strings.Contains(response.Body.String(), "secret") {
			t.Fatalf("connection response exposed credential: %s", response.Body.String())
		}
	}
}

func stashHTTPArchive(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entries := map[string]any{
		"velvet-manifest.json": map[string]any{"stashVersion": "v0.31.1", "localIds": map[string]string{"scenes/missing.json": "1"}},
		"scenes/missing.json":  map[string]any{"title": "Missing", "files": []string{"/old/missing.mp4"}},
	}
	for name, value := range entries {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create archive entry: %v", err)
		}
		encoded, _ := json.Marshal(value)
		if _, err := entry.Write(encoded); err != nil {
			t.Fatalf("write archive entry: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close archive: %v", err)
	}
	return buffer.Bytes()
}
