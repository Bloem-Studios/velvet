package playback

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
)

// stallAfterTwoSegments makes the fake hardware encoder write the first
// 4 s (two segments) of its input as a real HLS run, then hang without
// exiting, as a GPU that wedges mid-stream does.
func stallAfterTwoSegments(ffmpeg string) string {
	return "prev=''; for argument in \"$@\"; do [ \"$prev\" = '-i' ] && input=\"$argument\"; prev=\"$argument\"; done\n" +
		shellQuote(ffmpeg) + " -v error -nostdin -y -i \"$input\" -t 4 -map 0:v:0 -c:v libx264 -preset ultrafast " +
		"-force_key_frames 'expr:gte(t,n_forced*2)' -an -f hls -hls_time 2 -hls_playlist_type event " +
		"-hls_segment_type fmp4 -hls_flags independent_segments+temp_file -hls_fmp4_init_filename init.mp4 " +
		"-hls_segment_filename 'segment-%06d.m4s' media.m3u8\nexec sleep 60\n"
}

// awaitSegments reads publications until segment sequence want is
// published, calling fetch for every published segment.
func awaitSegments(t *testing.T, repository *stallRepository, want int, fetch func(int)) {
	t.Helper()
	seen := map[int]bool{}
	deadline := time.After(20 * time.Second)
	for !seen[want] {
		select {
		case resources := <-repository.published:
			for _, resource := range resources {
				if resource.Kind == "segment" {
					seen[resource.SequenceNumber] = true
					if fetch != nil {
						fetch(resource.SequenceNumber)
					}
				}
			}
		case <-deadline:
			t.Fatalf("segment %d was never published", want)
		}
	}
}

// keepPolling reloads the media playlist for sessionID every 200 ms, as a
// waiting player does, until the test ends.
func keepPolling(t *testing.T, demand *DemandTracker, sessionID string) {
	t.Helper()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				demand.PlaylistRequested(sessionID)
			}
		}
	}()
}

// TestMidStreamStallEndsTheSessionForARestart is the mid-stream
// acceptance: a hardware run that stops after two segments, while its
// viewer waits at the live edge, is killed, pauses its device, and ends the
// session as playback_restart_required, so the client starts a new session
// at its position. Nothing is joined onto the published segments.
func TestMidStreamStallEndsTheSessionForARestart(t *testing.T) {
	fixture := newStallFixture(t, "")
	fixture = newStallFixture(t, stallAfterTwoSegments(fixture.ffmpeg))
	repository := newStallRepository(fixture.work)
	breaker := hardwarestall.New(0)
	demand := NewDemandTracker()
	recorder := &capabilityResultRecorderStub{}
	service := fixture.service(t, repository, DeliveryConfig{CapabilityResults: recorder, HardwareStall: breaker,
		Demand: demand, FirstOutputDeadline: 10 * time.Second, StallWindow: time.Second})
	if err := service.Start(context.Background(), "midstream-session"); err != nil {
		t.Fatal(err)
	}
	keepPolling(t, demand, "midstream-session")
	// The viewer fetches every segment as soon as it is published: it waits
	// at the live edge.
	awaitSegments(t, repository, 2, func(sequence int) { demand.SegmentRequested("midstream-session", sequence) })
	if code := awaitFailure(t, repository, 20*time.Second); code != RestartRequiredCode {
		t.Fatalf("failure code = %q; want %s", code, RestartRequiredCode)
	}
	if hardware, software := fixture.runs(t); hardware != 1 || software != 0 {
		t.Fatalf("runs = %d hardware, %d software; want the GPU run only", hardware, software)
	}
	state := breaker.State()
	if !breaker.Open(intelNode) || state.LastPlaybackStall == nil || state.LastPlaybackStall.Stage != hardwarestall.StageMidStream ||
		state.LastPlaybackStall.SessionID != "midstream-session" {
		t.Fatalf("breaker after a mid-stream stall = %+v", state)
	}
	if !slices.Equal(recorder.keys, []string{"vaapi-tuple"}) || recorder.succeeded[0] {
		t.Fatalf("capability results = %v %v; want one failure", recorder.keys, recorder.succeeded)
	}
	select {
	case <-repository.done:
		t.Fatal("a stalled session was completed")
	default:
	}
}

// TestPausedViewerIsNeverCountedAsAStall is the paused-viewer acceptance:
// a hardware run that has segments its viewer has not fetched yet (the
// viewer paused, or the run is ahead of it) is not stalled, however long it
// goes without a new segment. Once the viewer reaches the edge and keeps
// waiting there for a stall window, it is.
func TestPausedViewerIsNeverCountedAsAStall(t *testing.T) {
	fixture := newStallFixture(t, "")
	fixture = newStallFixture(t, stallAfterTwoSegments(fixture.ffmpeg))
	repository := newStallRepository(fixture.work)
	breaker := hardwarestall.New(0)
	demand := NewDemandTracker()
	service := fixture.service(t, repository, DeliveryConfig{HardwareStall: breaker, Demand: demand,
		FirstOutputDeadline: 10 * time.Second, StallWindow: time.Second})
	if err := service.Start(context.Background(), "paused-session"); err != nil {
		t.Fatal(err)
	}
	keepPolling(t, demand, "paused-session")
	// The viewer fetched the first segment and paused with the second one
	// still unfetched.
	awaitSegments(t, repository, 2, func(sequence int) {
		if sequence == 1 {
			demand.SegmentRequested("paused-session", 1)
		}
	})
	time.Sleep(4 * time.Second)
	if breaker.Open(intelNode) {
		t.Fatal("a paused viewer was counted as a stall")
	}
	if status, failures, _ := repository.snapshot(); status != "running" || failures != 0 {
		t.Fatalf("session %s with %d failures while paused", status, failures)
	}
	// The viewer resumes and reaches the live edge; now a stall counts.
	demand.SegmentRequested("paused-session", 2)
	if code := awaitFailure(t, repository, 20*time.Second); code != RestartRequiredCode || !breaker.Open(intelNode) {
		t.Fatalf("after the viewer reached the edge: code %q, breaker open %t", code, breaker.Open(intelNode))
	}
}

