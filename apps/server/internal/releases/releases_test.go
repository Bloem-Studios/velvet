package releases

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// fakePorts is the release source and release following in memory.
type fakePorts struct {
	fetchDeadline time.Duration
	fetched       []string
	fetchErr      error
	job           *Job
	completed     []Result
	calls         []string
}

func (f *fakePorts) PerformerReleaseSourceReady(context.Context) bool { return true }
func (f *fakePorts) FetchPerformerReleases(ctx context.Context, actorID string) (Result, error) {
	f.calls = append(f.calls, "fetch")
	deadline, _ := ctx.Deadline()
	f.fetchDeadline = time.Until(deadline)
	f.fetched = append(f.fetched, actorID)
	if f.fetchErr != nil {
		return Result{}, f.fetchErr
	}
	return Result{Outcome: "ok", Items: []Entry{}}, nil
}
func (f *fakePorts) InvokeReleaseFollowing(context.Context, string, string, Command) (Snapshot, error) {
	return Snapshot{}, nil
}
func (f *fakePorts) TakeDueReleaseCheck(context.Context, time.Time) (*Job, error) {
	f.calls = append(f.calls, "due")
	return f.job, nil
}
func (f *fakePorts) CompleteReleaseCheck(_ context.Context, _ time.Time, _ *Job, result Result) error {
	f.calls = append(f.calls, "complete")
	f.completed = append(f.completed, result)
	return nil
}

func newTestService(ports *fakePorts) *Service { return New(ports, ports, "") }

// The outbound performer-release source fetch keeps its 30-second budget,
// even when the caller allows longer.
func TestSourceFetchHasThirtySeconds(t *testing.T) {
	ports := &fakePorts{}
	service := newTestService(ports)
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	if _, err := service.Fetch(ctx, "ActorA"); err != nil {
		t.Fatal(err)
	}
	if ports.fetchDeadline > 30*time.Second || ports.fetchDeadline < 29*time.Second {
		t.Fatalf("source fetch deadline %s, want 30s", ports.fetchDeadline)
	}
}

// Poll takes one due job, fetches its source actor and completes it; a
// source failure completes the job with a typed failure.
func TestPollCompletesOneDueJob(t *testing.T) {
	job := &Job{ActorID: strings.Repeat("a", 64), FollowID: "performer-1", SourceActorID: "ActorA", Lease: "lease-1"}
	ports := &fakePorts{job: job, fetchErr: errors.New("source down")}
	if err := newTestService(ports).Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(ports.calls, ",") != "due,fetch,complete" || ports.fetched[0] != "ActorA" {
		t.Fatalf("calls %v fetched %v", ports.calls, ports.fetched)
	}
	if got := ports.completed[0]; got.Outcome != "failed" || got.Failure == nil || got.Failure.Code != "plugin_unavailable" || got.Items == nil {
		t.Fatalf("completed with %#v", got)
	}
	idle := &fakePorts{}
	if err := newTestService(idle).Poll(context.Background()); err != nil || strings.Join(idle.calls, ",") != "due" {
		t.Fatalf("idle poll: %v %v", err, idle.calls)
	}
}
