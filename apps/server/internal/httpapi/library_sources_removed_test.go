package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// changingLibrarySourceStore updates and deletes its one source.
type changingLibrarySourceStore struct {
	managedLibrarySourceStore
}

func (store *changingLibrarySourceStore) UpdateLibrarySource(_ context.Context, id string,
	params storage.CreateLibrarySourceParams) (storage.LibrarySource, error) {
	return storage.LibrarySource{ID: id, LibraryID: storage.DefaultLibraryID, Name: params.Name, Kind: params.Kind,
		Locator: params.Locator, Enabled: params.Enabled}, nil
}

func (store *changingLibrarySourceStore) DeleteLibrarySource(context.Context, string) error {
	return nil
}

// A source's old locator is handed on when the
// source is deleted or its locator replaced, and not on other changes.
func TestARemovedSourceLocatorIsForgotten(t *testing.T) {
	store := &changingLibrarySourceStore{managedLibrarySourceStore{sources: []storage.LibrarySource{
		{ID: "scenes", LibraryID: storage.DefaultLibraryID, Name: "Scenes", Kind: storage.LibrarySourceKindFilesystem,
			Locator: "/media/scenes", Enabled: true}}}}
	var removed []string
	handler := NewTestHandler(t, Dependencies{LibrarySources: store,
		LibrarySourceRemoved: func(locator string) { removed = append(removed, locator) }})
	update := func(body string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPatch, "/api/v1/library-sources/scenes", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.SetPathValue("id", "scenes")
		response := httptest.NewRecorder()
		handler.updateLibrarySource(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("update %s = %d %s", body, response.Code, response.Body.String())
		}
	}
	update(`{"name":"Renamed"}`)
	if len(removed) != 0 {
		t.Fatalf("a rename handed on %v", removed)
	}
	update(`{"locator":"/media/moved"}`)
	if len(removed) != 1 || removed[0] != "/media/scenes" {
		t.Fatalf("a new locator handed on %v; want the old one", removed)
	}
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/library-sources/scenes", nil)
	request.SetPathValue("id", "scenes")
	response := httptest.NewRecorder()
	handler.deleteLibrarySource(response, request)
	if response.Code != http.StatusNoContent || len(removed) != 2 || removed[1] != "/media/scenes" {
		t.Fatalf("delete = %d, handed on %v; want the source's locator", response.Code, removed)
	}
}

// unreadableLibrarySourceStore cannot read its source now, and counts deletes.
type unreadableLibrarySourceStore struct {
	changingLibrarySourceStore
	deletes int
}

func (store *unreadableLibrarySourceStore) GetLibrarySource(context.Context, string) (storage.LibrarySource, error) {
	return storage.LibrarySource{}, errors.New("database is busy")
}

func (store *unreadableLibrarySourceStore) DeleteLibrarySource(context.Context, string) error {
	store.deletes++
	return nil
}

// A source whose locator cannot be read is not
// deleted, so it is never deleted without being forgotten.
func TestASourceWhoseLocatorCannotBeReadIsNotDeleted(t *testing.T) {
	store := &unreadableLibrarySourceStore{}
	var removed []string
	handler := NewTestHandler(t, Dependencies{LibrarySources: store,
		LibrarySourceRemoved: func(locator string) { removed = append(removed, locator) }})
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/library-sources/scenes", nil)
	request.SetPathValue("id", "scenes")
	response := httptest.NewRecorder()
	handler.deleteLibrarySource(response, request)
	if response.Code != http.StatusInternalServerError || store.deletes != 0 {
		t.Fatalf("delete with an unreadable source = %d after %d deletes; want 500 and none", response.Code,
			store.deletes)
	}
}

// libraryAdmin is an administrator.
type libraryAdmin struct{}

func (libraryAdmin) ResolveIdentity(*http.Request) (Principal, error) {
	return Principal{Kind: PrincipalOIDCUser, Issuer: "https://issuer.example", Subject: "admin",
		Roles: []string{string(RoleAdmin)}}, nil
}

