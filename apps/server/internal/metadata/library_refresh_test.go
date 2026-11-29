package metadata_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type libraryRefreshStoreFake struct {
	providers []storage.MetadataProvider
	listErr   error
	lists     int
	queued    []storage.LibraryMetadataRefresh
}

func (store *libraryRefreshStoreFake) ListLiveMetadataProviders(_ context.Context, libraryID string) ([]storage.MetadataProvider, error) {
	store.lists++
	return store.providers, store.listErr
}

func (store *libraryRefreshStoreFake) QueueLibraryMetadataRefresh(_ context.Context,
	request storage.LibraryMetadataRefresh) (storage.MetadataRefreshQueueResult, error) {
	store.queued = append(store.queued, request)
	return storage.MetadataRefreshQueueResult{Scope: request.Scope, ProviderCount: len(request.ProviderIDs)}, nil
}

func liveProvider(id, key, adapter, pluginID string, gallery bool) storage.MetadataProvider {
	return storage.MetadataProvider{ID: id, LibraryID: "library", Key: key, Adapter: adapter, PluginID: pluginID,
		Enabled: true, OutboundEnabled: true, AutoGalleryPull: gallery}
}

func TestLibraryRefreshChoosesProvidersByScope(t *testing.T) {
	plugin, feed, custom := storage.MetadataProviderAdapterPlugin, storage.MetadataProviderAdapterPerformerGallery,
		storage.MetadataProviderAdapterCustomJSON
	offline := liveProvider("p-offline", "stashdb", plugin, storage.MetadataStashBoxPluginID, true)
	offline.OutboundEnabled = false
	store := &libraryRefreshStoreFake{providers: []storage.MetadataProvider{
		liveProvider("p-box", "privatebox", plugin, storage.MetadataStashBoxPluginID, true),
		liveProvider("p-tpdb", "theporndb", custom, "", false),
		liveProvider("p-tmdb", "tmdb", plugin, storage.MetadataTMDBPluginID, false),
		liveProvider("p-tmdb-movies", "tmdb-movies", plugin, storage.MetadataTMDBPluginID, false),
		liveProvider("p-feed", "gallery", feed, "", true),
		liveProvider("p-babe", "babepedia", plugin, storage.MetadataBabepediaPluginID, true),
		liveProvider("p-boob", "boobpedia", plugin, storage.MetadataBoobpediaPluginID, false),
		liveProvider("p-javdb", "javdb", plugin, storage.MetadataJavDBPluginID, true),
		offline,
	}}
	refreshes := metadata.NewLibraryRefreshes(store)
	for scope, want := range map[storage.MetadataRefreshScope][]string{
		// p-tpdb (custom JSON keyed theporndb) is not covered and p-tmdb-movies
		// is: selection reads capabilities, not keys.
		storage.MetadataRefreshAll:                {"p-box", "p-tmdb", "p-tmdb-movies", "p-feed"},
		storage.MetadataRefreshPerformerGalleries: {"p-box", "p-feed", "p-babe"},
	} {
		store.queued = nil
		result, err := refreshes.Queue(context.Background(), metadata.LibraryRefreshRequest{
			LibraryID: "library", Actor: " operator ", Scope: scope})
		if err != nil {
			t.Fatalf("%s: %v", scope, err)
		}
		if len(store.queued) != 1 || !reflect.DeepEqual(store.queued[0], storage.LibraryMetadataRefresh{
			LibraryID: "library", Actor: "operator", Scope: scope, ProviderIDs: want}) {
			t.Fatalf("%s queued %#v, want providers %v", scope, store.queued, want)
		}
		if result != (metadata.LibraryRefreshResult{Scope: scope, ProviderCount: len(want)}) {
			t.Fatalf("%s result = %#v", scope, result)
		}
	}
}

func TestLibraryRefreshRefusesAnInvalidRequestBeforeReading(t *testing.T) {
	store := &libraryRefreshStoreFake{}
	refreshes := metadata.NewLibraryRefreshes(store)
	for _, request := range []metadata.LibraryRefreshRequest{
		{LibraryID: "library", Actor: "operator", Scope: "everything"},
		{LibraryID: "library", Actor: " ", Scope: storage.MetadataRefreshAll},
		{Actor: "operator", Scope: storage.MetadataRefreshAll},
	} {
		if _, err := refreshes.Queue(context.Background(), request); !errors.Is(err, storage.ErrMetadataProviderInvalid) {
			t.Fatalf("%#v: err = %v", request, err)
		}
	}
	if store.lists != 0 || len(store.queued) != 0 {
		t.Fatalf("an invalid request reached storage: %d lists, %d queues", store.lists, len(store.queued))
	}
}

func TestLibraryRefreshReturnsTheProviderReadError(t *testing.T) {
	failure := errors.New("read failed")
	store := &libraryRefreshStoreFake{listErr: failure}
	_, err := metadata.NewLibraryRefreshes(store).Queue(context.Background(), metadata.LibraryRefreshRequest{
		LibraryID: "library", Actor: "operator", Scope: storage.MetadataRefreshAll})
	if !errors.Is(err, failure) || len(store.queued) != 0 {
		t.Fatalf("err = %v, queued %d", err, len(store.queued))
	}
}
