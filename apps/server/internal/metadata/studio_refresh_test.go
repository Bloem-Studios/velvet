package metadata_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type studioRefreshStore struct {
	entityIDs   []string
	providers   []storage.MetadataProvider
	entitiesErr error
	providerErr error
}

func (store studioRefreshStore) ListEntityRefreshEntityIDs(context.Context, string, string, storage.CatalogEntityKind) ([]string, error) {
	return store.entityIDs, store.entitiesErr
}

func (store studioRefreshStore) ListMetadataProviders(context.Context, string) ([]storage.MetadataProvider, error) {
	return store.providers, store.providerErr
}

// recordingRunQueue queues each idempotency key once, like the job store,
// refuses held providers, and can fail one call.
type recordingRunQueue struct {
	queued map[string]metadata.QueuedProviderRun
	order  []string
	held   map[string]bool
	calls  int
	failAt int
	err    error
}

func (queue *recordingRunQueue) QueueProviderRun(_ context.Context, libraryID string, run metadata.QueuedProviderRun) (bool, error) {
	queue.calls++
	if queue.calls == queue.failAt {
		return false, queue.err
	}
	if queue.held[run.ProviderID] {
		return false, &metadata.ProviderHeldError{Until: time.Now().Add(time.Minute)}
	}
	if libraryID != "library" {
		return false, errors.New("wrong library " + libraryID)
	}
	if _, exists := queue.queued[run.IdempotencyKey]; exists {
		return false, nil
	}
	if queue.queued == nil {
		queue.queued = map[string]metadata.QueuedProviderRun{}
	}
	queue.queued[run.IdempotencyKey] = run
	queue.order = append(queue.order, run.IdempotencyKey)
	return true, nil
}

func stashBox(id, key string) storage.MetadataProvider {
	return storage.MetadataProvider{ID: id, Key: key, Enabled: true, OutboundEnabled: true,
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataStashBoxPluginID}
}

func studioRefreshesAt(store metadata.StudioRefreshStore, queue metadata.ProviderRunQueue, now time.Time) *metadata.StudioRefreshes {
	refreshes := metadata.NewStudioRefreshes(store, queue)
	metadata.SetStudioRefreshClockForTest(refreshes, func() time.Time { return now })
	return refreshes
}

var studioRefresh = metadata.StudioRefreshRequest{LibraryID: "library", StudioID: "studio", Actor: "admin"}

func TestStudioRefreshSelectsEnabledOutboundStashBoxProvidersOncePerKey(t *testing.T) {
	disabled := stashBox("e", "fansdb")
	disabled.Enabled = false
	inbound := stashBox("f", "javstash")
	inbound.OutboundEnabled = false
	tmdb := stashBox("d", "tmdb")
	tmdb.PluginID = storage.MetadataTMDBPluginID
	store := studioRefreshStore{entityIDs: []string{"studio"}, providers: []storage.MetadataProvider{
		stashBox("b", "stashdb"), stashBox("a", "stashdb"), stashBox("c", "theporndb"), tmdb, disabled, inbound,
	}}
	queue := &recordingRunQueue{}
	result, err := studioRefreshesAt(store, queue, time.Now()).Force(context.Background(), studioRefresh)
	if err != nil {
		t.Fatal(err)
	}
	var providers []string
	for _, key := range queue.order {
		providers = append(providers, queue.queued[key].ProviderID)
	}
	if result.ProviderCount != 2 || !reflect.DeepEqual(providers, []string{"a", "c"}) {
		t.Fatalf("selected providers = %v (%#v), want the oldest stashdb row and theporndb", providers, result)
	}
}

