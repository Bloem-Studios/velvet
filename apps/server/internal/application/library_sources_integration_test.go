package application_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/application"
	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

const testAdminDeviceToken = "0123456789abcdef0123456789abcdef"

type adminIdentityResolver struct{}

func (adminIdentityResolver) ResolveIdentity(*http.Request) (httpapi.Principal, error) {
	return httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "test-admin",
		Roles: []string{"admin"}}, nil
}

func newAuthenticatedRequest(method, target string, body io.Reader) *http.Request {
	request := httptest.NewRequest(method, target, body)
	request.Header.Set("Authorization", "Bearer "+testAdminDeviceToken)
	return request
}

func TestLibrarySourcesCreateAndListAPI(t *testing.T) {
	app := newTestApplication(t)

	create := httptest.NewRecorder()
	app.Handler().ServeHTTP(create, newAuthenticatedRequest(http.MethodPost, "/api/v1/library-sources", strings.NewReader(`{
		"name":"Main Library","kind":"filesystem","locator":"/media/main","enabled":true
	}`)))
	if create.Code != http.StatusCreated {
		t.Fatalf("expected create status %d, got %d: %s", http.StatusCreated, create.Code, create.Body.String())
	}
	var created struct {
		ID        string    `json:"id"`
		CreatedAt time.Time `json:"createdAt"`
	}
	if err := json.NewDecoder(create.Body).Decode(&created); err != nil {
		t.Fatalf("decode created source: %v", err)
	}
	if created.ID == "" || created.CreatedAt.Location() != time.UTC {
		t.Fatalf("expected opaque ID and UTC timestamp, got %#v", created)
	}

	list := httptest.NewRecorder()
	app.Handler().ServeHTTP(list, newAuthenticatedRequest(http.MethodGet, "/api/v1/library-sources", nil))
	if list.Code != http.StatusOK {
		t.Fatalf("expected list status %d, got %d: %s", http.StatusOK, list.Code, list.Body.String())
	}
	var listed struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		NextCursor *string `json:"nextCursor"`
	}
	if err := json.NewDecoder(list.Body).Decode(&listed); err != nil {
		t.Fatalf("decode source list: %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != created.ID || listed.NextCursor != nil {
		t.Fatalf("unexpected cursor-ready list: %#v", listed)
	}
}

func TestLibrarySourcesAPIReturnsSafeValidationAndConflictErrors(t *testing.T) {
	app := newTestApplication(t)

	invalid := httptest.NewRecorder()
	app.Handler().ServeHTTP(invalid, newAuthenticatedRequest(http.MethodPost, "/api/v1/library-sources", strings.NewReader(`{"name":"","kind":"filesystem","locator":"/media/main"}`)))
	assertAPIError(t, invalid, http.StatusBadRequest, "invalid_request")

	body := `{"name":"Main Library","kind":"filesystem","locator":"/media/main","enabled":true}`
	first := httptest.NewRecorder()
	app.Handler().ServeHTTP(first, newAuthenticatedRequest(http.MethodPost, "/api/v1/library-sources", strings.NewReader(body)))
	duplicate := httptest.NewRecorder()
	app.Handler().ServeHTTP(duplicate, newAuthenticatedRequest(http.MethodPost, "/api/v1/library-sources", strings.NewReader(body)))
	assertAPIError(t, duplicate, http.StatusConflict, "library_source_conflict")
}

