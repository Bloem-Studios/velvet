package generatedassets

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/stereopreview"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// rgb is one 8-bit colour, as FFmpeg's rawvideo rgb24 writes it.
type rgb struct{ r, g, b int }

var (
	leftOuter   = rgb{255, 0, 0}   // red
	leftCentre  = rgb{0, 255, 0}   // green
	rightOuter  = rgb{0, 0, 255}   // blue
	rightCentre = rgb{255, 255, 0} // yellow
)

func (colour rgb) ffmpeg() string { return fmt.Sprintf("0x%02X%02X%02X", colour.r, colour.g, colour.b) }

func (colour rgb) near(other rgb) bool {
	distance := func(left, right int) int {
		if left > right {
			return left - right
		}
		return right - left
	}
	return distance(colour.r, other.r) < 48 && distance(colour.g, other.g) < 48 && distance(colour.b, other.b) < 48
}

// writeStereoFixture renders a rights-cleared synthetic stereo source: the
// left eye red with a green centre, the right eye blue with a yellow centre,
// each centre exactly the crop the plan should make. A wrong eye, or a crop
// off centre, shows the other eye's or the outer colour in the preview.
func writeStereoFixture(t *testing.T, ffmpegPath, path string, source stereopreview.Source, layout stereopreview.Layout) {
	t.Helper()
	leftEye, rightEye := eyeBoxes(source)
	box := func(x, y, width, height int64, colour rgb) string {
		return fmt.Sprintf("drawbox=x=%d:y=%d:w=%d:h=%d:color=%s:t=fill", x, y, width, height, colour.ffmpeg())
	}
	filter := strings.Join([]string{
		box(leftEye.X, leftEye.Y, leftEye.Width, leftEye.Height, leftOuter),
		box(rightEye.X, rightEye.Y, rightEye.Width, rightEye.Height, rightOuter),
		box(layout.Left.X, layout.Left.Y, layout.Left.Width, layout.Left.Height, leftCentre),
		box(layout.Right.X, layout.Right.Y, layout.Right.Width, layout.Right.Height, rightCentre),
	}, ",")
	command := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi",
		"-i", fmt.Sprintf("color=c=black:s=%dx%d:r=25:d=3", source.Width, source.Height),
		"-vf", filter, "-c:v", "libx264", "-preset", "ultrafast", "-g", "25", "-pix_fmt", "yuv420p", "-y", path)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("render stereo fixture: %v (%s)", err, output)
	}
}

func eyeBoxes(source stereopreview.Source) (stereopreview.Crop, stereopreview.Crop) {
	if source.StereoLayout == "top_bottom" {
		half := source.Height / 2
		return stereopreview.Crop{Width: source.Width, Height: half}, stereopreview.Crop{Y: half, Width: source.Width, Height: half}
	}
	half := source.Width / 2
	return stereopreview.Crop{Width: half, Height: source.Height}, stereopreview.Crop{X: half, Width: half, Height: source.Height}
}

