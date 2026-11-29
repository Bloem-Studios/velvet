package httpapi

import (
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/playback"
)

// TestPanickingMediaResponseEndsItsStreamingMark makes a media handler panic
// mid-response, as a broken HLS resource or a writer failure would, and
// requires the streaming monitor to forget it: a leaked mark would hold the
// pHash backfill to its streaming limit forever.
func TestPanickingMediaResponseEndsItsStreamingMark(t *testing.T) {
	monitor := playback.NewStreamingMonitor(playback.DefaultStreamingWindow)
	handler := &Handler{streaming: monitor}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the media handler did not panic")
			}
		}()
		handler.serveMedia(func() {
			if monitor.InFlight() != 1 {
				t.Errorf("in flight while serving = %d, want 1", monitor.InFlight())
			}
			panic("segment writer failed")
		})
	}()
	if monitor.InFlight() != 0 {
		t.Fatalf("a panicking media response left %d responses in flight", monitor.InFlight())
	}
}
