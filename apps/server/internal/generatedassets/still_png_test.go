package generatedassets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// stillPNGFixture writes a source image and runs a provider studio logo
// thumbnail job over it end to end: Run, the real FFmpeg, the
// asset store. It returns the published image, the executors tried and the
// tone the job completed with.
func stillPNGFixture(t *testing.T, name string, source image.Image) (image.Image, []string, string) {
	t.Helper()
	decoded, executors, tone, _ := stillPNGRun(t, name, source)
	return decoded, executors, tone
}

// stillPNGRun is stillPNGFixture that also reports whether the job completed
// through the image-tone path.
func stillPNGRun(t *testing.T, name string, source image.Image) (image.Image, []string, string, bool) {
	t.Helper()
	return stillPNGRunWith(t, name, source,
		`{"width":640,"height":640,"timestampMs":0,"recipeVersion":"provider-studio-logo-v2","format":"png","noUpscale":true}`)
}

// stillPNGRunWith is stillPNGRun with the asset's own parameters, such as a
// studio mark's crop and square pad.
func stillPNGRunWith(t *testing.T, name string, source image.Image, parameters string) (image.Image, []string, string, bool) {
	t.Helper()
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is not installed")
	}
	ffprobePath, _ := exec.LookPath("ffprobe")
	sourceRoot, generatedRoot, runtimeRoot := t.TempDir(), t.TempDir(), t.TempDir()
	path := filepath.Join(sourceRoot, name)
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(name, ".jpg") {
		err = jpeg.Encode(file, source, &jpeg.Options{Quality: 95})
	} else {
		err = png.Encode(file, source)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(contents)
	repository := &generatedAssetRepositoryStub{work: storage.GeneratedAssetWork{
		Asset: storage.GeneratedAsset{ID: "studio-logo", Type: "thumbnail", GeneratorVersion: "thumbnail-v1",
			Parameters: []byte(parameters)},
		Locations:    []storage.InspectionLocation{{SourceRoot: sourceRoot, RelativePath: name}},
		StorageKey:   "studio-logo.png",
		SourceSHA256: hex.EncodeToString(digest[:]),
	}}
	// New, not NewWithGenerator: the real planner is there, and a PNG still
	// must not go to it.
	service := New(repository, Config{FFmpegPath: ffmpegPath, FFprobePath: ffprobePath,
		PersistentRoot: generatedRoot, RuntimeRoot: runtimeRoot, Timeout: 30 * time.Second})
	if _, err := service.Run(context.Background(), "studio-logo", "job-1"); err != nil {
		t.Fatalf("run studio logo job: %v (failed attempt %q)", err, repository.failedAttemptCode)
	}
	if !repository.completed || !strings.HasSuffix(repository.completedStorageKey, ".png") {
		t.Fatalf("studio logo completed=%v as %q; want a published .png", repository.completed,
			repository.completedStorageKey)
	}
	published, err := service.config.AssetStore.Open(context.Background(), repository.completedStorageKey)
	if err != nil {
		t.Fatal(err)
	}
	defer published.Close()
	decoded, format, err := image.Decode(published)
	if err != nil || format != "png" {
		t.Fatalf("published studio logo decoded as %q: %v; want a PNG", format, err)
	}
	return decoded, repository.executors, repository.completedTone, repository.completedWithTone
}

// whiteOnTransparent is a 327x57 logo like the reported one: opaque white
// lettering and a red mark on a transparent background whose hidden colour
// is white, which a JPEG flattens into the lettering.
func whiteOnTransparent() *image.NRGBA {
	logo := image.NewNRGBA(image.Rect(0, 0, 327, 57))
	for index := 0; index < len(logo.Pix); index += 4 {
		copy(logo.Pix[index:index+4], []byte{0xff, 0xff, 0xff, 0x00})
	}
	for y := 20; y < 40; y++ {
		for x := 40; x < 300; x++ {
			logo.SetNRGBA(x, y, color.NRGBA{0xff, 0xff, 0xff, 0xff})
		}
		for x := 5; x < 30; x++ {
			logo.SetNRGBA(x, y, color.NRGBA{0xe0, 0x2a, 0x3a, 0xff})
		}
	}
	return logo
}

