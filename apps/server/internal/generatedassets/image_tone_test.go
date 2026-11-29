package generatedassets

import (
	"image"
	"image/color"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// toneLogo is a 300x60 logo on a transparent background whose hidden colour
// is hidden, with marks painted over it.
func toneLogo(hidden color.NRGBA, marks ...toneMark) *image.NRGBA {
	logo := image.NewNRGBA(image.Rect(0, 0, 300, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 300; x++ {
			logo.SetNRGBA(x, y, hidden)
		}
	}
	for _, mark := range marks {
		for y := mark.area.Min.Y; y < mark.area.Max.Y; y++ {
			for x := mark.area.Min.X; x < mark.area.Max.X; x++ {
				logo.SetNRGBA(x, y, mark.colour)
			}
		}
	}
	return logo
}

type toneMark struct {
	area   image.Rectangle
	colour color.NRGBA
}

var (
	toneClear       = color.NRGBA{0xff, 0xff, 0xff, 0x00}
	toneWhite       = color.NRGBA{0xff, 0xff, 0xff, 0xff}
	toneBlack       = color.NRGBA{0x00, 0x00, 0x00, 0xff}
	toneNearBlack   = color.NRGBA{0x18, 0x18, 0x1c, 0xff}
	toneBrandRed    = color.NRGBA{0xe0, 0x2a, 0x3a, 0xff}
	toneLettering   = image.Rect(20, 15, 280, 45) // 260x30, the logo's words
	toneAccent      = image.Rect(0, 15, 20, 45)   // 20x30, a coloured mark
	toneHalfLetters = image.Rect(20, 15, 150, 45)
	toneOtherHalf   = image.Rect(150, 15, 280, 45)
)

func TestImageToneClassifiesTransparentLogos(t *testing.T) {
	for _, item := range []struct {
		name string
		logo image.Image
		want string
	}{
		{"white on transparent", toneLogo(toneClear, toneMark{toneLettering, toneWhite}), storage.ImageToneLight},
		{"white words with a red mark", toneLogo(toneClear, toneMark{toneLettering, toneWhite},
			toneMark{toneAccent, toneBrandRed}), storage.ImageToneLight},
		{"black on transparent", toneLogo(toneClear, toneMark{toneLettering, toneBlack}), storage.ImageToneDark},
		// Dark words with a coloured mark still need the backdrop: the mark
		// is under a quarter of what shows.
		{"near-black words with a red mark", toneLogo(toneClear, toneMark{toneLettering, toneNearBlack},
			toneMark{toneAccent, toneBrandRed}), storage.ImageToneDark},
		// A transparent pixel's hidden colour is not what shows.
		{"black on transparent hiding white", toneLogo(color.NRGBA{0xff, 0xff, 0xff, 0x10},
			toneMark{toneLettering, toneBlack}), storage.ImageToneDark},
		{"half black, half white", toneLogo(toneClear, toneMark{toneHalfLetters, toneBlack},
			toneMark{toneOtherHalf, toneWhite}), storage.ImageToneMixed},
		{"red only", toneLogo(toneClear, toneMark{toneLettering, toneBrandRed}), storage.ImageToneMixed},
		{"mid grey", toneLogo(toneClear, toneMark{toneLettering, color.NRGBA{0x80, 0x80, 0x80, 0xff}}),
			storage.ImageToneMixed},
		// Opaque: it brings its own background, so no tone.
		{"opaque black", toneLogo(toneBlack), ""},
		{"opaque white with black words", toneLogo(toneWhite, toneMark{toneLettering, toneBlack}), ""},
		// A single soft pixel is not transparency.
		{"opaque but one soft pixel", toneLogo(toneBlack, toneMark{image.Rect(0, 0, 1, 1), toneClear}), ""},
		{"fully transparent", toneLogo(toneClear), ""},
		// Faint fringes below half alpha are not counted as what shows.
		{"black words, faint white fringe", toneLogo(color.NRGBA{0xff, 0xff, 0xff, 0x60},
			toneMark{toneLettering, toneBlack}), storage.ImageToneDark},
	} {
		if got := imageTone(item.logo); got != item.want {
			t.Errorf("%s: tone %q, want %q", item.name, got, item.want)
		}
	}
}

func TestImageToneReadsAnOpaqueJPEGAsNoTone(t *testing.T) {
	// A decoded JPEG is YCbCr, always opaque.
	jpeg := image.NewYCbCr(image.Rect(0, 0, 64, 32), image.YCbCrSubsampleRatio420)
	if got := imageTone(jpeg); got != "" {
		t.Fatalf("opaque JPEG tone %q, want none", got)
	}
}
