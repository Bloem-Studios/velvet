package generatedassets

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A clip thumbnail is an ordinary thumbnail asset, so it goes
// through the shared frame-grab recipe: the plan's hardware executor seeks to
// the clip's exact millisecond first, on every GPU backend, and a failed
// hardware grab falls back to software within the same attempt.
func TestClipThumbnailUsesTheSharedFrameGrabWithSoftwareFallback(t *testing.T) {
	captureWarnings(t)
	for _, backend := range []struct{ name, hwaccel, device string }{
		{"vaapi", "vaapi", "/dev/dri/renderD128"},
		{"cuda", "cuda", "0"},
		{"qsv", "qsv", "/dev/dri/renderD129"},
		{"videotoolbox", "videotoolbox", ""},
		{"v4l2m2m", "v4l2m2m", "/dev/video10"},
	} {
		t.Run(backend.name, func(t *testing.T) {
			mediaRoot := t.TempDir()
			if err := os.WriteFile(filepath.Join(mediaRoot, "scene.mp4"), []byte("media"), 0o600); err != nil {
				t.Fatal(err)
			}
			ffmpeg, calls := fakeFrameFFmpeg(t, "exit 1\n")
			repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
				Asset: storage.GeneratedAsset{ID: "clip-thumbnail", Type: "thumbnail",
					Parameters: []byte(`{"width":640,"height":360,"timestampMs":83251,"recipeVersion":"` +
						storage.ClipThumbnailRecipeVersion + `"}`)},
				Locations:  []storage.InspectionLocation{{SourceRoot: mediaRoot, RelativePath: "scene.mp4"}},
				StorageKey: "clip-thumbnail.jpg",
			}}
			planner := staticPlanner{executors: []PlannedExecutor{
				{Name: backend.name, Generator: ffmpegGenerator{path: ffmpeg, hwaccel: backend.hwaccel, device: backend.device}},
				{Name: "software", Generator: generatedAssetGeneratorStub{payload: []byte("jpeg")}},
			}}
			service := NewWithPlanner(repository, Config{PersistentRoot: t.TempDir()}, planner)
			asset, err := service.Run(context.Background(), "clip-thumbnail", "job-1")
			if err != nil || asset.Status != string(storage.GeneratedAssetReady) || !repository.completed {
				t.Fatalf("clip thumbnail = %#v, %#v, %v", asset, repository, err)
			}
			if !slices.Equal(repository.executors, []string{backend.name, "software"}) {
				t.Fatalf("executors = %v; want the %s grab, then software", repository.executors, backend.name)
			}
			logged := fakeCalls(t, calls)
			if len(logged) == 0 || !strings.HasPrefix(logged[0], "83.251 fast=1") {
				t.Fatalf("hardware grab calls = %q; want an input seek to 83.251 s", logged)
			}
		})
	}
}
