package problemreports

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
)

// MaxScreenshotSourceEdge bounds a screenshot's long edge before it is
// decoded (twice the stored edge): a small file that claims a huge canvas is
// refused before any pixel is allocated, so one decode holds at most about
// 100 MiB.
const MaxScreenshotSourceEdge = 2 * MaxScreenshotLongEdge

// decodeSlots bounds how many screenshots the whole server decodes at once.
var decodeSlots = make(chan struct{}, 2)

// ErrScreenshotBusy: the context ended while waiting for a decode slot.
var ErrScreenshotBusy = errors.New("screenshot decoding is busy")

// ErrInvalidScreenshot reports a screenshot that is not a bounded PNG or JPEG.
var ErrInvalidScreenshot = errors.New("invalid problem report screenshot")

// Screenshot is a re-encoded screenshot: new bytes with no metadata.
type Screenshot struct {
	Content     []byte
	ContentType string
	Width       int
	Height      int
}

// ReencodeScreenshot accepts only PNG or JPEG, decodes it (which drops every
// metadata chunk and EXIF segment), scales the long edge to at most 2,560 px
// and encodes it again: PNG when it was a PNG and still fits, otherwise JPEG
// at falling quality until it fits MaxScreenshotBytes.
func ReencodeScreenshot(ctx context.Context, raw []byte) (Screenshot, error) {
	if len(raw) == 0 || len(raw) > MaxScreenshotUploadBytes {
		return Screenshot{}, ErrInvalidScreenshot
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg") || config.Width < 1 || config.Height < 1 ||
		max(config.Width, config.Height) > MaxScreenshotSourceEdge {
		return Screenshot{}, ErrInvalidScreenshot
	}
	select {
	case decodeSlots <- struct{}{}:
		defer func() { <-decodeSlots }()
	case <-ctx.Done():
		return Screenshot{}, ErrScreenshotBusy
	}
	var source image.Image
	if format == "png" {
		source, err = png.Decode(bytes.NewReader(raw))
	} else {
		source, err = jpeg.Decode(bytes.NewReader(raw))
	}
	if err != nil {
		return Screenshot{}, ErrInvalidScreenshot
	}
	scaled := scaleToLongEdge(source, MaxScreenshotLongEdge)
	bounds := scaled.Bounds()
	if format == "png" {
		var encoded bytes.Buffer
		encoder := png.Encoder{CompressionLevel: png.BestCompression}
		if err := encoder.Encode(&encoded, scaled); err == nil && encoded.Len() <= MaxScreenshotBytes {
			return Screenshot{Content: encoded.Bytes(), ContentType: "image/png",
				Width: bounds.Dx(), Height: bounds.Dy()}, nil
		}
	}
	for _, quality := range []int{85, 70, 55, 40} {
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, scaled, &jpeg.Options{Quality: quality}); err != nil {
			return Screenshot{}, ErrInvalidScreenshot
		}
		if encoded.Len() <= MaxScreenshotBytes {
			return Screenshot{Content: encoded.Bytes(), ContentType: "image/jpeg",
				Width: bounds.Dx(), Height: bounds.Dy()}, nil
		}
	}
	return Screenshot{}, ErrInvalidScreenshot
}

func scaleToLongEdge(source image.Image, longEdge int) image.Image {
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= longEdge && height <= longEdge {
		// Copied into a plain RGBA so nothing of the source's encoding
		// (palette, colour profile) is carried forward.
		target := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.Draw(target, target.Bounds(), source, bounds.Min, draw.Src)
		return target
	}
	if width >= height {
		height = max(1, height*longEdge/width)
		width = longEdge
	} else {
		width = max(1, width*longEdge/height)
		height = longEdge
	}
	target := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(target, target.Bounds(), source, bounds, draw.Src, nil)
	return target
}
