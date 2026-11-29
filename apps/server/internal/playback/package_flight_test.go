package playback

import (
	"context"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestJoiningBlockedPublisherDoesNotBlockUnrelatedAdmission(t *testing.T) {
	repository := &progressiveRepository{}
	service, err := NewDeliveryService(repository, DeliveryConfig{FFmpegPath: "ffmpeg",
		PersistentRoot: t.TempDir(), RuntimeRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	flight := &packageFlight{clients: map[string]*packageClient{}, cancel: func() {}}
	canceled := make(chan struct{})
	service.mu.Lock()
	service.flights["joining"] = flight
	service.active["unrelated"] = func() { close(canceled) }
	service.mu.Unlock()
	// Hold the same lock a slow snapshot probe or storage publication holds.
	flight.mu.Lock()
	joined := make(chan error, 1)
	go func() {
		joined <- service.followPackage(ctx, storage.PlaybackSessionWork{Session: storage.PlaybackSession{ID: "joining"}})
	}()
	defer func() {
		cancel()
		flight.mu.Unlock()
		<-joined
		_ = service.Close()
	}()
	// Allow the join to reach the deliberately blocked publisher.
	time.Sleep(50 * time.Millisecond)
	admitted := make(chan error, 1)
	go func() {
		service.Cancel("unrelated")
		admitted <- service.Start(context.Background(), "unrelated")
	}()
	select {
	case err := <-admitted:
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-canceled:
		default:
			t.Fatal("unrelated cancellation was not delivered")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("joining a blocked publisher monopolized global admission/cancellation")
	}
}
