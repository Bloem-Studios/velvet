package generatedassets

import (
	"context"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/mediaexec"
	"github.com/Velvet-Project/velvet-server/internal/stereopreview"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestBackgroundMediaCommandsCapInputAndOutputThreads(t *testing.T) {
	generator := ffmpegGenerator{path: "ffmpeg"}
	params := GenerateThumbnailParams{Width: 320, Height: 180, Columns: 2, Rows: 2, SegmentMS: 750,
		SegmentStarts: []int64{0, 3000, 6000, 9000}}
	layout, err := stereopreview.Plan(stereopreview.Source{Width: 640, Height: 320,
		Projection: "equirectangular_180", StereoLayout: "side_by_side"}, stereopreview.MinEyeSize, 90)
	if err != nil {
		t.Fatal(err)
	}
	params.Stereo = &layout
	commands := map[string][]string{
		"pHash fast":          stashPHashFrameArgs(generator, "input", 1, false, 0),
		"pHash accurate":      stashPHashFrameArgs(generator, "input", 1, true, 0),
		"pHash variance":      stashPHashFrameArgs(generator, "input", 1, false, 1),
		"cover and thumbnail": frameArgs(generator, "input", "out.jpg", params),
		"PNG still":           stillPNGArgs("input", "out.png", params),
		"sprite frame":        spriteFrameArgs(generator, "input", "out.jpg", 1, params),
		"preview":             segmentedPreviewArgs(generator, "input", "out.mp4", params),
		"stereo preview":      stereoPreviewArgs(generator, "input", "out.mp4", params),
		"seek video":          seekVideoArgs(generator, "input", "out.mp4", params),
	}
	ctx := WithBackgroundMedia(t.Context())
	for name, arguments := range commands {
		t.Run(name, func(t *testing.T) {
			got := mediaexec.FFmpeg(ctx, "ffmpeg", arguments...).Args
			limit, decoders := 0, 0
			for index, option := range got[:len(got)-1] {
				switch option {
				case "-threads":
					limit, _ = strconv.Atoi(got[index+1])
				case "-i":
					if limit <= 0 {
						t.Fatalf("input has no explicit limit: %q", got)
					}
					decoders += limit
					limit = 0
				}
			}
			if decoders < 1 || decoders > 4 || limit < 1 || limit > 4 {
				t.Fatalf("decoder limit %d, encoder limit %d: %q", decoders, limit, got)
			}
			if name == "pHash variance" && decoders != 1 {
				t.Fatalf("variance pass must keep one decoder thread, got %d", decoders)
			}
		})
	}
	probe := mediaexec.FFprobe(ctx, "ffprobe", stashProbeArgs(9, "input")...).Args
	if len(probe) < 5 || probe[3] != "-threads" || probe[4] != "4" {
		t.Fatalf("probe threads not capped: %q", probe)
	}
}

func TestBackgroundPreviewBatchesPreservePlayableCuts(t *testing.T) {
	ffmpeg := requireTool(t, "VELVET_FFMPEG_PATH", "ffmpeg")
	ffprobe := requireTool(t, "VELVET_FFPROBE_PATH", "ffprobe")
	generator := ffmpegGenerator{path: ffmpeg, probePath: ffprobe}
	input := filepath.Join("../stashparity/testdata/fixtures", "long-gop-h264.mp4")
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetPreview), Width: 320, Height: 180,
		SegmentStarts: []int64{1000, 4000, 8000, 12000, 16000, 20000}, SegmentMS: 750,
		WindowedPreview: true}
	length := func(ctx context.Context) float64 {
		t.Helper()
		out := filepath.Join(t.TempDir(), "preview.mp4")
		if err := generator.Generate(ctx, input, out, params); err != nil {
			t.Fatal(err)
		}
		output, err := mediaexec.FFprobe(t.Context(), ffprobe, "-v", "error", "-show_entries", "format=duration",
			"-of", "csv=p=0", out).Output()
		if err != nil {
			t.Fatal(err)
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
		if err != nil {
			t.Fatalf("preview duration = %q: %v", output, err)
		}
		return value
	}
	reference := length(t.Context())
	for _, limit := range []int{1, 4} {
		if value := length(mediaexec.WithThreadLimit(t.Context(), limit)); math.Abs(value-reference) > 0.38 {
			t.Errorf("joined preview with %d threads runs %.3f seconds, uncapped %.3f seconds", limit, value, reference)
		}
	}
}