// Deleting a library forgets every one of its
// sources' locators.
func TestDeletingALibraryForgetsItsSources(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Going"})
	if err != nil {
		t.Fatal(err)
	}
	var locators []string
	for _, name := range []string{"one", "two"} {
		locator := filepath.Join(t.TempDir(), name)
		if _, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
			Name: name, Kind: storage.LibrarySourceKindFilesystem, Locator: locator, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		locators = append(locators, locator)
	}
	var removed []string
	handler := NewTestHandler(t, Dependencies{Libraries: database, LibrarySources: database, Audit: database,
		Identity:             libraryAdmin{},
		LibrarySourceRemoved: func(locator string) { removed = append(removed, locator) }})
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/libraries/"+library.ID+"?confirm="+library.ID, nil)
	request.Header.Set("Velvet-API-Version", "v1")
	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("delete library = %d %s", response.Code, response.Body.String())
	}
	sort.Strings(removed)
	sort.Strings(locators)
	if strings.Join(removed, ",") != strings.Join(locators, ",") {
		t.Fatalf("forgot %v; want every source of the library, %v", removed, locators)
	}
}

// allowAllAudit records every audit event and keeps none.
type allowAllAudit struct{}

func (allowAllAudit) RecordAuthorizationAuditEvent(_ context.Context,
	params storage.RecordAuthorizationAuditEventParams) (storage.AuthorizationAuditEvent, error) {
	return storage.AuthorizationAuditEvent{}, nil
}

func (allowAllAudit) ListAuthorizationAuditEvents(context.Context, int) ([]storage.AuthorizationAuditEvent, error) {
	return nil, nil
}

// racingLibraries deletes a library whose sources changed after anyone could
// have listed them: it removed a source no listing showed.
type racingLibraries struct {
	LibraryStore
}

func (racingLibraries) DeleteLibrary(context.Context, string, storage.DeleteLibraryOptions) (storage.LibraryContents, error) {
	return storage.LibraryContents{SourceCount: 2,
		RemovedLocators: []string{"/media/listed", "/media/added-during-the-delete"}}, nil
}

// Deleting a library forgets the locators the
// deletion itself removed, including a source added while it ran.
func TestDeletingALibraryForgetsWhatTheDeleteRemoved(t *testing.T) {
	sources := &managedLibrarySourceStore{sources: []storage.LibrarySource{
		{ID: "listed", LibraryID: "going", Name: "Listed", Locator: "/media/listed"}}}
	var removed []string
	handler := NewTestHandler(t, Dependencies{Libraries: racingLibraries{}, LibrarySources: sources,
		Audit: allowAllAudit{}, Identity: libraryAdmin{},
		LibrarySourceRemoved: func(locator string) { removed = append(removed, locator) }})
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/libraries/going?confirm=going", nil)
	request.Header.Set("Velvet-API-Version", "v1")
	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("delete library = %d %s", response.Code, response.Body.String())
	}
	sort.Strings(removed)
	if strings.Join(removed, ",") != "/media/added-during-the-delete,/media/listed" {
		t.Fatalf("forgot %v; want every locator the deletion removed", removed)
	}
}

// unresolvedLibrarySourceStore holds one source Velvet disabled for its locator.
type unresolvedLibrarySourceStore struct {
	managedLibrarySourceStore
}

func (store *unresolvedLibrarySourceStore) UpdateLibrarySource(context.Context, string,
	storage.CreateLibrarySourceParams) (storage.LibrarySource, error) {
	return storage.LibrarySource{}, storage.ErrLibrarySourceUnresolved
}

// A source Velvet disabled for its locator says so,
// and enabling it without an absolute locator is refused with that reason.
func TestEnablingAnUnresolvedSourceIsRefusedClearly(t *testing.T) {
	store := &unresolvedLibrarySourceStore{managedLibrarySourceStore{sources: []storage.LibrarySource{
		{ID: "legacy", LibraryID: storage.DefaultLibraryID, Name: "Legacy", Kind: storage.LibrarySourceKindFilesystem,
			Locator: "legacy/media", DisabledReason: storage.SourceDisabledUnresolvedLocator}}}}
	handler := NewTestHandler(t, Dependencies{LibrarySources: store})
	get := httptest.NewRequest(http.MethodGet, "/api/v1/library-sources/legacy", nil)
	get.SetPathValue("id", "legacy")
	read := httptest.NewRecorder()
	handler.getLibrarySource(read, get)
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"disabledReason":"unresolved_locator"`) {
		t.Fatalf("read = %d %s; want the reason shown", read.Code, read.Body.String())
	}
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/library-sources/legacy", strings.NewReader(`{"enabled":true}`))
	request.Header.Set("Content-Type", "application/json")
	request.SetPathValue("id", "legacy")
	response := httptest.NewRecorder()
	handler.updateLibrarySource(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "source_locator_unresolved") {
		t.Fatalf("enable = %d %s; want 400 source_locator_unresolved", response.Code, response.Body.String())
	}
}