func TestStudioRefreshQueuesEachProviderAndEntityOncePerUTCHour(t *testing.T) {
	store := studioRefreshStore{entityIDs: []string{"studio", "scene"},
		providers: []storage.MetadataProvider{stashBox("p1", "stashdb"), stashBox("p2", "theporndb")}}
	queue := &recordingRunQueue{}
	hour := time.Date(2026, 11, 7, 9, 59, 0, 0, time.FixedZone("UTC+2", 2*60*60))
	first, err := studioRefreshesAt(store, queue, hour).Force(context.Background(), studioRefresh)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"fs-studio-p1-studio-2026110707", "fs-studio-p2-studio-2026110707",
		"fs-studio-p1-scene-2026110707", "fs-studio-p2-scene-2026110707"}
	if first != (metadata.StudioRefreshResult{ProviderCount: 2, EntityCount: 2, Queued: 4}) || !reflect.DeepEqual(queue.order, want) {
		t.Fatalf("first refresh = %#v queued %v, want %v", first, queue.order, want)
	}
	for _, run := range queue.queued {
		if run.Actor != "admin" {
			t.Fatalf("run actor = %q", run.Actor)
		}
	}
	again, err := studioRefreshesAt(store, queue, hour.Add(30*time.Second)).Force(context.Background(), studioRefresh)
	if err != nil || again.Queued != 0 || again.ProviderCount != 2 || again.EntityCount != 2 {
		t.Fatalf("a repeat in the same hour = %#v, %v", again, err)
	}
	next, err := studioRefreshesAt(store, queue, hour.Add(time.Minute)).Force(context.Background(), studioRefresh)
	if err != nil || next.Queued != 4 {
		t.Fatalf("the next hour queues again: %#v, %v", next, err)
	}
}

func TestStudioRefreshSkipsAHeldProviderAndQueuesTheOthers(t *testing.T) {
	store := studioRefreshStore{entityIDs: []string{"studio", "scene"},
		providers: []storage.MetadataProvider{stashBox("p1", "stashdb"), stashBox("p2", "theporndb")}}
	queue := &recordingRunQueue{held: map[string]bool{"p1": true}}
	result, err := studioRefreshesAt(store, queue, time.Now()).Force(context.Background(), studioRefresh)
	if err != nil || result != (metadata.StudioRefreshResult{ProviderCount: 2, EntityCount: 2, Queued: 2}) {
		t.Fatalf("held refresh = %#v, %v", result, err)
	}
	for _, run := range queue.queued {
		if run.ProviderID == "p1" {
			t.Fatalf("a held provider was queued: %#v", run)
		}
	}
}

func TestStudioRefreshRetryAfterPartialFailureQueuesOnlyTheRest(t *testing.T) {
	store := studioRefreshStore{entityIDs: []string{"studio", "scene"},
		providers: []storage.MetadataProvider{stashBox("p1", "stashdb"), stashBox("p2", "theporndb")}}
	failure := errors.New("job store unavailable")
	queue := &recordingRunQueue{failAt: 3, err: failure}
	now := time.Now()
	_, err := studioRefreshesAt(store, queue, now).Force(context.Background(), studioRefresh)
	if !errors.Is(err, metadata.ErrProviderRunNotQueued) || !errors.Is(err, failure) {
		t.Fatalf("partial failure = %v, want a not-queued error wrapping the queue's", err)
	}
	if len(queue.queued) != 2 {
		t.Fatalf("the fan-out stops at the failed run, keeping the runs before it: %v", queue.order)
	}
	retry, err := studioRefreshesAt(store, queue, now).Force(context.Background(), studioRefresh)
	if err != nil || retry.Queued != 2 || len(queue.queued) != 4 {
		t.Fatalf("retry = %#v, %v; queued %v", retry, err, queue.order)
	}
}

func TestStudioRefreshReturnsListingErrorsUnwrapped(t *testing.T) {
	for name, store := range map[string]studioRefreshStore{
		"entities":  {entitiesErr: storage.ErrStudioMetadataRefreshTooLarge},
		"providers": {entityIDs: []string{"studio"}, providerErr: storage.ErrStudioMetadataRefreshTooLarge},
	} {
		queue := &recordingRunQueue{}
		_, err := studioRefreshesAt(store, queue, time.Now()).Force(context.Background(), studioRefresh)
		if !errors.Is(err, storage.ErrStudioMetadataRefreshTooLarge) || errors.Is(err, metadata.ErrProviderRunNotQueued) || queue.calls != 0 {
			t.Fatalf("%s listing error = %v after %d runs", name, err, queue.calls)
		}
	}
}
