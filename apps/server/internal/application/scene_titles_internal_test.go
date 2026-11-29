package application

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Startup never waits for the provider scene title reconciliation: it runs in
// a background loop, which Close stops (scene-title-consistency-20261109).
// Before, a large library could time startup out inside that one step.
//
// The storage pass itself is held as it starts, wherever it is called from,
// so a call made during startup, even on an empty database, keeps startup
// from returning and fails the test.
func TestStartupDoesNotWaitForProviderSceneTitles(t *testing.T) {
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	storage.HoldSceneTitleReconciliationForTest(t, func() {
		entered <- struct{}{}
		<-release
	})
	released := false
	releaseOnce := func() {
		if !released {
			released = true
			close(release)
		}
	}
	t.Cleanup(releaseOnce)

	recorded := recordLifetimes("", nil)
	started := make(chan error, 1)
	var app *Application
	go func() {
		var err error
		app, err = newApplication(context.Background(), applicationConfiguration(t), buildinfo.Info{Version: "test"},
			Options{}, recorded.life)
		started <- err
	}()
	select {
	case err := <-started:
		if err != nil {
			t.Fatalf("start application: %v", err)
		}
	case <-time.After(20 * time.Second):
		releaseOnce()
		t.Fatal("startup waited for the provider scene title reconciliation")
	}
	if !slices.Contains(recorded.started, "reconcile provider scene titles") {
		t.Fatalf("startup did not own the reconciliation loop: %v", recorded.started)
	}
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the reconciliation loop never ran")
	}
	releaseOnce()
	closed := make(chan error, 1)
	go func() { closed <- app.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close application: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Close did not stop the reconciliation loop")
	}
}