func TestLibrarySourceGetPatchDisableAndDeleteAPI(t *testing.T) {
	app := newTestApplication(t)
	created := createTestLibrarySource(t, app, "Lifecycle Library", "/media/lifecycle")

	get := httptest.NewRecorder()
	app.Handler().ServeHTTP(get, newAuthenticatedRequest(http.MethodGet, "/api/v1/library-sources/"+created.ID, nil))
	if get.Code != http.StatusOK {
		t.Fatalf("expected get status %d, got %d: %s", http.StatusOK, get.Code, get.Body.String())
	}

	patch := httptest.NewRecorder()
	app.Handler().ServeHTTP(patch, newAuthenticatedRequest(http.MethodPatch, "/api/v1/library-sources/"+created.ID, strings.NewReader(`{"name":"Disabled Library","enabled":false}`)))
	if patch.Code != http.StatusOK {
		t.Fatalf("expected patch status %d, got %d: %s", http.StatusOK, patch.Code, patch.Body.String())
	}
	var updated struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(patch.Body).Decode(&updated); err != nil {
		t.Fatalf("decode updated source: %v", err)
	}
	if updated.ID != created.ID || updated.Name != "Disabled Library" || updated.Enabled {
		t.Fatalf("patch should preserve identity and disable the source: %#v", updated)
	}

	remove := httptest.NewRecorder()
	app.Handler().ServeHTTP(remove, newAuthenticatedRequest(http.MethodDelete, "/api/v1/library-sources/"+created.ID, nil))
	if remove.Code != http.StatusNoContent || remove.Body.Len() != 0 {
		t.Fatalf("expected empty delete status %d, got %d: %s", http.StatusNoContent, remove.Code, remove.Body.String())
	}

	missing := httptest.NewRecorder()
	app.Handler().ServeHTTP(missing, newAuthenticatedRequest(http.MethodGet, "/api/v1/library-sources/"+created.ID, nil))
	assertAPIError(t, missing, http.StatusNotFound, "library_source_not_found")
}

func TestLibrarySourcePatchReturnsValidationAndConflictErrors(t *testing.T) {
	app := newTestApplication(t)
	first := createTestLibrarySource(t, app, "First Library", "/media/first")
	createTestLibrarySource(t, app, "Second Library", "/media/second")

	invalid := httptest.NewRecorder()
	app.Handler().ServeHTTP(invalid, newAuthenticatedRequest(http.MethodPatch, "/api/v1/library-sources/"+first.ID, strings.NewReader(`{"kind":"unknown"}`)))
	assertAPIError(t, invalid, http.StatusBadRequest, "invalid_request")

	conflict := httptest.NewRecorder()
	app.Handler().ServeHTTP(conflict, newAuthenticatedRequest(http.MethodPatch, "/api/v1/library-sources/"+first.ID, strings.NewReader(`{"name":"Second Library"}`)))
	assertAPIError(t, conflict, http.StatusConflict, "library_source_conflict")
}

type createdLibrarySource struct {
	ID string `json:"id"`
}

func createTestLibrarySource(t *testing.T, app *application.Application, name, locator string) createdLibrarySource {
	t.Helper()
	response := httptest.NewRecorder()
	body := `{"name":` + strconv.Quote(name) + `,"kind":"filesystem","locator":` + strconv.Quote(locator) + `,"enabled":true}`
	app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPost, "/api/v1/library-sources", strings.NewReader(body)))
	if response.Code != http.StatusCreated {
		t.Fatalf("create test source: %d: %s", response.Code, response.Body.String())
	}
	var created createdLibrarySource
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil {
		t.Fatalf("decode test source: %v", err)
	}
	return created
}

func newTestApplication(t *testing.T) *application.Application {
	t.Helper()
	app, err := application.NewWithOptions(context.Background(), config.Config{
		HTTPAddress:           ":8080",
		ShutdownTimeout:       time.Second,
		DatabaseDriver:        "postgres",
		DatabaseDSN:           storagetest.DSN(t),
		LogLevel:              "info",
		BootstrapDeviceToken:  testAdminDeviceToken,
		BootstrapDeviceScopes: []string{"catalog:read", "catalog:write"},
	}, buildinfo.Info{Version: "test"}, application.Options{IdentityResolver: adminIdentityResolver{}})
	if err != nil {
		t.Fatalf("create application: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })
	return app
}

func assertAPIError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("expected error status %d, got %d: %s", status, response.Code, response.Body.String())
	}
	var envelope struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"requestId"`
		} `json:"error"`
	}
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode API error: %v", err)
	}
	if envelope.Error.Code != code || envelope.Error.Message == "" || envelope.Error.RequestID == "" {
		t.Fatalf("unexpected safe API error: %#v", envelope.Error)
	}
}