// TestStereoPreviewPacksEachEyesCentreSideBySide generates stereo previews
// of synthetic side-by-side and over-under sources for 180 and 360 with the
// real FFmpeg and checks the packed frame: its dimensions, no audio, and that
// the left half is the centre of the left eye and the right half the centre
// of the right eye.
func TestStereoPreviewPacksEachEyesCentreSideBySide(t *testing.T) {
	ffmpegPath := pinnedToolOrSkip(t, "VELVET_FFMPEG_PATH", "ffmpeg")
	ffprobePath := pinnedToolOrSkip(t, "VELVET_FFPROBE_PATH", "ffprobe")
	const eyeSize = 128
	for _, source := range []stereopreview.Source{
		{Width: 1024, Height: 512, Projection: "equirectangular_180", StereoLayout: "side_by_side"},
		{Width: 512, Height: 1024, Projection: "equirectangular_180", StereoLayout: "top_bottom"},
		{Width: 2048, Height: 512, Projection: "equirectangular_360", StereoLayout: "side_by_side"},
		{Width: 1024, Height: 1024, Projection: "equirectangular_360", StereoLayout: "top_bottom"},
		// A 3D film keeps whole 16:9 eyes: 128x72 each.
		{Width: 1024, Height: 288, Projection: "rectilinear", StereoLayout: "side_by_side"},
		{Width: 512, Height: 576, Projection: "rectilinear", StereoLayout: "top_bottom"},
	} {
		t.Run(source.Projection+"/"+source.StereoLayout, func(t *testing.T) {
			root := t.TempDir()
			layout, err := stereopreview.Plan(source, eyeSize, stereopreview.DefaultCropDegrees)
			if err != nil {
				t.Fatal(err)
			}
			input, output := filepath.Join(root, "source.mp4"), filepath.Join(root, "preview-stereo.mp4")
			writeStereoFixture(t, ffmpegPath, input, source, layout)
			params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetStereoPreview),
				Width: layout.FrameWidth(), Height: layout.FrameHeight(), SegmentMS: 750,
				SegmentStarts: []int64{0, 1_000, 2_000}, DurationMS: 2_250, Stereo: &layout}
			generator := ffmpegGenerator{path: ffmpegPath, probePath: ffprobePath}
			if err := generator.Generate(context.Background(), input, output, params); err != nil {
				t.Fatal(err)
			}
			if err := validateStereoPreview(context.Background(), output, params, ffprobePath); err != nil {
				t.Fatalf("stereo preview did not validate: %v", err)
			}
			frame := decodeFrame(t, ffmpegPath, output, int(layout.FrameWidth()), int(layout.FrameHeight()))
			// Sample each eye's middle and near its corners: every point is
			// inside the crop, so each must be that eye's centre colour.
			width, height := int(layout.EyeWidth), int(layout.EyeHeight)
			inset := 12
			for _, point := range [][2]int{{width / 2, height / 2}, {inset, inset}, {width - inset, inset},
				{inset, height - inset}, {width - inset, height - inset}} {
				if got := frame(point[0], point[1]); !got.near(leftCentre) {
					t.Fatalf("left eye at %v = %v, want the left eye's centre %v", point, got, leftCentre)
				}
				if got := frame(width+point[0], point[1]); !got.near(rightCentre) {
					t.Fatalf("right eye at %v = %v, want the right eye's centre %v", point, got, rightCentre)
				}
			}
		})
	}
}

// TestStereoPreviewRunsThroughTheGeneratedAssetPipeline runs a stereo
// preview asset as the job runner does, from the parameters storage records,
// with the real FFmpeg: it decodes on this host's first sensed GPU of any
// vendor (VideoToolbox on a Mac) or in software when there is
// none, is validated, and is published as an MP4 by that one executor.
func TestStereoPreviewRunsThroughTheGeneratedAssetPipeline(t *testing.T) {
	ffmpegPath := pinnedToolOrSkip(t, "VELVET_FFMPEG_PATH", "ffmpeg")
	ffprobePath := pinnedToolOrSkip(t, "VELVET_FFPROBE_PATH", "ffprobe")
	sourceRoot, generatedRoot, runtimeRoot := t.TempDir(), t.TempDir(), t.TempDir()
	source := stereopreview.Source{Width: 1024, Height: 512, Projection: "equirectangular_180", StereoLayout: "side_by_side"}
	layout, err := stereopreview.Plan(source, 128, stereopreview.DefaultCropDegrees)
	if err != nil {
		t.Fatal(err)
	}
	writeStereoFixture(t, ffmpegPath, filepath.Join(sourceRoot, "vr.mp4"), source, layout)
	parameters, err := json.Marshal(map[string]any{"renditionId": "rendition", "width": 256, "height": 128,
		"durationMs": 2250, "segmentCount": 3, "segmentMs": 750, "segmentStarts": []int64{200, 1100, 2100},
		"previewWindow": "seconds:10/seconds:10", "stereo": layout})
	if err != nil {
		t.Fatal(err)
	}
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "stereo", BlobID: "blob", Type: string(storage.SeekAssetStereoPreview),
			GeneratorVersion: "preview-stereo-v1", Parameters: parameters},
		Locations:  []storage.InspectionLocation{{SourceRoot: sourceRoot, RelativePath: "vr.mp4"}},
		StorageKey: "stereo.mp4"}}
	service := New(repository, Config{FFmpegPath: ffmpegPath, FFprobePath: ffprobePath, PersistentRoot: generatedRoot,
		RuntimeRoot: runtimeRoot, Timeout: time.Minute, SeekTimeout: time.Minute})
	if _, err := service.Run(context.Background(), "stereo", "job"); err != nil {
		t.Fatalf("stereo preview run: %v (executors %v)", err, repository.executors)
	}
	// The GPU publishes it only where it measured faster for this source
	// (graph_speed.go); otherwise software does, in the same attempt.
	allowed := []string{"software"}
	if candidates := service.backgroundCandidates(context.Background(), string(storage.SeekAssetStereoPreview), true); len(candidates) > 0 {
		allowed = append(allowed, candidates[0].capability.Backend)
	}
	if !repository.completed || repository.completedSize < 1 || len(repository.executors) != 1 ||
		!slices.Contains(allowed, repository.executors[0]) {
		t.Fatalf("stereo preview completion = %+v; want one executor of %v", repository, allowed)
	}
}

