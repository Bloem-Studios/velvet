// Package coverpick chooses the frame that best stands for a scene, from
// frames that already exist. It is light on compute: pure Go,
// no model, a few passes over a small grey and colour sample of each frame.
//
// A frame is dropped when it is near black, near white or flat (fades, black
// frames and title cards: mean luma, the spread of luma, the share of
// pixels near the median luma and the share of clipped pixels), or when it lies in the first or last part of the
// duration. The rest are scored on sharpness (the variance of a Laplacian of
// the grey sample), exposure balance, colour variety (the spread of
// saturation and the entropy of a hue histogram), a light people signal (the
// share of skin-tone pixels in YCbCr, capped so skin alone never wins) and a
// slight preference for the middle of the timeline. Ties go to the earliest
// frame, so the pick is deterministic. Every weight and threshold is in
// Tuning.
package coverpick

import (
	"image"
	"image/color"
	"math"
)

// Tuning holds every threshold and weight of the picker, to tune in one
// place. Scores are sums of terms each roughly in [0, 1] times its weight.
var Tuning = struct {
	// SampleWidth is the width a frame is sampled at (its height keeps the
	// aspect): every other pixel of a 160x90 sprite tile.
	SampleWidth int

	// EdgeShare drops frames in the first and last share of the duration:
	// openings, fades in and out, credits.
	EdgeShare float64

	// DarkMeanLuma and BrightMeanLuma drop near-black and near-white frames
	// by mean luma (0-255).
	DarkMeanLuma, BrightMeanLuma float64
	// FlatLumaSpread drops flat frames (a fade, a plain field) whose luma
	// standard deviation is below it.
	FlatLumaSpread float64
	// UniformShare drops a frame whose share of pixels within UniformBand of
	// its median luma is above it: a title card's plain field with a little
	// text keeps a large spread but is still flat.
	UniformShare, UniformBand float64
	// ClippedShare drops frames whose share of clipped pixels (luma at most
	// ClipLow or at least ClipHigh) is above it: a title card's black field
	// with a little text, a blown-out flash.
	ClippedShare      float64
	ClipLow, ClipHigh float64

	// SharpnessWeight scores the variance of the Laplacian of the grey
	// sample, normalized by SharpnessScale (a variance at or above it scores
	// 1): a blurred frame scores low.
	SharpnessWeight, SharpnessScale float64
	// ExposureWeight scores how close mean luma is to IdealMeanLuma, falling
	// to 0 at ExposureTolerance away.
	ExposureWeight, IdealMeanLuma, ExposureTolerance float64
	// ColourWeight scores colour variety: half the saturation spread
	// (normalized by SaturationSpreadScale), half the hue histogram's
	// entropy over HueBins (normalized by its maximum).
	ColourWeight, SaturationSpreadScale float64
	HueBins                             int
	// PeopleWeight scores the share of skin-tone pixels, rising to 1 at
	// PeopleShareFull and falling back to 0 at SkinOnlyShare: a frame of skin
	// alone (an extreme close-up) gets no people bonus, so it never beats a
	// well composed frame on that account.
	PeopleWeight, PeopleShareFull, SkinOnlyShare float64
	// CentreWeight prefers the middle of the timeline slightly: 1 at the
	// centre, 0 at the edges kept.
	CentreWeight float64

	// FrameCandidates is how many full-size frames the last-resort cover
	// grab picks from, spread evenly between CandidateSpan's bounds of the
	// duration (inside the edges dropped).
	FrameCandidates int
	CandidateSpan   [2]float64
}{
	SampleWidth: 80,
	EdgeShare:   0.08,

	DarkMeanLuma:   28,
	BrightMeanLuma: 232,
	FlatLumaSpread: 8,
	UniformShare:   0.8,
	UniformBand:    6,
	ClippedShare:   0.6,
	ClipLow:        16,
	ClipHigh:       240,

	SharpnessWeight: 1.0,
	SharpnessScale:  900,

	ExposureWeight:    0.5,
	IdealMeanLuma:     118,
	ExposureTolerance: 100,

	ColourWeight:          0.5,
	SaturationSpreadScale: 0.25,
	HueBins:               18,

	PeopleWeight:    0.35,
	PeopleShareFull: 0.18,
	SkinOnlyShare:   0.7,

	CentreWeight: 0.15,

	FrameCandidates: 7,
	CandidateSpan:   [2]float64{0.10, 0.90},
}

// Candidate is one frame to choose from.
type Candidate struct {
	Image image.Image
	// Position is where the frame lies in the duration, 0 to 1.
	Position float64
	// TimestampMS is its time, for the deterministic tie-break.
	TimestampMS int64
}