// TestDemandTrackerCountsOnlyAViewerStillWaitingAtTheEdge covers the demand
// rule: a viewer waits at the edge while its latest segment request is the
// newest segment and it keeps asking (segments or playlist reloads). A seek
// back or silence (a pause) clears it.
func TestDemandTrackerCountsOnlyAViewerStillWaitingAtTheEdge(t *testing.T) {
	start := time.Date(2026, 11, 13, 6, 4, 0, 0, time.UTC)
	now := start
	demand := NewDemandTracker()
	demand.now = func() time.Time { return now }
	recent := 30 * time.Second
	waiting := func(segments int) (time.Time, bool) {
		return demand.waitingAt([]string{"b", "a"}, segments, now, recent)
	}
	if _, ok := waiting(1); ok {
		t.Fatal("a viewer that fetched nothing waits at the edge")
	}
	demand.SegmentRequested("a", 1)
	now = now.Add(time.Second)
	demand.SegmentRequested("a", 2)
	if _, ok := waiting(3); ok {
		t.Fatal("a viewer with a segment to fetch waits at the edge")
	}
	if since, ok := waiting(2); !ok || !since.Equal(start.Add(time.Second)) {
		t.Fatalf("at the edge: waiting %t since %s", ok, since)
	}
	// Fetch N, keep reloading the playlist: still waiting since the fetch.
	now = now.Add(25 * time.Second)
	demand.PlaylistRequested("a")
	now = now.Add(20 * time.Second)
	if since, ok := waiting(2); !ok || !since.Equal(start.Add(time.Second)) {
		t.Fatalf("polling at the edge: waiting %t since %s", ok, since)
	}
	// Fetch N, then pause: silence past the window clears it.
	now = now.Add(31 * time.Second)
	if _, ok := waiting(2); ok {
		t.Fatal("a silent (paused) viewer still waits at the edge")
	}
	// Fetch N, then seek back: a lower request clears it at once.
	demand.SegmentRequested("a", 2)
	if _, ok := waiting(2); !ok {
		t.Fatal("a viewer back at the edge is not waiting")
	}
	demand.SegmentRequested("a", 1)
	if _, ok := waiting(2); ok {
		t.Fatal("a viewer that seeked back still waits at the edge")
	}
	var none *DemandTracker
	none.SegmentRequested("a", 1)
	none.PlaylistRequested("a")
	if _, ok := none.waitingAt([]string{"a"}, 1, now, recent); ok {
		t.Fatal("a nil tracker reported a waiting viewer")
	}
}

// TestFailedSoftwareFallbackAsksTheClientToRestart: when the software run
// that replaces a stalled GPU run fails too, the session ends as
// playback_restart_required rather than a generic failure, so the client
// retries.
func TestFailedSoftwareFallbackAsksTheClientToRestart(t *testing.T) {
	fixture := newStallFixture(t, "exec sleep 60")
	script := "#!/bin/sh\ncase \"$*\" in *h264_vaapi*) printf 'hardware\\n' >> " + shellQuote(fixture.invocations) +
		"\nexec sleep 60;; esac\nprintf 'software %s\\n' \"$*\" >> " + shellQuote(fixture.invocations) + "\nexit 1\n"
	if err := os.WriteFile(fixture.wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	repository := newStallRepository(fixture.work)
	service := fixture.service(t, repository, DeliveryConfig{HardwareStall: hardwarestall.New(0),
		FirstOutputDeadline: time.Second})
	if err := service.Start(context.Background(), "doubly-failed"); err != nil {
		t.Fatal(err)
	}
	if code := awaitFailure(t, repository, 20*time.Second); code != RestartRequiredCode {
		t.Fatalf("failure code = %q; want %s", code, RestartRequiredCode)
	}
}

func TestLiveEdgeStallUsesTheStartupWindowUntilTheSecondSegment(t *testing.T) {
	for _, count := range []int{1, 2} {
		t.Run(map[int]string{1: "first segment", 2: "midstream"}[count], func(t *testing.T) {
			start := time.Now()
			now := start
			demand := NewDemandTracker()
			demand.now = func() time.Time { return now }
			watch, publisher := heldWatch(t, start)
			publisher.started = true
			watch.firstOutput, watch.window, watch.demand = 10*time.Second, 30*time.Second, demand
			if err := os.WriteFile(filepath.Join(publisher.raw, "media.m3u8"),
				[]byte(strings.Repeat("#EXTINF:2.0,\n", count)), 0o600); err != nil {
				t.Fatal(err)
			}
			publisher.session.ID = "startup"
			demand.SegmentRequested("startup", count)
			if stall := watch.check(now); stall != nil {
				t.Fatalf("stalled before waiting: %v", stall)
			}
			now = start.Add(10 * time.Second)
			demand.PlaylistRequested("startup")
			stall := watch.check(now)
			if (stall != nil) != (count == 1) {
				t.Fatalf("stall at 10s with %d published segments: %v", count, stall)
			}
			now = start.Add(30 * time.Second)
			demand.PlaylistRequested("startup")
			if count == 2 && watch.check(now) == nil {
				t.Fatal("midstream stall did not trigger after 30s")
			}
		})
	}
}
