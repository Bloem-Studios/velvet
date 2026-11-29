package httpapi

import (
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The policy check sees the delivered total (video plus the
// audio allowance) of a conversion, and an unknown source bitrate uses the
// planned output rather than the source's envelope.
func TestDeliveredPlaybackEnvelopeUsesThePlannedTotal(t *testing.T) {
	converted := storage.PlaybackSession{RenditionWidth: 7680, RenditionHeight: 3840, Bitrate: 0,
		StreamPlanJSON: `{"video":{"action":"transcode"},"expectedWidth":3840,"expectedHeight":1920,` +
			`"expectedBitrate":19360000,"expectedAudioBitrate":640000}`}
	width, height, bitrate := deliveredPlaybackEnvelope(converted)
	if width != 3840 || height != 1920 || bitrate != 20_000_000 {
		t.Fatalf("converted envelope = %dx%d %d", width, height, bitrate)
	}
	unknownBitrate := storage.PlaybackSession{RenditionWidth: 7680, RenditionHeight: 3840,
		StreamPlanJSON: `{"video":{"action":"transcode"},"expectedWidth":3840,"expectedHeight":1920}`}
	if width, height, bitrate := deliveredPlaybackEnvelope(unknownBitrate); width != 3840 || height != 1920 || bitrate != 0 {
		t.Fatalf("unknown-bitrate envelope = %dx%d %d", width, height, bitrate)
	}
	copied := storage.PlaybackSession{RenditionWidth: 7680, RenditionHeight: 3840, Bitrate: 90_000_000,
		StreamPlanJSON: `{"video":{"action":"copy"},"expectedWidth":7680,"expectedHeight":3840}`}
	if width, _, bitrate := deliveredPlaybackEnvelope(copied); width != 7680 || bitrate != 90_000_000 {
		t.Fatalf("copied envelope = %d %d", width, bitrate)
	}
}

func TestXRModeConstrainsAdvertisedViewModes(t *testing.T) {
	theater, ok := constrainXRViewModes("theater", []string{"immersive", "viewport_2d"})
	if !ok || len(theater) != 1 || theater[0] != "viewport_2d" {
		t.Fatalf("theater request retained immersive capability: %#v, %t", theater, ok)
	}
	legacy, ok := constrainXRViewModes("", []string{"immersive"})
	if !ok || len(legacy) != 0 {
		t.Fatalf("legacy request could select immersive playback: %#v, %t", legacy, ok)
	}
	immersive, ok := constrainXRViewModes("mixed_reality", []string{"immersive", "viewport_2d"})
	if !ok || len(immersive) != 1 || immersive[0] != "immersive" {
		t.Fatalf("mixed-reality request was not constrained to immersive: %#v, %t", immersive, ok)
	}
	if _, ok := constrainXRViewModes("immersive", []string{"viewport_2d"}); ok {
		t.Fatal("immersive request accepted a client without immersive capability")
	}
}