// Assessment is a frame's score, or why it was dropped.
type Assessment struct {
	Score   float64
	Dropped string
}

// Pick returns the index of the best candidate, or false when every one was
// dropped (or there are none). Ties go to the earliest timestamp.
func Pick(candidates []Candidate) (int, bool) {
	best, bestScore, found := -1, 0.0, false
	for index, candidate := range candidates {
		assessment := Assess(candidate.Image, candidate.Position)
		if assessment.Dropped != "" {
			continue
		}
		if !found || assessment.Score > bestScore ||
			(assessment.Score == bestScore && candidate.TimestampMS < candidates[best].TimestampMS) {
			best, bestScore, found = index, assessment.Score, true
		}
	}
	return best, found
}

// Assess scores img at position (0 to 1 of the duration), or says why it is
// dropped: "edge", "dark", "bright", "flat" or "clipped".
func Assess(img image.Image, position float64) Assessment {
	tuning := Tuning
	if position < tuning.EdgeShare || position > 1-tuning.EdgeShare {
		return Assessment{Dropped: "edge"}
	}
	sample := sampleFrame(img, tuning.SampleWidth)
	if sample.width < 3 || sample.height < 3 {
		return Assessment{Dropped: "flat"}
	}
	pixels := float64(len(sample.luma))
	var sum, sumSquares float64
	var histogram [256]int
	clipped := 0
	for _, luma := range sample.luma {
		sum += luma
		sumSquares += luma * luma
		histogram[int(math.Min(255, math.Max(0, luma)))]++
		if luma <= tuning.ClipLow || luma >= tuning.ClipHigh {
			clipped++
		}
	}
	mean := sum / pixels
	spread := math.Sqrt(math.Max(0, sumSquares/pixels-mean*mean))
	switch {
	case mean <= tuning.DarkMeanLuma:
		return Assessment{Dropped: "dark"}
	case mean >= tuning.BrightMeanLuma:
		return Assessment{Dropped: "bright"}
	case spread < tuning.FlatLumaSpread || uniformShare(histogram, len(sample.luma), tuning.UniformBand) > tuning.UniformShare:
		return Assessment{Dropped: "flat"}
	case float64(clipped)/pixels > tuning.ClippedShare:
		return Assessment{Dropped: "clipped"}
	}

	sharpness := math.Min(1, laplacianVariance(sample)/tuning.SharpnessScale)
	exposure := math.Max(0, 1-math.Abs(mean-tuning.IdealMeanLuma)/tuning.ExposureTolerance)
	colour := 0.5*math.Min(1, sample.saturationSpread()/tuning.SaturationSpreadScale) +
		0.5*sample.hueEntropy(tuning.HueBins)
	people := peopleSignal(sample.skinShare(), tuning.PeopleShareFull, tuning.SkinOnlyShare)
	centre := 1 - math.Abs(position-0.5)/(0.5-tuning.EdgeShare)
	score := tuning.SharpnessWeight*sharpness + tuning.ExposureWeight*exposure + tuning.ColourWeight*colour +
		tuning.PeopleWeight*people + tuning.CentreWeight*math.Max(0, centre)
	return Assessment{Score: score}
}

// uniformShare is the share of pixels within band of the median luma.
func uniformShare(histogram [256]int, pixels int, band float64) float64 {
	median, seen := 0, 0
	for level, count := range histogram {
		seen += count
		if seen*2 >= pixels {
			median = level
			break
		}
	}
	near := 0
	for level := max(0, median-int(band)); level <= min(255, median+int(band)); level++ {
		near += histogram[level]
	}
	return float64(near) / float64(pixels)
}

// peopleSignal rises from 0 to 1 as the skin share reaches full, then falls
// back to 0 as it reaches skinOnly.
func peopleSignal(share, full, skinOnly float64) float64 {
	switch {
	case share <= 0:
		return 0
	case share <= full:
		return share / full
	case share >= skinOnly:
		return 0
	default:
		return 1 - (share-full)/(skinOnly-full)
	}
}

// sample is a frame reduced to SampleWidth: luma, and per pixel saturation,
// hue (degrees, -1 for grey) and whether it is skin-toned.
type sample struct {
	width, height int
	luma          []float64
	saturation    []float64
	hue           []float64
	skin          []bool
}

