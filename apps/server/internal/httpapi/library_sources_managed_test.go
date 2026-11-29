package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type managedLibrarySourceStore struct {
	sources []storage.LibrarySource
}

func (store *managedLibrarySourceStore) CreateLibrarySource(context.Context, storage.CreateLibrarySourceParams) (storage.LibrarySource, error) {
	return storage.LibrarySource{}, errors.New("not implemented")
}

func (store *managedLibrarySourceStore) ListLibrarySources(context.Context) ([]storage.LibrarySource, error) {
	return store.sources, nil
}

func (store *managedLibrarySourceStore) ListLibrarySourcesByLibrary(context.Context, string) ([]storage.LibrarySource, error) {
	return store.sources, nil
}

func (store *managedLibrarySourceStore) GetLibrarySource(_ context.Context, id string) (storage.LibrarySource, error) {
	for _, source := range store.sources {
		if source.ID == id {
			return source, nil
		}
	}
	return storage.LibrarySource{}, storage.ErrLibrarySourceNotFound
}

func (store *managedLibrarySourceStore) UpdateLibrarySource(context.Context, string, storage.CreateLibrarySourceParams) (storage.LibrarySource, error) {
	return storage.LibrarySource{}, storage.ErrLibrarySourceManaged
}

func (store *managedLibrarySourceStore) DeleteLibrarySource(context.Context, string) error {
	return storage.ErrLibrarySourceManaged
}

func TestManagedLibrarySourcesAreHiddenFromLocationEndpoints(t *testing.T) {
	store := &managedLibrarySourceStore{sources: []storage.LibrarySource{
		{ID: "user", LibraryID: storage.DefaultLibraryID, Name: "Scenes", Locator: "/media/scenes"},
		{ID: "managed", LibraryID: storage.DefaultLibraryID, Name: "Metadata images provider-id", Locator: "/custom/provider-images", SystemManaged: true},
	}}
	handler := NewTestHandler(t, Dependencies{LibrarySources: store})

	listResponse := httptest.NewRecorder()
	handler.listLibrarySources(listResponse, httptest.NewRequest(http.MethodGet, "/api/v1/library-sources", nil))
	if listResponse.Code != http.StatusOK {
		t.Fatalf("list status: got %d, body %s", listResponse.Code, listResponse.Body.String())
	}
	var listBody struct {
		Items []librarySourceResponse `json:"items"`
	}
	if err := json.Unmarshal(listResponse.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listBody.Items) != 1 || listBody.Items[0].ID != "user" {
		t.Fatalf("managed sources should be hidden, got %#v", listBody.Items)
	}

	getRequest := httptest.NewRequest(http.MethodGet, "/api/v1/library-sources/managed", nil)
	getRequest.SetPathValue("id", "managed")
	getResponse := httptest.NewRecorder()
	handler.getLibrarySource(getResponse, getRequest)
	if getResponse.Code != http.StatusNotFound {
		t.Fatalf("managed source GET status: got %d, body %s", getResponse.Code, getResponse.Body.String())
	}

	nestedRequest := httptest.NewRequest(http.MethodGet, "/api/v1/libraries/library/sources/managed", nil)
	nestedRequest.SetPathValue("libraryId", storage.DefaultLibraryID)
	nestedRequest.SetPathValue("sourceId", "managed")
	nestedResponse := httptest.NewRecorder()
	handler.getNestedLibrarySource(nestedResponse, nestedRequest)
	if nestedResponse.Code != http.StatusNotFound {
		t.Fatalf("nested managed source GET status: got %d, body %s", nestedResponse.Code, nestedResponse.Body.String())
	}
}
