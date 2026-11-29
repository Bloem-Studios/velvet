package generatedassets

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/coverpick"
)

// frameOf writes a 160x90 JPEG of fill to path.
func frameOf(t *testing.T, path string, fill func(x, y int) color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 160, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 160; x++ {
			img.SetRGBA(x, y, fill(x, y))
		}
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := jpeg.Encode(file, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
}

func blackFrame(int, int) color.RGBA { return color.RGBA{4, 4, 4, 255} }

func detailedFrame(x, y int) color.RGBA {
	detail := uint8((x*37 + y*91 + (x*y)%53) % 70)
	if x < 80 {
		return color.RGBA{170 + detail/2, 90 + detail, 70, 255}
	}
	return color.RGBA{60 + detail, 120 + detail/2, 180 - detail, 255}
}

// meanLuma is the mean luma of the JPEG at path.
func meanLuma(t *testing.T, path string) float64 {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	frame, err := jpeg.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	var sum float64
	bounds := frame.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, _ := frame.At(x, y).RGBA()
			sum += 0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(b>>8)
		}
	}
	return sum / float64(bounds.Dx()*bounds.Dy())
}

// The last-resort cover frame is the picker's best
// candidate: black frames are dropped, a frame it cannot grab is skipped,
// and when every one is dropped there is no pick, for the fallback frame.
func TestPickFrameKeepsTheBestCandidate(t *testing.T) {
	directory := t.TempDir()
	output := filepath.Join(directory, "cover.jpg")
	fills := map[int64]func(int, int) color.RGBA{1_000: blackFrame, 4_000: detailedFrame, 7_000: blackFrame}
	grabbed := []int64{}
	picked, err := pickFrame(context.Background(), directory, output, []int64{1_000, 4_000, 7_000, 9_000}, 10_000,
		func(_ context.Context, timestampMS int64, path string) (bool, error) {
			grabbed = append(grabbed, timestampMS)
			fill, ok := fills[timestampMS]
			if !ok {
				return false, nil // past the last keyframe
			}
			frameOf(t, path, fill)
			return true, nil
		})
	if err != nil || !picked {
		t.Fatalf("pick = %t, %v; want the detailed frame", picked, err)
	}
	if len(grabbed) != 4 {
		t.Fatalf("grabbed %v; want every candidate tried", grabbed)
	}
	if luma := meanLuma(t, output); luma < 60 {
		t.Fatalf("picked a frame of mean luma %.1f; want the detailed one", luma)
	}

	black := filepath.Join(directory, "black.jpg")
	picked, err = pickFrame(context.Background(), directory, black, []int64{2_000, 5_000}, 10_000,
		func(_ context.Context, _ int64, path string) (bool, error) {
			frameOf(t, path, blackFrame)
			return true, nil
		})
	if err != nil || picked {
		t.Fatalf("pick of black frames only = %t, %v; want none, for the fallback", picked, err)
	}
	if _, err := os.Stat(black); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a pick of none wrote the output: %v", err)
	}

	failure := errors.New("decoder stalled")
	if _, err := pickFrame(context.Background(), directory, output, []int64{2_000}, 10_000,
		func(context.Context, int64, string) (bool, error) { return false, failure }); !errors.Is(err, failure) {
		t.Fatalf("a failed grab = %v; want it to end the pick", err)
	}
}

// Through FFmpeg, a video that opens on black gets its cover from
// the picture, not the black frames; an all-black one still gets the
// fallback frame.
func TestFFmpegGeneratorPicksTheLastResortCoverFrame(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is not installed")
	}
	root := t.TempDir()
	input := filepath.Join(root, "opens-black.mp4")
	command := exec.Command(ffmpegPath, "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "color=c=black:size=160x90:rate=5:duration=6",
		"-f", "lavfi", "-i", "testsrc=size=160x90:rate=5:duration=4",
		"-filter_complex", "[0:v][1:v]concat=n=2:v=1:a=0", "-pix_fmt", "yuv420p", "-y", input)
	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("create video: %v: %s", err, combined)
	}
	output := filepath.Join(root, "cover.jpg")
	params := GenerateThumbnailParams{AssetType: "thumbnail", Width: 160, Height: 90, TimestampMS: 2_000,
		PickFromMS: []int64{1_000, 2_333, 3_666, 5_000, 6_333, 7_666, 9_000}, PickDurationMS: 10_000}
	if err := (ffmpegGenerator{path: ffmpegPath}).Generate(context.Background(), input, output, params); err != nil {
		t.Fatalf("generate picked cover: %v", err)
	}
	if err := validateThumbnail(output, params); err != nil {
		t.Fatalf("validate picked cover: %v", err)
	}
	if luma := meanLuma(t, output); luma < 40 {
		t.Fatalf("picked cover has mean luma %.1f; want a frame of the picture, not the black opening", luma)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 {
		t.Fatalf("left behind %v, %v; want only the video and the cover", entries, err)
	}

	allBlack := filepath.Join(root, "all-black.mp4")
	command = exec.Command(ffmpegPath, "-nostdin", "-v", "error", "-f", "lavfi", "-i",
		"color=c=black:size=160x90:rate=5:duration=10", "-pix_fmt", "yuv420p", "-y", allBlack)
	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("create video: %v: %s", err, combined)
	}
	fallback := filepath.Join(root, "fallback.jpg")
	if err := (ffmpegGenerator{path: ffmpegPath}).Generate(context.Background(), allBlack, fallback, params); err != nil {
		t.Fatalf("generate fallback cover: %v", err)
	}
	if err := validateThumbnail(fallback, params); err != nil {
		t.Fatalf("validate fallback cover: %v", err)
	}
}

// A 6 s clip that opens on 2 s of
// black gets its cover from the picture, from the short video's candidates,
// not the black 20% frame.
func TestFFmpegGeneratorPicksAShortClipsCoverFrame(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is not installed")
	}
	root := t.TempDir()
	input := filepath.Join(root, "short.mp4")
	command := exec.Command(ffmpegPath, "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "color=c=black:size=160x90:rate=5:duration=2",
		"-f", "lavfi", "-i", "testsrc=size=160x90:rate=5:duration=4",
		"-filter_complex", "[0:v][1:v]concat=n=2:v=1:a=0", "-pix_fmt", "yuv420p", "-y", input)
	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("create video: %v: %s", err, combined)
	}
	output := filepath.Join(root, "cover.jpg")
	params := GenerateThumbnailParams{AssetType: "thumbnail", Width: 160, Height: 90, TimestampMS: 1_200,
		PickFromMS: coverpick.CandidateTimestamps(6_000), PickDurationMS: 6_000}
	if err := (ffmpegGenerator{path: ffmpegPath}).Generate(context.Background(), input, output, params); err != nil {
		t.Fatalf("generate short clip cover: %v", err)
	}
	if luma := meanLuma(t, output); luma < 40 {
		t.Fatalf("short clip cover has mean luma %.1f; want a frame of the picture, not the black opening", luma)
	}
}
