package metadata_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

var fingerprintMatch = metadata.FingerprintMatchRequest{LibraryID: "library", FingerprintJobID: "job",
	SceneIDs: []string{"scene-1", "scene-2"}}

// A fingerprint match selects as a studio refresh does: enabled, outbound
// stash-box providers, the oldest row of each key.
func TestFingerprintMatchSelectsTheStudioRefreshProviders(t *testing.T) {
	disabled := stashBox("e", "fansdb")
	disabled.Enabled = false
	inbound := stashBox("f", "javstash")
	inbound.OutboundEnabled = false
	tmdb := stashBox("d", "tmdb")
	tmdb.PluginID = storage.MetadataTMDBPluginID
	store := studioRefreshStore{providers: []storage.MetadataProvider{
		stashBox("b", "stashdb"), stashBox("a", "stashdb"), stashBox("c", "theporndb"), tmdb, disabled, inbound,
	}}
	queue := &recordingRunQueue{}
	if err := metadata.NewFingerprintMatches(store, queue).Queue(context.Background(), fingerprintMatch); err != nil {
		t.Fatal(err)
	}
	want := []string{"fp-match:job:scene-1:a", "fp-match:job:scene-1:c", "fp-match:job:scene-2:a", "fp-match:job:scene-2:c"}
	if !reflect.DeepEqual(queue.order, want) {
		t.Fatalf("queued %v, want %v", queue.order, want)
	}
	for _, run := range queue.queued {
		if run.Actor != "fingerprint-match" {
			t.Fatalf("run actor = %q", run.Actor)
		}
	}
}

// A run that cannot be queued does not stop the others, and a held provider
// is skipped without an error.
func TestFingerprintMatchQueuesTheRestPastAFailedRun(t *testing.T) {
	store := studioRefreshStore{providers: []storage.MetadataProvider{stashBox("p1", "stashdb"), stashBox("p2", "theporndb")}}
	failure := errors.New("job store unavailable")
	queue := &recordingRunQueue{failAt: 1, err: failure, held: map[string]bool{"p2": true}}
	err := metadata.NewFingerprintMatches(store, queue).Queue(context.Background(), fingerprintMatch)
	if !errors.Is(err, metadata.ErrProviderRunNotQueued) || !errors.Is(err, failure) {
		t.Fatalf("error = %v", err)
	}
	if want := []string{"fp-match:job:scene-2:p1"}; !reflect.DeepEqual(queue.order, want) {
		t.Fatalf("queued %v, want %v", queue.order, want)
	}
}