func TestStudioLogoKeepsAlphaEndToEnd(t *testing.T) {
	logo, executors, tone, withTone := stillPNGRun(t, "logo.png", whiteOnTransparent())
	if !withTone || tone != storage.ImageToneLight {
		t.Fatalf("white-on-transparent logo completed with tone %q (tone path %v); want light", tone, withTone)
	}
	if len(executors) != 1 || executors[0] != "software" {
		t.Fatalf("PNG still executors = %v; want software only", executors)
	}
	// Never enlarged: a 327x57 logo stays 327x57 in a 640x640 box.
	if bounds := logo.Bounds(); bounds.Dx() != 327 || bounds.Dy() != 57 {
		t.Fatalf("studio logo is %dx%d; want its own 327x57", bounds.Dx(), bounds.Dy())
	}
	if _, _, _, alpha := logo.At(2, 2).RGBA(); alpha != 0 {
		t.Fatalf("transparent corner has alpha %d; want it kept transparent", alpha)
	}
	if red, green, blue, alpha := logo.At(100, 30).RGBA(); alpha != 0xffff || red < 0xf000 || green < 0xf000 ||
		blue < 0xf000 {
		t.Fatalf("white lettering is %d,%d,%d,%d; want opaque white", red, green, blue, alpha)
	}
	if red, green, _, alpha := logo.At(15, 30).RGBA(); alpha != 0xffff || red < 0xc000 || green > 0x4000 {
		t.Fatalf("red mark is %d,%d,%d; want opaque red", red, green, alpha)
	}
}

func TestStudioLogoFromJPEGKeepsAspectRatioWithoutCropping(t *testing.T) {
	// A JPEG original larger than the box: fitted to 640 wide, the whole
	// image kept, and opaque.
	source := image.NewRGBA(image.Rect(0, 0, 1000, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 1000; x++ {
			shade := uint8(0x20)
			if x >= 990 || y >= 190 {
				// The far edges, which a crop would drop.
				shade = 0xf0
			}
			source.Set(x, y, color.RGBA{shade, shade, shade, 0xff})
		}
	}
	logo, executors, tone, withTone := stillPNGRun(t, "logo.jpg", source)
	if !withTone || tone != "" {
		// An opaque original brings its own background.
		t.Fatalf("opaque JPEG logo completed with tone %q (tone path %v); want none", tone, withTone)
	}
	if len(executors) != 1 || executors[0] != "software" {
		t.Fatalf("PNG still executors = %v; want software only", executors)
	}
	if bounds := logo.Bounds(); bounds.Dx() != 640 || bounds.Dy() != 128 {
		t.Fatalf("studio logo is %dx%d; want 1000x200 fitted to 640x128", bounds.Dx(), bounds.Dy())
	}
	if red, _, _, alpha := logo.At(639, 127).RGBA(); alpha != 0xffff || red < 0xc000 {
		t.Fatalf("far corner is %d (alpha %d); want the uncropped, opaque edge", red, alpha)
	}
}

func TestStudioLogoFitsATallImageInsideTheBox(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 300, 1300))
	for index := 3; index < len(source.Pix); index += 4 {
		source.Pix[index] = 0xff
	}
	logo, _, _ := stillPNGFixture(t, "tall.png", source)
	if bounds := logo.Bounds(); bounds.Dy() != 640 || bounds.Dx() < 147 || bounds.Dx() > 148 {
		t.Fatalf("studio logo is %dx%d; want 300x1300 fitted to about 148x640", bounds.Dx(), bounds.Dy())
	}
}

func TestStillPNGArgsNeverEnlargeWithNoUpscale(t *testing.T) {
	arguments := strings.Join(stillPNGArgs("in", "out.png", GenerateThumbnailParams{Width: 640, Height: 640,
		NoUpscale: true, Format: storage.ThumbnailFormatPNG}), " ")
	for _, want := range []string{"'min(640,iw)'", "'min(640,ih)'", "force_original_aspect_ratio=decrease",
		"format=rgba", "-c:v png"} {
		if !strings.Contains(arguments, want) {
			t.Fatalf("PNG still arguments %q lack %q", arguments, want)
		}
	}
	if enlarged := strings.Join(stillPNGArgs("in", "out.png", GenerateThumbnailParams{Width: 640, Height: 640,
		Format: storage.ThumbnailFormatPNG}), " "); strings.Contains(enlarged, "min(") {
		t.Fatalf("PNG still without NoUpscale bounded the box by the source: %q", enlarged)
	}
}

func TestStudioLogoDarkOnTransparentIsDarkEndToEnd(t *testing.T) {
	logo := whiteOnTransparent()
	for y := 20; y < 40; y++ {
		for x := 40; x < 300; x++ {
			logo.SetNRGBA(x, y, color.NRGBA{0x10, 0x10, 0x12, 0xff})
		}
	}
	if _, _, tone, withTone := stillPNGRun(t, "dark.png", logo); !withTone || tone != storage.ImageToneDark {
		t.Fatalf("dark-on-transparent logo completed with tone %q (tone path %v); want dark", tone, withTone)
	}
}
