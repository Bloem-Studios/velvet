package generatedassets

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"

	"github.com/Velvet-Project/velvet-server/internal/assetstore"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A studio's square mark may be an emblem cut from its wide logo:
// Aida Winters' round badge sits left of its wordmark. A wrong cut is worse
// than none (a fragment of "BRAMBLES" means nothing), so the rule is strict
// and a plain wordmark is never cut. StudioEmblem cuts only when all of these
// hold, on the logo's alpha:
//
//   - The logo has transparency, and a pixel counts as ink when its alpha is
//     above emblemInkAlpha; anything fainter is the transparent background.
//   - A fully transparent gap, a run of columns (or rows) with no ink at
//     least emblemGapShare of the logo's width (or height), separates a
//     first part, left (or top), from the rest. The first such gap from the
//     left is used, else the first from the top.
//   - The first part is roughly square: its ink's width/height is within
//     [emblemMinAspect, emblemMaxAspect].
//   - The first part is at least emblemMinSourceHeight pixels tall in the
//     source image the logo was made from.
//   - The first part is clearly taller than the rest, at least
//     emblemMinHeightRatio times the rest's ink height. A wordmark's first
//     letter set apart by a space ("A LIST") is as tall as its neighbours and
//     is not cut; an emblem stands above its lettering.
//
// The cut is the first part's ink box, one pixel wider on each side where
// the gap and the logo allow, as fractions of the logo.
const (
	emblemInkAlpha        = 8
	emblemGapShare        = 0.04
	emblemMinAspect       = 0.75
	emblemMaxAspect       = 1.33
	emblemMinSourceHeight = 96
	emblemMinHeightRatio  = 1.2
)

// inkBox is a box of pixel bounds, Max exclusive; empty when it has no ink.
type inkBox = image.Rectangle

// alphaMask is a logo's ink: true where the pixel's alpha is above
// emblemInkAlpha.
type alphaMask struct {
	width, height int
	ink           []bool
	transparent   bool
}

func newAlphaMask(decoded image.Image) alphaMask {
	bounds := decoded.Bounds()
	mask := alphaMask{width: bounds.Dx(), height: bounds.Dy(), ink: make([]bool, bounds.Dx()*bounds.Dy())}
	nrgba, direct := decoded.(*image.NRGBA)
	for y := 0; y < mask.height; y++ {
		for x := 0; x < mask.width; x++ {
			var alpha uint8
			if direct {
				alpha = nrgba.Pix[nrgba.PixOffset(bounds.Min.X+x, bounds.Min.Y+y)+3]
			} else {
				_, _, _, a := decoded.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
				alpha = uint8(a >> 8)
			}
			if alpha > emblemInkAlpha {
				mask.ink[y*mask.width+x] = true
			} else {
				mask.transparent = true
			}
		}
	}
	return mask
}

// box is the ink box inside area.
func (mask alphaMask) box(area image.Rectangle) inkBox {
	found := image.Rectangle{}
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			if !mask.ink[y*mask.width+x] {
				continue
			}
			pixel := image.Rect(x, y, x+1, y+1)
			if found.Empty() {
				found = pixel
			} else {
				found = found.Union(pixel)
			}
		}
	}
	return found
}

// firstGap finds, along one axis of content, the first run of lines with no
// ink at least minimum long, and answers where it starts and ends.
func firstGap(content inkBox, horizontal bool, minimum int, empty func(int) bool) (int, int, bool) {
	start, end := content.Min.Y, content.Max.Y
	if horizontal {
		start, end = content.Min.X, content.Max.X
	}
	run := 0
	for line := start; line < end; line++ {
		if empty(line) {
			run++
			continue
		}
		if run >= minimum {
			return line - run, line, true
		}
		run = 0
	}
	return 0, 0, false
}

