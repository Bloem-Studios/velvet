package generatedassets

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A transparent logo has no background of its own: dark lettering drawn for
// light pages nearly vanishes on a dark theme. When a PNG still (a provider
// studio logo) is made, the tone of its visible pixels is recorded,
// so a client can set a dark one on a light backdrop.
//
// The thresholds, all fixed so a tone never depends on the client's theme:
//
//   - A pixel is visible when its alpha is at least toneVisibleAlpha (half
//     opaque); anti-aliased fringes fainter than that are ignored.
//   - An image has transparency when at least toneTransparentShare of its
//     pixels are not visible. One without (an opaque JPEG original, or a PNG
//     with a stray soft pixel) brings its own background and has no tone.
//   - A visible pixel is dark when its WCAG relative luminance is below
//     toneDarkLuminance: under 3:1 contrast against black, WCAG's minimum
//     for graphics, so it is hard to see on a near-black surface. It is light
//     when its luminance is at least toneLightLuminance (about 9:1 against
//     black, and under 2.4:1 against white).
//   - The image is dark when at least toneMajority of its visible pixels
//     are dark, light when that share of them are light, and mixed otherwise
//     (a coloured mark, two-tone lettering, mid greys).
const (
	toneVisibleAlpha     = 128
	toneTransparentShare = 0.01
	toneDarkLuminance    = 0.10
	toneLightLuminance   = 0.40
	toneMajority         = 0.75
)

// srgbToLinear maps an 8-bit sRGB channel to linear light (WCAG 2).
var srgbToLinear = func() (table [256]float64) {
	for value := range table {
		channel := float64(value) / 255
		if channel <= 0.04045 {
			table[value] = channel / 12.92
		} else {
			table[value] = math.Pow((channel+0.055)/1.055, 2.4)
		}
	}
	return table
}()

// imageTone is decoded's tone: storage.ImageToneLight, ImageToneDark or
// ImageToneMixed, or "" when it has no transparency or no visible pixel.
func imageTone(decoded image.Image) string {
	bounds := decoded.Bounds()
	total := bounds.Dx() * bounds.Dy()
	if total == 0 {
		return ""
	}
	visible, dark, light := 0, 0, 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			// Straight (not premultiplied) colour: an edge pixel's own colour.
			pixel := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
			if pixel.A < toneVisibleAlpha {
				continue
			}
			visible++
			luminance := 0.2126*srgbToLinear[pixel.R] + 0.7152*srgbToLinear[pixel.G] + 0.0722*srgbToLinear[pixel.B]
			switch {
			case luminance < toneDarkLuminance:
				dark++
			case luminance >= toneLightLuminance:
				light++
			}
		}
	}
	if visible == 0 || float64(total-visible) < toneTransparentShare*float64(total) {
		return ""
	}
	switch {
	case float64(dark) >= toneMajority*float64(visible):
		return storage.ImageToneDark
	case float64(light) >= toneMajority*float64(visible):
		return storage.ImageToneLight
	default:
		return storage.ImageToneMixed
	}
}

// pngTone is the tone of the PNG at path.
func pngTone(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	decoded, err := png.Decode(file)
	if err != nil {
		return "", fmt.Errorf("measure PNG still tone: %w", err)
	}
	return imageTone(decoded), nil
}
