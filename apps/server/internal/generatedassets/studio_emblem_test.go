package generatedassets

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/assetstore"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Every fixture here is drawn in the test: shapes on a
// transparent canvas, never real studio artwork.

var (
	badgeColor = color.NRGBA{0x2a, 0x8a, 0x5a, 0xff}
	inkColor   = color.NRGBA{0x20, 0x20, 0x20, 0xff}
)

func transparentCanvas(width, height int) *image.NRGBA {
	return image.NewNRGBA(image.Rect(0, 0, width, height))
}

func drawDisc(canvas *image.NRGBA, centerX, centerY, radius int, fill color.NRGBA) {
	for y := centerY - radius; y <= centerY+radius; y++ {
		for x := centerX - radius; x <= centerX+radius; x++ {
			if (x-centerX)*(x-centerX)+(y-centerY)*(y-centerY) <= radius*radius {
				canvas.SetNRGBA(x, y, fill)
			}
		}
	}
}

func drawBlock(canvas *image.NRGBA, x0, y0, x1, y1 int, fill color.NRGBA) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			canvas.SetNRGBA(x, y, fill)
		}
	}
}

// drawWordmark draws letters, each a block letterWidth wide, letterGap
// apart, starting at x0; a zero in widths is a word space of wordGap.
func drawWordmark(canvas *image.NRGBA, x0, y0, y1, letterWidth, letterGap, wordGap int, letters string) int {
	x := x0
	for _, letter := range letters {
		if letter == ' ' {
			x += wordGap - letterGap
			continue
		}
		drawBlock(canvas, x, y0, x+letterWidth, y1, inkColor)
		x += letterWidth + letterGap
	}
	return x
}

// badgeLogo is shaped like Aida Winters' logo: a round badge on the left, a
// clear transparent gap, then a lower wordmark.
func badgeLogo() *image.NRGBA {
	logo := transparentCanvas(500, 100)
	drawDisc(logo, 50, 50, 48, badgeColor)
	drawWordmark(logo, 130, 30, 70, 28, 6, 20, "AIDA WINTERS")
	return logo
}

func near(got, want float64) bool { return math.Abs(got-want) < 0.01 }

// TestStudioEmblemCutsASeparateBadge covers the crop path: a badge
// left of its wordmark (or above it) behind a clear transparent gap is cut
// at its own box, measured against the source's size, so a logo shrunk to
// fit is judged by the source it came from. No FFmpeg; under 10 ms.
func TestStudioEmblemCutsASeparateBadge(t *testing.T) {
	crop := StudioEmblem(badgeLogo(), 100)
	if crop == nil {
		t.Fatal("badge logo has no emblem; want the round badge cut")
	}
	// The disc spans x and y 2..98, plus a pixel of margin each side.
	if !near(crop.X, 1.0/500) || !near(crop.Width, 99.0/500) || !near(crop.Y, 0.01) || !near(crop.Height, 0.99) {
		t.Fatalf("badge cut = %+v; want the disc's box", *crop)
	}

	// A logo shrunk from a 2000x400 source: the 60 px badge is 188 px there.
	shrunk := transparentCanvas(640, 128)
	drawDisc(shrunk, 40, 64, 30, badgeColor)
	drawWordmark(shrunk, 100, 50, 80, 30, 6, 20, "STUDIO NAME")
	if StudioEmblem(shrunk, 400) == nil {
		t.Fatal("badge 188 px tall in its source was not cut")
	}
	if crop := StudioEmblem(shrunk, 0); crop != nil {
		t.Fatalf("badge of unknown source size, 60 px in the logo, was cut: %+v; want the logo's own height used", *crop)
	}

	// A stacked logo: the badge above its wordmark.
	stacked := transparentCanvas(200, 300)
	drawDisc(stacked, 100, 70, 60, badgeColor)
	drawWordmark(stacked, 20, 160, 200, 24, 4, 14, "STACKED")
	crop = StudioEmblem(stacked, 300)
	if crop == nil || !near(crop.Y, 9.0/300) || !near(crop.Height, 123.0/300) {
		t.Fatalf("stacked badge cut = %+v; want the badge above the gap", crop)
	}
}