func sampleFrame(img image.Image, width int) sample {
	bounds := img.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return sample{}
	}
	if width <= 0 || width > bounds.Dx() {
		width = bounds.Dx()
	}
	height := max(1, bounds.Dy()*width/bounds.Dx())
	result := sample{width: width, height: height, luma: make([]float64, width*height),
		saturation: make([]float64, width*height), hue: make([]float64, width*height), skin: make([]bool, width*height)}
	// Direct pixel access for the frames the picker sees most: a decoded
	// sprite JPEG (YCbCr) and an RGBA frame; anything else goes through At.
	rgb := func(x, y int) (float64, float64, float64) {
		r16, g16, b16, _ := img.At(x, y).RGBA()
		return float64(r16 >> 8), float64(g16 >> 8), float64(b16 >> 8)
	}
	switch frame := img.(type) {
	case *image.YCbCr:
		rgb = func(x, y int) (float64, float64, float64) {
			r, g, b := color.YCbCrToRGB(frame.Y[frame.YOffset(x, y)], frame.Cb[frame.COffset(x, y)],
				frame.Cr[frame.COffset(x, y)])
			return float64(r), float64(g), float64(b)
		}
	case *image.RGBA:
		rgb = func(x, y int) (float64, float64, float64) {
			offset := frame.PixOffset(x, y)
			return float64(frame.Pix[offset]), float64(frame.Pix[offset+1]), float64(frame.Pix[offset+2])
		}
	}
	for y := 0; y < height; y++ {
		sourceY := bounds.Min.Y + y*bounds.Dy()/height
		for x := 0; x < width; x++ {
			sourceX := bounds.Min.X + x*bounds.Dx()/width
			r, g, b := rgb(sourceX, sourceY)
			index := y*width + x
			luma := 0.299*r + 0.587*g + 0.114*b
			result.luma[index] = luma
			high, low := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
			if high > 0 {
				result.saturation[index] = (high - low) / high
			}
			result.hue[index] = hue(r, g, b, high, low)
			cb := 128 - 0.168736*r - 0.331264*g + 0.5*b
			cr := 128 + 0.5*r - 0.418688*g - 0.081312*b
			// The YCbCr skin range holds across a wide range of skin tones;
			// luma bounds keep out shadow and highlight.
			result.skin[index] = luma > 40 && luma < 240 && cb >= 77 && cb <= 127 && cr >= 133 && cr <= 173
		}
	}
	return result
}

func hue(r, g, b, high, low float64) float64 {
	delta := high - low
	if delta < 12 {
		return -1
	}
	var degrees float64
	switch high {
	case r:
		degrees = 60 * math.Mod((g-b)/delta, 6)
	case g:
		degrees = 60 * ((b-r)/delta + 2)
	default:
		degrees = 60 * ((r-g)/delta + 4)
	}
	if degrees < 0 {
		degrees += 360
	}
	return degrees
}

// laplacianVariance is the variance of a 4-neighbour Laplacian of the grey
// sample's interior.
func laplacianVariance(frame sample) float64 {
	var sum, sumSquares float64
	count := 0
	for y := 1; y < frame.height-1; y++ {
		for x := 1; x < frame.width-1; x++ {
			index := y*frame.width + x
			value := 4*frame.luma[index] - frame.luma[index-1] - frame.luma[index+1] -
				frame.luma[index-frame.width] - frame.luma[index+frame.width]
			sum += value
			sumSquares += value * value
			count++
		}
	}
	if count == 0 {
		return 0
	}
	mean := sum / float64(count)
	return sumSquares/float64(count) - mean*mean
}

func (frame sample) saturationSpread() float64 {
	var sum, sumSquares float64
	for _, value := range frame.saturation {
		sum += value
		sumSquares += value * value
	}
	count := float64(len(frame.saturation))
	mean := sum / count
	return math.Sqrt(math.Max(0, sumSquares/count-mean*mean))
}

// hueEntropy is the entropy of the hue histogram of the coloured pixels over
// bins, normalized to 0-1.
func (frame sample) hueEntropy(bins int) float64 {
	if bins < 2 {
		return 0
	}
	histogram := make([]float64, bins)
	coloured := 0.0
	for _, degrees := range frame.hue {
		if degrees < 0 {
			continue
		}
		histogram[min(bins-1, int(degrees/360*float64(bins)))]++
		coloured++
	}
	if coloured == 0 {
		return 0
	}
	entropy := 0.0
	for _, count := range histogram {
		if count > 0 {
			share := count / coloured
			entropy -= share * math.Log(share)
		}
	}
	return entropy / math.Log(float64(bins))
}

func (frame sample) skinShare() float64 {
	skin := 0
	for _, toned := range frame.skin {
		if toned {
			skin++
		}
	}
	return float64(skin) / float64(len(frame.skin))
}

