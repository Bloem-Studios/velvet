package playback

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// TestSoftwareThreadBudgetIsShared splits VELVET_PLAYBACK_SOFTWARE_THREADS
// between decoder and encoder instead of giving each the whole budget.
func TestSoftwareThreadBudgetIsShared(t *testing.T) {
	for _, test := range []struct{ total, decode, encode int }{
		{24, 15, 9}, {6, 4, 2}, {3, 2, 1}, {2, 1, 1}, {1, 1, 1}, {0, 1, 1},
	} {
		decode, encode := splitSoftwareThreads(test.total)
		if decode != test.decode || encode != test.encode || (test.total >= 2 && decode+encode > test.total) {
			t.Fatalf("split(%d) = %d+%d; want %d+%d", test.total, decode, encode, test.decode, test.encode)
		}
	}
}

// TestSoftwareFallbackIsCachedAsSoftware keys the completed-package cache by
// the executor that produced the package: a GPU session finished in
// software after a first-output stall is cached under the software key, so
// a later session on the recovered GPU never gets it, and a later software
// session does.
func TestSoftwareFallbackIsCachedAsSoftware(t *testing.T) {
	fixture := newStallFixture(t, "exec sleep 60")
	repository := newStallRepository(fixture.work)
	service := fixture.service(t, repository, DeliveryConfig{HardwareStall: hardwarestall.New(0),
		FirstOutputDeadline: time.Second})
	if err := service.Start(context.Background(), "fallback-session"); err != nil {
		t.Fatal(err)
	}
	awaitPackage(t, repository, 30*time.Second)
	gpu := fixture.work
	software := fixture.work
	software.Session.Executor, software.Session.ExecutorDevice, software.Session.CapabilityKey = "software", "", ""
	if root := service.cachedPackageRoot(playbackPackageKey(gpu)); root != "" {
		t.Fatalf("the software fallback was cached under the GPU's key: %s", root)
	}
	if root := service.cachedPackageRoot(playbackPackageKey(software)); root == "" {
		t.Fatal("the software fallback was not cached under the software key")
	}
	entries, _ := os.ReadDir(filepath.Join(service.config.PersistentRoot, "playback-packages"))
	if len(entries) == 0 {
		t.Fatal("no package was cached")
	}
}

// routedRepository plans the session named software in software and every
// other one on the fixture's GPU.
type routedRepository struct{ *stallRepository }

func (r routedRepository) ClaimPlaybackSession(ctx context.Context, id string) (storage.PlaybackSessionWork, error) {
	work, err := r.stallRepository.ClaimPlaybackSession(ctx, id)
	if id == "software-session" {
		work.Session.Executor, work.Session.ExecutorDevice, work.Session.CapabilityKey = "software", "", ""
	}
	return work, err
}

// TestSoftwareFallbackCachingCannotDeadlockAWaitingSoftwareSession is the
// interleaving review found: with one encoder slot, a GPU session falls
// back to software while holding the slot; a software session for the same
// source then takes the software package lock and waits for the slot; the
// fallback, finished, must not wait for that lock while still holding the
// slot. Both sessions complete.
func TestSoftwareFallbackCachingCannotDeadlockAWaitingSoftwareSession(t *testing.T) {
	fixture := newStallFixture(t, "exec sleep 60")
	// Software encodes at real time, so the fallback holds the slot for 8 s.
	script := "#!/bin/sh\ncase \"$*\" in *h264_vaapi*) printf 'hardware\\n' >> " + shellQuote(fixture.invocations) +
		"\nexec sleep 60;; esac\nprintf 'software %s\\n' \"$*\" >> " + shellQuote(fixture.invocations) +
		"\nexec " + shellQuote(fixture.ffmpeg) + " -re \"$@\"\n"
	if err := os.WriteFile(fixture.wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	repository := routedRepository{newStallRepository(fixture.work)}
	service := fixture.service(t, repository, DeliveryConfig{HardwareStall: hardwarestall.New(0),
		FirstOutputDeadline: time.Second})
	if err := service.Start(context.Background(), "gpu-session"); err != nil {
		t.Fatal(err)
	}
	// Wait until the fallback runs in software and holds the slot.
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, software := fixture.runs(t); software > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the GPU session never fell back to software")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := service.Start(context.Background(), "software-session"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-repository.done:
		case <-time.After(60 * time.Second):
			t.Fatal("a session never completed: the fallback's cache promotion and the waiting software session deadlocked")
		}
	}
}

// TestViewerJoiningAFallenBackEncodeIsLabeledSoftware labels a session
// that joins a shared encode after it left the GPU, not only the sessions
// following it at that moment.
func TestViewerJoiningAFallenBackEncodeIsLabeledSoftware(t *testing.T) {
	flight := &packageFlight{clients: map[string]*packageClient{}, cancel: func() {}}
	first := &packageClient{publisher: &packagePublisher{}}
	first.publisher.session.ID = "first"
	if joined, software := flight.add(first); !joined || software {
		t.Fatalf("first join = %t, software %t", joined, software)
	}
	if sessions := flight.markSoftware(); len(sessions) != 1 || sessions[0].ID != "first" {
		t.Fatalf("sessions labeled at the fallback = %v", sessions)
	}
	late := &packageClient{publisher: &packagePublisher{}}
	late.publisher.session.ID = "late"
	if joined, software := flight.add(late); !joined || !software {
		t.Fatalf("late join = %t, software %t; want it told the encode is software", joined, software)
	}
	repository := newStallRepository(storage.PlaybackSessionWork{})
	service := &DeliveryService{repository: repository}
	service.labelSoftware("late")
	if _, _, executors := repository.snapshot(); !slices.Equal(executors, []string{"software"}) {
		t.Fatalf("late session executors = %v", executors)
	}
}