// TestStudioEmblemNeverCutsAPlainWordmark is the guard: a logo
// that is only lettering is never cut, however its words are spaced, nor is
// an opaque image or an emblem too small for a mark. No FFmpeg; under 10 ms.
func TestStudioEmblemNeverCutsAPlainWordmark(t *testing.T) {
	cases := map[string]func() (*image.NRGBA, int64){
		// Letters 8 px apart, under 4% of the width.
		"tight wordmark": func() (*image.NRGBA, int64) {
			logo := transparentCanvas(600, 100)
			drawWordmark(logo, 10, 20, 80, 40, 8, 8, "BRAMBLES")
			return logo, 100
		},
		// A word space wider than 4%, but the first word is wide.
		"two words": func() (*image.NRGBA, int64) {
			logo := transparentCanvas(600, 100)
			drawWordmark(logo, 10, 20, 80, 40, 8, 40, "EDEN ANGLE")
			return logo, 100
		},
		// One letter set apart is as tall as the rest: not an emblem.
		"first letter apart": func() (*image.NRGBA, int64) {
			logo := transparentCanvas(500, 120)
			drawBlock(logo, 10, 10, 110, 110, inkColor)
			drawWordmark(logo, 150, 10, 110, 60, 10, 30, "LIST")
			return logo, 120
		},
		// A wordmark inside one opaque pill has no gap at all.
		"pill": func() (*image.NRGBA, int64) {
			logo := transparentCanvas(600, 120)
			drawBlock(logo, 5, 5, 595, 115, badgeColor)
			drawWordmark(logo, 40, 30, 90, 40, 8, 30, "NYMPHO X")
			return logo, 120
		},
		// An opaque image brings its own background: nothing to measure.
		"opaque": func() (*image.NRGBA, int64) {
			logo := badgeLogo()
			for index := 3; index < len(logo.Pix); index += 4 {
				logo.Pix[index] = 0xff
			}
			return logo, 100
		},
		// The badge is 60 px tall in its 80 px source.
		"small badge": func() (*image.NRGBA, int64) {
			logo := transparentCanvas(400, 80)
			drawDisc(logo, 40, 40, 30, badgeColor)
			drawWordmark(logo, 100, 25, 55, 20, 5, 15, "SMALL ONE")
			return logo, 80
		},
		"empty": func() (*image.NRGBA, int64) { return transparentCanvas(300, 60), 60 },
	}
	for name, logo := range cases {
		t.Run(name, func(t *testing.T) {
			if crop := StudioEmblem(logo()); crop != nil {
				t.Fatalf("%s was cut at %+v; want no emblem", name, *crop)
			}
		})
	}
}

// studioMarkParameters is a studio mark job's parameters.
func studioMarkParameters(t *testing.T, recipe string, crop *storage.ImageCrop) string {
	t.Helper()
	encoded := ""
	if crop != nil {
		value, err := json.Marshal(crop)
		if err != nil {
			t.Fatal(err)
		}
		encoded = `,"crop":` + string(value)
	}
	return fmt.Sprintf(`{"width":512,"height":512,"timestampMs":0,"recipeVersion":%q,"format":"png","noUpscale":true%s,"square":true}`,
		recipe, encoded)
}

func alphaAt(decoded image.Image, x, y int) uint8 {
	_, _, _, alpha := decoded.At(x, y).RGBA()
	return uint8(alpha >> 8)
}

