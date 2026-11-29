package application_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestLibraryAPIGroupsMultipleSourcesUnderOneLibrary(t *testing.T) {
	app := newTestApplication(t)

	createLibrary := httptest.NewRecorder()
	app.Handler().ServeHTTP(createLibrary, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries", strings.NewReader(`{"name":"Main Collection"}`)))
	if createLibrary.Code != http.StatusCreated {
		t.Fatalf("create library: %d: %s", createLibrary.Code, createLibrary.Body.String())
	}
	var library struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(createLibrary.Body).Decode(&library); err != nil {
		t.Fatalf("decode library: %v", err)
	}

	// An enabled filesystem source needs an absolute local path; a URL one is
	// saved disabled.
	for _, source := range []struct {
		name, locator string
		enabled       bool
	}{
		{name: "Primary", locator: "/media/primary", enabled: true},
		{name: "Archive", locator: "smb://nas/archive", enabled: false},
	} {
		response := httptest.NewRecorder()
		body := `{"name":` + strconv.Quote(source.name) + `,"kind":"filesystem","locator":` + strconv.Quote(source.locator) + `,"enabled":` + strconv.FormatBool(source.enabled) + `}`
		app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries/"+library.ID+"/sources", strings.NewReader(body)))
		if response.Code != http.StatusCreated {
			t.Fatalf("create source %q: %d: %s", source.name, response.Code, response.Body.String())
		}
	}

	list := httptest.NewRecorder()
	app.Handler().ServeHTTP(list, newAuthenticatedRequest(http.MethodGet, "/api/v1/libraries/"+library.ID+"/sources", nil))
	if list.Code != http.StatusOK {
		t.Fatalf("list nested sources: %d: %s", list.Code, list.Body.String())
	}
	var sources struct {
		Items []struct {
			ID        string `json:"id"`
			LibraryID string `json:"libraryId"`
		} `json:"items"`
	}
	if err := json.NewDecoder(list.Body).Decode(&sources); err != nil {
		t.Fatalf("decode nested source list: %v", err)
	}
	if len(sources.Items) != 2 {
		t.Fatalf("expected two sources in library, got %#v", sources.Items)
	}
	for _, source := range sources.Items {
		if source.LibraryID != library.ID {
			t.Fatalf("source does not identify its library: %#v", source)
		}
	}
}

func TestLibrariesListIncludesCompatibilityDefault(t *testing.T) {
	app := newTestApplication(t)
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodGet, "/api/v1/libraries", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("list libraries: %d: %s", response.Code, response.Body.String())
	}
	var listed struct {
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := json.NewDecoder(response.Body).Decode(&listed); err != nil {
		t.Fatalf("decode libraries: %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].Name != "Main Library" {
		t.Fatalf("expected compatibility default library, got %#v", listed.Items)
	}
}

func TestLibrariesListUsesOpaqueCursorPagination(t *testing.T) {
	app := newTestApplication(t)
	for _, name := range []string{"Paged One", "Paged Two"} {
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries",
			strings.NewReader(`{"name":`+strconv.Quote(name)+`}`)))
		if response.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, response.Code, response.Body.String())
		}
	}
	first := httptest.NewRecorder()
	app.Handler().ServeHTTP(first, newAuthenticatedRequest(http.MethodGet, "/api/v1/libraries?limit=2", nil))
	var firstPage struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		NextCursor *string `json:"nextCursor"`
	}
	if first.Code != http.StatusOK || json.NewDecoder(first.Body).Decode(&firstPage) != nil ||
		len(firstPage.Items) != 2 || firstPage.NextCursor == nil || *firstPage.NextCursor == "" {
		t.Fatalf("unexpected first library page: %d %#v %s", first.Code, firstPage, first.Body.String())
	}
	deletedAnchor := httptest.NewRecorder()
	app.Handler().ServeHTTP(deletedAnchor, newAuthenticatedRequest(http.MethodDelete,
		"/api/v1/libraries/"+firstPage.Items[1].ID, nil))
	if deletedAnchor.Code != http.StatusNoContent {
		t.Fatalf("delete page anchor: %d %s", deletedAnchor.Code, deletedAnchor.Body.String())
	}
	second := httptest.NewRecorder()
	app.Handler().ServeHTTP(second, newAuthenticatedRequest(http.MethodGet,
		"/api/v1/libraries?limit=2&cursor="+*firstPage.NextCursor, nil))
	var secondPage struct {
		Items      []json.RawMessage `json:"items"`
		NextCursor *string           `json:"nextCursor"`
	}
	if second.Code != http.StatusOK || json.NewDecoder(second.Body).Decode(&secondPage) != nil ||
		len(secondPage.Items) != 1 || secondPage.NextCursor != nil {
		t.Fatalf("unexpected second library page: %d %#v %s", second.Code, secondPage, second.Body.String())
	}

	for _, target := range []string{"/api/v1/libraries?limit=0", "/api/v1/libraries?limit=201", "/api/v1/libraries?cursor=not-base64!"} {
		invalid := httptest.NewRecorder()
		app.Handler().ServeHTTP(invalid, newAuthenticatedRequest(http.MethodGet, target, nil))
		if invalid.Code != http.StatusBadRequest {
			t.Fatalf("invalid pagination %q: %d %s", target, invalid.Code, invalid.Body.String())
		}
	}
}

