package playback

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

type benchmarkDeliveryStarter struct{}

func (benchmarkDeliveryStarter) Start(context.Context, string) error { return nil }

type benchmarkCapabilities struct{}

func (benchmarkCapabilities) GeneratedAssetCapabilities(context.Context) ([]generatedassets.Capability, error) {
	return nil, nil
}

// BenchmarkPlaybackSessionCreation measures the session-creation decision
// path without FFmpeg: canonical graph load, capability negotiation across a
// flat and a VR presentation, candidate scoring, and the opaque session record
// write. Delivery start is a no-op.
func BenchmarkPlaybackSessionCreation(b *testing.B) {
	ctx := context.Background()
	database, sceneID := seedPlaybackBenchmarkScene(b)
	service := New(database, benchmarkCapabilities{})
	service.SetDelivery(benchmarkDeliveryStarter{})
	request := Request{OwnerSubjectDigest: storage.SubjectDigest("bench-user"), ClientXRMode: "theater",
		Capabilities: ClientCapabilities{Containers: []string{"mp4", "mov", "hls"}, VideoCodecs: []string{"h264", "hevc"},
			AudioCodecs: []string{"aac", "opus"}, SubtitleFormats: []string{"webvtt"}, MaxWidth: 3840, MaxHeight: 2160,
			MaxBitrate: 40_000_000, AllowRemux: true, AllowTranscode: true,
			DevicePresentationClass: DevicePresentationTheaterOnly}}
	plan, err := service.Resolve(ctx, sceneID, request)
	if err != nil || plan.SessionID == "" {
		b.Fatalf("warm playback plan = %#v, %v", plan, err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := service.Resolve(ctx, sceneID, request); err != nil {
			b.Fatal(err)
		}
	}
}

func seedPlaybackBenchmarkScene(b *testing.B) (*storage.Database, string) {
	b.Helper()
	ctx := context.Background()
	root := b.TempDir()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(b)})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Playback benchmark"})
	if err != nil {
		b.Fatal(err)
	}
	mediaRoot := filepath.Join(root, "media")
	if err := os.MkdirAll(mediaRoot, 0o750); err != nil {
		b.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Local", Kind: storage.LibrarySourceKindFilesystem, Locator: mediaRoot, Enabled: true})
	if err != nil {
		b.Fatal(err)
	}
	observed := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	files := []storage.ObservedFile{}
	for index, name := range []string{"flat-4k.mp4", "flat-1080.mp4", "vr.mkv"} {
		files = append(files, storage.ObservedFile{LibraryID: library.ID, SourceID: source.ID, RelativePath: name,
			SHA256: strings.Repeat(string(rune('a'+index)), 64), Size: int64(index + 1), ModifiedAt: observed,
			ObservedAt: observed, SkipInspection: true})
	}
	if err := database.CommitObservedFiles(ctx, files); err != nil {
		b.Fatal(err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil {
		b.Fatal(err)
	}
	blobs := map[string]string{}
	for _, location := range locations {
		blobs[location.RelativePath] = location.BlobID
	}
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "Playback benchmark scene",
		Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: []storage.CreatePresentationParams{
			{Kind: "flat", Projection: "rectilinear", StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{
					{BlobID: blobs["flat-4k.mp4"], Label: "4K", Container: "mp4", VideoCodec: "h264", AudioCodec: "aac",
						Width: 3840, Height: 2160, Bitrate: 18_000_000, DurationMS: 1_800_000},
					{BlobID: blobs["flat-1080.mp4"], Label: "1080p", Container: "mp4", VideoCodec: "h264", AudioCodec: "aac",
						Width: 1920, Height: 1080, Bitrate: 8_000_000, DurationMS: 1_800_000},
				}},
			{Kind: "vr180", Projection: "equirectangular_180", StereoLayout: "side_by_side", EyeOrder: "left_first",
				FlatViewMode: "viewport", HorizontalFOV: 180, VerticalFOV: 180,
				Renditions: []storage.CreateRenditionParams{{BlobID: blobs["vr.mkv"], Label: "VR", Container: "mkv",
					VideoCodec: "hevc", AudioCodec: "aac", Width: 3840, Height: 3840, Bitrate: 24_000_000, DurationMS: 1_800_000}}},
		}}},
	})
	if err != nil {
		b.Fatal(err)
	}
	return database, graph.Scene.ID
}