// decodeFrame returns the colour at a pixel of the clip's first frame.
func decodeFrame(t *testing.T, ffmpegPath, path string, width, height int) func(x, y int) rgb {
	t.Helper()
	raw := filepath.Join(filepath.Dir(path), "frame.rgb")
	command := exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-i", path, "-frames:v", "1",
		"-f", "rawvideo", "-pix_fmt", "rgb24", "-y", raw)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("decode stereo preview: %v (%s)", err, output)
	}
	pixels, err := os.ReadFile(raw)
	if err != nil || len(pixels) != width*height*3 {
		t.Fatalf("decoded frame is %d bytes, want %dx%d rgb24: %v", len(pixels), width, height, err)
	}
	return func(x, y int) rgb {
		offset := (y*width + x) * 3
		return rgb{int(pixels[offset]), int(pixels[offset+1]), int(pixels[offset+2])}
	}
}

func TestStereoPreviewArgumentsCropEachEyeOnVAAPIBeforeDownload(t *testing.T) {
	layout, err := stereopreview.Plan(stereopreview.Source{Width: 8192, Height: 4096, Projection: "equirectangular_180",
		StereoLayout: "side_by_side"}, stereopreview.DefaultEyeSize, stereopreview.DefaultCropDegrees)
	if err != nil {
		t.Fatal(err)
	}
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetStereoPreview), SegmentMS: 750,
		SegmentStarts: []int64{0, 2_000}, Stereo: &layout}
	hardware := ffmpegGenerator{path: "ffmpeg", hwaccel: "vaapi", device: "/dev/dri/renderD128"}
	arguments := strings.Join(stereoPreviewArgs(hardware, "scene.mp4", "preview.mp4", params), " ")
	left := "[l0]crop=w=2048:h=2048:x=1024:y=1024,scale_vaapi=w=480:h=480:format=nv12,hwdownload,format=nv12,setsar=1[le0]"
	right := "[r0]crop=w=2048:h=2048:x=5120:y=1024,scale_vaapi=w=480:h=480:format=nv12,hwdownload,format=nv12,setsar=1[re0]"
	if strings.Count(arguments, "-hwaccel vaapi -hwaccel_device /dev/dri/renderD128 -hwaccel_output_format vaapi -noaccurate_seek") != 2 ||
		!strings.Contains(arguments, "[0:v]trim=duration=0.750,setpts=PTS-STARTPTS,split=2[l0][r0]") ||
		!strings.Contains(arguments, left) || !strings.Contains(arguments, right) ||
		!strings.Contains(arguments, "[le0][re0]hstack=inputs=2[v0]") || !strings.Contains(arguments, "concat=n=2:v=1:a=0[v]") ||
		!strings.Contains(arguments, "-an -r 25 -c:v libx264 -preset ultrafast -pix_fmt yuv420p") {
		t.Fatalf("hardware stereo preview arguments = %s", arguments)
	}
	software := strings.Join(stereoPreviewArgs(ffmpegGenerator{path: "ffmpeg"}, "scene.mp4", "preview.mp4", params), " ")
	if strings.Contains(software, "vaapi") ||
		!strings.Contains(software, "[l1]crop=w=2048:h=2048:x=1024:y=1024,scale=480:480:flags=fast_bilinear,setsar=1[le1]") {
		t.Fatalf("software stereo preview arguments = %s", software)
	}
}

// A stereo preview decodes on the sensed VAAPI device before software, at
// the preview's background priority, like the ordinary preview.
func TestStereoPreviewPlanDecodesOnVAAPIBeforeSoftware(t *testing.T) {
	service := &Service{
		config: Config{FFmpegPath: "ffmpeg", FFprobePath: "ffprobe"},
		clip:   ffmpegGenerator{path: "ffmpeg"},
		planner: sensingPlanner{capability: Capability{
			Backend: "vaapi", DeviceID: "vaapi-abc", RuntimeSelector: "/dev/dri/renderD128",
		}, found: true},
	}
	plan := service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetStereoPreview))
	if len(plan.Executors) != 2 || plan.Executors[0].Name != "vaapi" || plan.Executors[1].Name != "software" ||
		plan.Executors[0].CapabilityKey != "vaapi:vaapi-abc:preview_stereo:ffmpeg" {
		t.Fatalf("stereo preview plan = %#v", plan.Executors)
	}
}
