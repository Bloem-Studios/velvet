package metadata

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"math"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
)

const maxProviderSVGBytes = 1 << 20

// rasterizeProviderSVG keeps provider vector artwork out of the browser and
// converts it into a format supported by the generated-artwork worker.
func rasterizeProviderSVG(data []byte) ([]byte, int, int, error) {
	if len(data) == 0 || len(data) > maxProviderSVGBytes {
		return nil, 0, 0, ErrInvalidResult
	}
	icon, err := oksvg.ReadIconStream(bytes.NewReader(data))
	if err != nil || icon == nil || len(icon.SVGPaths) > 10000 {
		return nil, 0, 0, fmt.Errorf("%w: invalid provider SVG", ErrInvalidResult)
	}
	viewWidth, viewHeight := icon.ViewBox.W, icon.ViewBox.H
	if math.IsNaN(viewWidth) || math.IsNaN(viewHeight) || math.IsInf(viewWidth, 0) || math.IsInf(viewHeight, 0) ||
		viewWidth <= 0 || viewHeight <= 0 {
		return nil, 0, 0, fmt.Errorf("%w: invalid provider SVG dimensions", ErrInvalidResult)
	}
	scale := math.Min(1, math.Min(2048/viewWidth, 2048/viewHeight))
	if viewWidth*scale < 800 && viewHeight*scale < 800 {
		scale = math.Min(2048/viewWidth, 2048/viewHeight)
		scale = math.Min(scale, math.Max(800/viewWidth, 800/viewHeight))
	}
	width, height := int(math.Round(viewWidth*scale)), int(math.Round(viewHeight*scale))
	if width < 1 || height < 1 || width > 2048 || height > 2048 || width*height > 4<<20 {
		return nil, 0, 0, fmt.Errorf("%w: invalid provider SVG output size", ErrInvalidResult)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	icon.SetTarget(0, 0, float64(width), float64(height))
	icon.Draw(rasterx.NewDasher(width, height, rasterx.NewScannerGV(width, height, canvas, canvas.Bounds())), 1)
	var output bytes.Buffer
	if err := png.Encode(&output, canvas); err != nil {
		return nil, 0, 0, fmt.Errorf("encode provider SVG: %w", err)
	}
	return output.Bytes(), width, height, nil
}