// StudioEmblem answers the emblem to cut from a studio logo, as fractions of
// the logo, or nil when the logo has none by the rule above. sourceHeight is
// the height of the image the logo was made from, zero when unknown: a logo
// is never enlarged, so its own height is then the conservative stand-in.
func StudioEmblem(decoded image.Image, sourceHeight int64) *storage.ImageCrop {
	mask := newAlphaMask(decoded)
	if mask.width == 0 || mask.height == 0 || !mask.transparent {
		return nil
	}
	content := mask.box(image.Rect(0, 0, mask.width, mask.height))
	if content.Empty() {
		return nil
	}
	scale := 1.0
	if sourceHeight > int64(mask.height) {
		scale = float64(sourceHeight) / float64(mask.height)
	}
	columnEmpty := func(x int) bool {
		for y := content.Min.Y; y < content.Max.Y; y++ {
			if mask.ink[y*mask.width+x] {
				return false
			}
		}
		return true
	}
	rowEmpty := func(y int) bool {
		for x := content.Min.X; x < content.Max.X; x++ {
			if mask.ink[y*mask.width+x] {
				return false
			}
		}
		return true
	}
	for _, horizontal := range []bool{true, false} {
		minimum := int(emblemGapShare*float64(mask.height) + 0.999)
		empty := rowEmpty
		if horizontal {
			minimum = int(emblemGapShare*float64(mask.width) + 0.999)
			empty = columnEmpty
		}
		gapStart, gapEnd, found := firstGap(content, horizontal, max(minimum, 1), empty)
		if !found {
			continue
		}
		firstArea, restArea := image.Rect(content.Min.X, content.Min.Y, gapStart, content.Max.Y),
			image.Rect(gapEnd, content.Min.Y, content.Max.X, content.Max.Y)
		if !horizontal {
			firstArea = image.Rect(content.Min.X, content.Min.Y, content.Max.X, gapStart)
			restArea = image.Rect(content.Min.X, gapEnd, content.Max.X, content.Max.Y)
		}
		first, rest := mask.box(firstArea), mask.box(restArea)
		if first.Empty() || rest.Empty() {
			continue
		}
		aspect := float64(first.Dx()) / float64(first.Dy())
		if aspect < emblemMinAspect || aspect > emblemMaxAspect ||
			float64(first.Dy())*scale < emblemMinSourceHeight ||
			float64(first.Dy()) < emblemMinHeightRatio*float64(rest.Dy()) {
			continue
		}
		// One pixel of margin keeps the emblem's anti-aliased edge, never
		// reaching past the gap or the logo.
		limit := image.Rect(0, 0, mask.width, mask.height)
		if horizontal {
			limit.Max.X = gapEnd - 1
		} else {
			limit.Max.Y = gapEnd - 1
		}
		cut := first.Inset(-1).Intersect(limit)
		return &storage.ImageCrop{X: float64(cut.Min.X) / float64(mask.width),
			Y: float64(cut.Min.Y) / float64(mask.height), Width: float64(cut.Dx()) / float64(mask.width),
			Height: float64(cut.Dy()) / float64(mask.height)}
	}
	return nil
}

// errStudioLogoUnreadable is a bound logo whose PNG cannot be read.
var errStudioLogoUnreadable = errors.New("studio logo PNG is unreadable")

// StudioMarkCropMeasurer looks for an emblem in a studio's bound logo PNG,
// read from the asset store, for storage.DeriveStudioMarks.
func StudioMarkCropMeasurer(store *assetstore.Store) storage.StudioMarkCropMeasure {
	return func(ctx context.Context, work storage.StudioMarkCropWork) (*storage.ImageCrop, error) {
		if store == nil || work.LogoStorageKey == "" {
			return nil, errStudioLogoUnreadable
		}
		file, err := store.Open(ctx, work.LogoStorageKey)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errStudioLogoUnreadable, err)
		}
		defer file.Close()
		decoded, err := png.Decode(file)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errStudioLogoUnreadable, err)
		}
		return StudioEmblem(decoded, work.SourceHeight), nil
	}
}
