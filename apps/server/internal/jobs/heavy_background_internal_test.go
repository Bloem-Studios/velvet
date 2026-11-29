package jobs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type unreadableHeavyJobs struct {
	*storage.Database
	lookups []string
}

func (repository *unreadableHeavyJobs) HeavyGeneratedAssetJob(_ context.Context, id string) (bool, error) {
	repository.lookups = append(repository.lookups, id)
	return false, errors.New("could not read the heavy job")
}

type heldHeavyRunner struct {
	GeneratedAssetRunner
	heavyBackgroundRunner
}

func (heldHeavyRunner) HeavyBackgroundMode(context.Context) generatedassets.HeavyBackgroundMode {
	return generatedassets.HeavyBackgroundHeld
}

func TestHeavyJobLookupErrorBacksOffAndRateLimitsWarnings(t *testing.T) {
	repository := &unreadableHeavyJobs{}
	service, err := New(repository)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	service.SetGeneratedAssetRunner(heldHeavyRunner{})
	var warnings bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&warnings, nil)))
	defer slog.SetDefault(previous)

	launch := func(id string) {
		t.Helper()
		service.launchInLane(storage.Job{ID: id, LibraryID: "library",
			Type: storage.JobTypeGeneratedAsset, Status: storage.JobQueued}, laneGeneratedAsset)
		service.waiters.Wait()
	}
	launch("first")
	launch("first")
	launch("second")
	if got := strings.Join(repository.lookups, ","); got != "first,second" {
		t.Fatalf("runnable jobs looked up during backoff = %s", got)
	}
	if output := warnings.String(); strings.Count(output, "job claim deferred") != 1 ||
		!strings.Contains(output, "could not read the heavy job") {
		t.Fatalf("claim deferral warnings = %s", output)
	}
	select {
	case <-service.laneRefill:
	case <-time.After(deferredClaimBackoff + 2*time.Second):
		t.Fatal("backoff expiry did not wake the lane")
	}
	launch("first")
	if got := strings.Join(repository.lookups, ","); got != "first,second,first" {
		t.Fatalf("runnable jobs looked up after backoff = %s", got)
	}
}