// CandidateTimestamps returns the times, in a durationMS video, of the
// full-size frames the last-resort cover grab picks from, evenly across
// CandidateSpan: Tuning's FrameCandidates, or for a short video one a
// second, and never fewer than two, so a short
// clip is picked too rather than taken at a fixed 20%. A video too short for
// two distinct times has none.
func CandidateTimestamps(durationMS int64) []int64 {
	count := min(int64(Tuning.FrameCandidates), max(2, durationMS/1000))
	if count < 2 {
		return nil
	}
	low, high := Tuning.CandidateSpan[0], Tuning.CandidateSpan[1]
	result := make([]int64, 0, count)
	for index := int64(0); index < count; index++ {
		position := low + (high-low)*float64(index)/float64(count-1)
		timestamp := int64(position * float64(durationMS))
		if len(result) > 0 && timestamp <= result[len(result)-1] {
			return nil
		}
		result = append(result, timestamp)
	}
	return result
}

// Tile is one frame of a sprite sheet: its rectangle, and where it lies.
type Tile struct {
	Rect        image.Rectangle
	Position    float64
	TimestampMS int64
}

// SpriteTiles lays out a sprite of columns by rows tiles of tileWidth by
// tileHeight, one every intervalMS of a durationMS video, as the presentation
// sprite writes them (row by row, the first at time 0). Tiles past the
// duration are left out.
func SpriteTiles(columns, rows, tileWidth, tileHeight int, intervalMS, durationMS int64) []Tile {
	if columns < 1 || rows < 1 || tileWidth < 1 || tileHeight < 1 || intervalMS < 1 || durationMS < 1 {
		return nil
	}
	tiles := make([]Tile, 0, columns*rows)
	for index := 0; index < columns*rows; index++ {
		timestamp := int64(index) * intervalMS
		if timestamp >= durationMS {
			break
		}
		x, y := (index%columns)*tileWidth, (index/columns)*tileHeight
		tiles = append(tiles, Tile{Rect: image.Rect(x, y, x+tileWidth, y+tileHeight),
			Position: float64(timestamp) / float64(durationMS), TimestampMS: timestamp})
	}
	return tiles
}

// subImager is an image a rectangle can be cut from without a copy.
type subImager interface {
	SubImage(image.Rectangle) image.Image
}

// PickTile returns the best tile of sprite, or false when every tile was
// dropped.
func PickTile(sprite image.Image, tiles []Tile) (Tile, bool) {
	cutter, ok := sprite.(subImager)
	if !ok {
		return Tile{}, false
	}
	kept := make([]Tile, 0, len(tiles))
	candidates := make([]Candidate, 0, len(tiles))
	for _, tile := range tiles {
		if !tile.Rect.In(sprite.Bounds()) {
			continue
		}
		// The sprite pads each frame to the tile size with black bars; they
		// are no part of the picture, so they are neither scored nor cut.
		tile.Rect = TrimBars(sprite, tile.Rect)
		kept = append(kept, tile)
		candidates = append(candidates, Candidate{Image: cutter.SubImage(tile.Rect), Position: tile.Position,
			TimestampMS: tile.TimestampMS})
	}
	index, found := Pick(candidates)
	if !found {
		return Tile{}, false
	}
	return kept[index], true
}

// TrimBars shrinks rect past the black bars on its edges (letterbox or
// pillarbox padding): whole rows and columns whose every sampled pixel is at
// most Tuning.ClipLow luma. It keeps at least half of each side, so a dark
// frame is left for the picker to drop rather than trimmed away.
func TrimBars(img image.Image, rect image.Rectangle) image.Rectangle {
	dark := func(x, y int) bool {
		r, g, b, _ := img.At(x, y).RGBA()
		return 0.299*float64(r>>8)+0.587*float64(g>>8)+0.114*float64(b>>8) <= Tuning.ClipLow
	}
	const step = 4
	rowDark := func(y int) bool {
		for x := rect.Min.X; x < rect.Max.X; x += step {
			if !dark(x, y) {
				return false
			}
		}
		return true
	}
	columnDark := func(x int) bool {
		for y := rect.Min.Y; y < rect.Max.Y; y += step {
			if !dark(x, y) {
				return false
			}
		}
		return true
	}
	trimmed := rect
	limitY, limitX := rect.Dy()/4, rect.Dx()/4
	for trimmed.Min.Y-rect.Min.Y < limitY && rowDark(trimmed.Min.Y) {
		trimmed.Min.Y++
	}
	for rect.Max.Y-trimmed.Max.Y < limitY && rowDark(trimmed.Max.Y-1) {
		trimmed.Max.Y--
	}
	for trimmed.Min.X-rect.Min.X < limitX && columnDark(trimmed.Min.X) {
		trimmed.Min.X++
	}
	for rect.Max.X-trimmed.Max.X < limitX && columnDark(trimmed.Max.X-1) {
		trimmed.Max.X--
	}
	return trimmed
}