func TestLibraryAPIEnforcesNestedOwnershipAndSafeDeletion(t *testing.T) {
	app := newTestApplication(t)
	create := func(name string) string {
		t.Helper()
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries", strings.NewReader(`{"name":`+strconv.Quote(name)+`}`)))
		if response.Code != http.StatusCreated {
			t.Fatalf("create library %q: %d: %s", name, response.Code, response.Body.String())
		}
		var library struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(response.Body).Decode(&library); err != nil {
			t.Fatalf("decode library %q: %v", name, err)
		}
		return library.ID
	}

	firstID := create("First Collection")
	secondID := create("Second Collection")
	createdSource := httptest.NewRecorder()
	app.Handler().ServeHTTP(createdSource, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries/"+firstID+"/sources", strings.NewReader(`{"name":"Primary","kind":"filesystem","locator":"/media/primary","enabled":true}`)))
	if createdSource.Code != http.StatusCreated {
		t.Fatalf("create nested source: %d: %s", createdSource.Code, createdSource.Body.String())
	}
	var source struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(createdSource.Body).Decode(&source); err != nil {
		t.Fatalf("decode nested source: %v", err)
	}

	wrongOwner := httptest.NewRecorder()
	app.Handler().ServeHTTP(wrongOwner, newAuthenticatedRequest(http.MethodGet, "/api/v1/libraries/"+secondID+"/sources/"+source.ID, nil))
	if wrongOwner.Code != http.StatusNotFound {
		t.Fatalf("source should not escape its library: %d: %s", wrongOwner.Code, wrongOwner.Body.String())
	}

	updateSource := httptest.NewRecorder()
	app.Handler().ServeHTTP(updateSource, newAuthenticatedRequest(http.MethodPatch, "/api/v1/libraries/"+firstID+"/sources/"+source.ID, strings.NewReader(`{"enabled":false}`)))
	if updateSource.Code != http.StatusOK {
		t.Fatalf("update nested source: %d: %s", updateSource.Code, updateSource.Body.String())
	}
	var updatedSource struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(updateSource.Body).Decode(&updatedSource); err != nil {
		t.Fatalf("decode updated nested source: %v", err)
	}
	if updatedSource.Enabled {
		t.Fatal("nested source update did not disable the source")
	}

	rename := httptest.NewRecorder()
	app.Handler().ServeHTTP(rename, newAuthenticatedRequest(http.MethodPatch, "/api/v1/libraries/"+firstID, strings.NewReader(`{"name":"Renamed Collection"}`)))
	if rename.Code != http.StatusOK {
		t.Fatalf("rename library: %d: %s", rename.Code, rename.Body.String())
	}

	nonEmptyDelete := httptest.NewRecorder()
	app.Handler().ServeHTTP(nonEmptyDelete, newAuthenticatedRequest(http.MethodDelete, "/api/v1/libraries/"+firstID, nil))
	if nonEmptyDelete.Code != http.StatusConflict {
		t.Fatalf("non-empty library delete: %d: %s", nonEmptyDelete.Code, nonEmptyDelete.Body.String())
	}
	var notEmpty struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				SourceCount int `json:"sourceCount"`
				SceneCount  int `json:"sceneCount"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.NewDecoder(nonEmptyDelete.Body).Decode(&notEmpty); err != nil ||
		notEmpty.Error.Code != "library_not_empty" || notEmpty.Error.Details.SourceCount != 1 ||
		notEmpty.Error.Details.SceneCount != 0 {
		t.Fatalf("non-empty library delete must report its contents: %#v %v", notEmpty, err)
	}

	mismatched := httptest.NewRecorder()
	app.Handler().ServeHTTP(mismatched, newAuthenticatedRequest(http.MethodDelete, "/api/v1/libraries/"+firstID+"?confirm="+secondID, nil))
	if mismatched.Code != http.StatusBadRequest {
		t.Fatalf("mismatched confirmation must be rejected: %d: %s", mismatched.Code, mismatched.Body.String())
	}

	deleteSource := httptest.NewRecorder()
	app.Handler().ServeHTTP(deleteSource, newAuthenticatedRequest(http.MethodDelete, "/api/v1/libraries/"+firstID+"/sources/"+source.ID, nil))
	if deleteSource.Code != http.StatusNoContent {
		t.Fatalf("delete nested source: %d: %s", deleteSource.Code, deleteSource.Body.String())
	}

	deleteLibrary := httptest.NewRecorder()
	app.Handler().ServeHTTP(deleteLibrary, newAuthenticatedRequest(http.MethodDelete, "/api/v1/libraries/"+firstID, nil))
	if deleteLibrary.Code != http.StatusNoContent {
		t.Fatalf("delete empty library: %d: %s", deleteLibrary.Code, deleteLibrary.Body.String())
	}

	missing := httptest.NewRecorder()
	app.Handler().ServeHTTP(missing, newAuthenticatedRequest(http.MethodGet, "/api/v1/libraries/"+firstID, nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("deleted library should be missing: %d: %s", missing.Code, missing.Body.String())
	}

	protected := httptest.NewRecorder()
	app.Handler().ServeHTTP(protected, newAuthenticatedRequest(http.MethodDelete, "/api/v1/libraries/"+storage.DefaultLibraryID+"?confirm="+storage.DefaultLibraryID, nil))
	if protected.Code != http.StatusConflict {
		t.Fatalf("default library should be protected: %d: %s", protected.Code, protected.Body.String())
	}

	secondSource := httptest.NewRecorder()
	app.Handler().ServeHTTP(secondSource, newAuthenticatedRequest(http.MethodPost, "/api/v1/libraries/"+secondID+"/sources", strings.NewReader(`{"name":"Secondary","kind":"filesystem","locator":"/media/secondary","enabled":true}`)))
	if secondSource.Code != http.StatusCreated {
		t.Fatalf("create second source: %d: %s", secondSource.Code, secondSource.Body.String())
	}
	var cascaded struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(secondSource.Body).Decode(&cascaded); err != nil {
		t.Fatalf("decode second source: %v", err)
	}
	confirmedDelete := httptest.NewRecorder()
	app.Handler().ServeHTTP(confirmedDelete, newAuthenticatedRequest(http.MethodDelete, "/api/v1/libraries/"+secondID+"?confirm="+secondID, nil))
	if confirmedDelete.Code != http.StatusNoContent {
		t.Fatalf("confirmed cascade delete: %d: %s", confirmedDelete.Code, confirmedDelete.Body.String())
	}
	cascadedLookup := httptest.NewRecorder()
	app.Handler().ServeHTTP(cascadedLookup, newAuthenticatedRequest(http.MethodGet, "/api/v1/libraries/"+secondID+"/sources/"+cascaded.ID, nil))
	if cascadedLookup.Code != http.StatusNotFound {
		t.Fatalf("cascade left its source behind: %d: %s", cascadedLookup.Code, cascadedLookup.Body.String())
	}
	audit := httptest.NewRecorder()
	app.Handler().ServeHTTP(audit, newAuthenticatedRequest(http.MethodGet, "/api/v1/audit/events?limit=50", nil))
	if audit.Code != http.StatusOK || !strings.Contains(audit.Body.String(), `"library.delete.cascade"`) {
		t.Fatalf("confirmed cascade must be audited: %d: %s", audit.Code, audit.Body.String())
	}
}