// TestStudioMarkPNGIsCutAndPaddedToASquare runs studio mark jobs end to end
// through the real FFmpeg: a cut emblem keeps only the badge,
// and every mark is a square PNG with its alpha, padded with transparent
// margins rather than cropped, at most 512 and never enlarged, with its
// tone measured. Three real FFmpeg encodes, so about 0.6 s; skipped
// without FFmpeg.
func TestStudioMarkPNGIsCutAndPaddedToASquare(t *testing.T) {
	logo := badgeLogo()
	crop := StudioEmblem(logo, 100)
	if crop == nil {
		t.Fatal("badge logo has no emblem")
	}
	decoded, _, tone, withTone := stillPNGRunWith(t, "badge.png", logo,
		studioMarkParameters(t, storage.DerivedStudioMarkRecipeVersion, crop))
	bounds := decoded.Bounds()
	if bounds.Dx() != bounds.Dy() || bounds.Dx() < 96 || bounds.Dx() > 100 {
		t.Fatalf("cut mark is %dx%d; want a square the badge's own size", bounds.Dx(), bounds.Dy())
	}
	if alphaAt(decoded, 0, 0) != 0 || alphaAt(decoded, bounds.Dx()-1, bounds.Dy()-1) != 0 {
		t.Fatal("cut mark's corners are not transparent")
	}
	if alphaAt(decoded, bounds.Dx()/2, bounds.Dy()/2) != 0xff {
		t.Fatal("cut mark lost the badge")
	}
	for y := 0; y < bounds.Dy(); y++ {
		if alphaAt(decoded, bounds.Dx()-1, y) != 0 {
			t.Fatalf("cut mark's right edge has ink at row %d; want no part of the wordmark", y)
		}
	}
	if !withTone || tone == "" {
		t.Fatalf("cut mark completed with tone %q (tone path %v); want its tone measured", tone, withTone)
	}

	// A provider's square-ish image (aspect 1.25) is padded, never cropped.
	provider := transparentCanvas(300, 240)
	drawBlock(provider, 0, 0, 300, 240, badgeColor)
	drawDisc(provider, 150, 120, 20, color.NRGBA{0xff, 0xff, 0xff, 0x00})
	decoded, _, _, _ = stillPNGRunWith(t, "square.png", provider,
		studioMarkParameters(t, storage.ProviderStudioMarkRecipeVersion, nil))
	if bounds := decoded.Bounds(); bounds.Dx() != 300 || bounds.Dy() != 300 {
		t.Fatalf("provider mark is %dx%d; want 300x300, padded and not enlarged", bounds.Dx(), bounds.Dy())
	}
	if alphaAt(decoded, 150, 10) != 0 || alphaAt(decoded, 150, 289) != 0 || alphaAt(decoded, 0, 150) != 0xff ||
		alphaAt(decoded, 299, 150) != 0xff {
		t.Fatal("provider mark's margins are not transparent bands above and below the whole image")
	}

	// A large one is fitted inside 512x512.
	large := transparentCanvas(1024, 900)
	drawBlock(large, 0, 0, 1024, 900, badgeColor)
	decoded, _, _, _ = stillPNGRunWith(t, "large.png", large,
		studioMarkParameters(t, storage.ProviderStudioMarkRecipeVersion, nil))
	if bounds := decoded.Bounds(); bounds.Dx() != 512 || bounds.Dy() != 512 {
		t.Fatalf("large provider mark is %dx%d; want 512x512", bounds.Dx(), bounds.Dy())
	}
}

// TestStudioMarkCropMeasurerReadsTheBoundLogo covers the measurer
// DeriveStudioMarks runs: it reads the logo PNG from the asset
// store and cuts by the source's height, and an unreadable logo is an
// error, not an emblem. Local store only; a few milliseconds.
func TestStudioMarkCropMeasurerReadsTheBoundLogo(t *testing.T) {
	root := t.TempDir()
	store, err := assetstore.New(context.Background(), root, assetstore.Config{})
	if err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(t.TempDir(), "logo.png")
	file, err := os.Create(staged)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, badgeLogo()); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	published, err := store.Publish(context.Background(), "studio-logo.png", staged)
	if err != nil {
		t.Fatal(err)
	}
	measure := StudioMarkCropMeasurer(store)
	crop, err := measure(context.Background(), storage.StudioMarkCropWork{LogoStorageKey: published.Key,
		SourceHeight: 100})
	if err != nil || crop == nil {
		t.Fatalf("measured badge logo = %v, %v; want its badge", crop, err)
	}
	if _, err := measure(context.Background(), storage.StudioMarkCropWork{LogoStorageKey: "missing-logo.png"}); err == nil {
		t.Fatal("a missing logo measured without an error")
	}
}
