package coverpick

import (
	"image"
	"image/color"
	"math"
	"slices"
	"testing"
)

// noise is a deterministic pseudo-random value in [0, 1) for a pixel.
func noise(x, y, seed int) float64 {
	value := uint32(x*73856093) ^ uint32(y*19349663) ^ uint32(seed*83492791)
	value ^= value >> 13
	value *= 0x5bd1e995
	value ^= value >> 15
	return float64(value%1000) / 1000
}

func tile(fill func(x, y int) color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 160, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 160; x++ {
			img.SetRGBA(x, y, fill(x, y))
		}
	}
	return img
}

func clamp(value float64) uint8 {
	return uint8(max(0, min(255, value)))
}

// The six golden tiles.
var (
	black = tile(func(x, y int) color.RGBA {
		level := clamp(6 + 6*noise(x, y, 1))
		return color.RGBA{level, level, level, 255}
	})
	white = tile(func(x, y int) color.RGBA {
		level := clamp(246 + 8*noise(x, y, 2))
		return color.RGBA{level, level, level, 255}
	})
	// A title card: a black field with two lines of white text.
	titleCard = tile(func(x, y int) color.RGBA {
		inText := (y >= 38 && y < 44 || y >= 50 && y < 54) && x >= 40 && x < 120 && (x/3)%2 == 0
		if inText {
			return color.RGBA{235, 235, 235, 255}
		}
		return color.RGBA{4, 4, 4, 255}
	})
	// A blurred frame: broad contrast and colour, but no fine detail.
	blurred = tile(func(x, y int) color.RGBA {
		wave := 60 * math.Sin(float64(x)/25) * math.Cos(float64(y)/20)
		return color.RGBA{clamp(120 + wave), clamp(110 + wave*0.8), clamp(100 + wave*0.3), 255}
	})
	// A title card on a grey field.
	greyTitleCard = tile(func(x, y int) color.RGBA {
		if y >= 40 && y < 46 && x >= 50 && x < 110 && (x/3)%2 == 0 {
			return color.RGBA{250, 250, 250, 255}
		}
		return color.RGBA{96, 96, 96, 255}
	})
	// A sharp, well-exposed scene: varied hues in fine detail.
	sharpScene = tile(func(x, y int) color.RGBA {
		detail := 70 * (noise(x, y, 3) - 0.5)
		switch {
		case y < 30:
			return color.RGBA{clamp(80 + detail), clamp(130 + detail), clamp(190 + detail), 255}
		case x < 60:
			return color.RGBA{clamp(150 + detail), clamp(110 + detail), clamp(60 + detail), 255}
		case x < 110:
			return color.RGBA{clamp(60 + detail), clamp(140 + detail), clamp(70 + detail), 255}
		default:
			return color.RGBA{clamp(170 + detail), clamp(80 + detail), clamp(110 + detail), 255}
		}
	})
	// A skin-only extreme close-up: one skin tone, the same fine detail.
	skinOnly = tile(func(x, y int) color.RGBA {
		detail := 70 * (noise(x, y, 3) - 0.5)
		return color.RGBA{clamp(205 + detail*0.6), clamp(150 + detail*0.6), clamp(125 + detail*0.6), 255}
	})
)

// Black, white and title-card frames are dropped for the reason
// they are; of the rest, a sharp mid-tone scene beats a blurred frame and a
// skin-only close-up.
func TestTheGoldenTilesRankAsExpected(t *testing.T) {
	for name, want := range map[string]struct {
		img     image.Image
		dropped []string
	}{
		"black": {black, []string{"dark"}}, "white": {white, []string{"bright"}},
		"title card": {titleCard, []string{"dark", "clipped"}}, "grey title card": {greyTitleCard, []string{"flat"}},
	} {
		if got := Assess(want.img, 0.5); !slices.Contains(want.dropped, got.Dropped) {
			t.Errorf("%s = %+v; want dropped as one of %q", name, got, want.dropped)
		}
	}
	sharp, blur, skin := Assess(sharpScene, 0.5), Assess(blurred, 0.5), Assess(skinOnly, 0.5)
	for name, got := range map[string]Assessment{"sharp scene": sharp, "blurred": blur, "skin only": skin} {
		if got.Dropped != "" {
			t.Fatalf("%s was dropped as %q", name, got.Dropped)
		}
	}
	if !(sharp.Score > blur.Score && sharp.Score > skin.Score) {
		t.Fatalf("scores sharp %.3f, blurred %.3f, skin only %.3f; want the sharp scene first", sharp.Score,
			blur.Score, skin.Score)
	}
	candidates := []Candidate{
		{Image: black, Position: 0.3, TimestampMS: 3}, {Image: white, Position: 0.35, TimestampMS: 4},
		{Image: titleCard, Position: 0.4, TimestampMS: 5}, {Image: blurred, Position: 0.45, TimestampMS: 6},
		{Image: skinOnly, Position: 0.5, TimestampMS: 7}, {Image: sharpScene, Position: 0.55, TimestampMS: 8},
	}
	if index, ok := Pick(candidates); !ok || candidates[index].Image != sharpScene {
		t.Fatalf("picked %d (%t); want the sharp scene", index, ok)
	}
}

// The first and last 8% are never picked, and equal frames go to
// the earliest, so the pick is deterministic.
func TestThePickSkipsTheEdgesAndBreaksTiesEarliest(t *testing.T) {
	if got := Assess(sharpScene, 0.03); got.Dropped != "edge" {
		t.Fatalf("a frame at 3%% = %+v; want dropped as an edge", got)
	}
	if got := Assess(sharpScene, 0.97); got.Dropped != "edge" {
		t.Fatalf("a frame at 97%% = %+v; want dropped as an edge", got)
	}
	candidates := []Candidate{{Image: sharpScene, Position: 0.4, TimestampMS: 900},
		{Image: sharpScene, Position: 0.6, TimestampMS: 100}}
	if index, ok := Pick(candidates); !ok || index != 1 {
		t.Fatalf("picked %d; want the earliest of two equal frames", index)
	}
	if _, ok := Pick([]Candidate{{Image: black, Position: 0.5}}); ok {
		t.Fatal("a pick from dropped frames only must find none")
	}
}

// A sprite's tiles are laid out row by row from time 0, and the
// best one is cut from the sheet.
func TestPickTileCutsTheBestTileFromASprite(t *testing.T) {
	sheet := image.NewRGBA(image.Rect(0, 0, 320, 180))
	frames := []image.Image{black, sharpScene, blurred, titleCard}
	for index, frame := range frames {
		x, y := (index%2)*160, (index/2)*90
		for py := 0; py < 90; py++ {
			for px := 0; px < 160; px++ {
				sheet.Set(x+px, y+py, frame.At(px, py))
			}
		}
	}
	tiles := SpriteTiles(2, 2, 160, 90, 10_000, 40_000)
	if len(tiles) != 4 || tiles[1].TimestampMS != 10_000 || tiles[1].Rect != image.Rect(160, 0, 320, 90) {
		t.Fatalf("tiles = %+v", tiles)
	}
	best, ok := PickTile(sheet, tiles)
	if !ok || best.TimestampMS != 10_000 {
		t.Fatalf("picked %+v (%t); want the sharp scene's tile at 10 s", best, ok)
	}
}

// A padded tile's black bars are trimmed, and a black tile is
// left whole for the picker to drop.
func TestTrimBarsCutsLetterboxAndPillarboxPadding(t *testing.T) {
	padded := image.NewRGBA(image.Rect(0, 0, 160, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 160; x++ {
			if y >= 12 && y < 78 && x >= 10 && x < 150 {
				padded.Set(x, y, sharpScene.At(x, y))
			} else {
				padded.Set(x, y, color.RGBA{0, 0, 0, 255})
			}
		}
	}
	if got := TrimBars(padded, padded.Bounds()); got != image.Rect(10, 12, 150, 78) {
		t.Fatalf("trimmed to %v; want the picture inside the bars", got)
	}
	if got := TrimBars(black, black.Bounds()); got.Dx() < 80 || got.Dy() < 45 {
		t.Fatalf("a black tile trimmed to %v; want at least half of each side kept", got)
	}
}

// The last-resort grab's candidates spread across the middle of
// the video, inside the edges the picker drops; a very short video has none.
func TestCandidateTimestampsSpreadInsideTheEdges(t *testing.T) {
	got := CandidateTimestamps(100_000)
	want := []int64{10_000, 23_333, 36_666, 50_000, 63_333, 76_666, 90_000}
	if !slices.Equal(got, want) {
		t.Fatalf("candidates = %v; want %v", got, want)
	}
	for _, timestamp := range got {
		if position := float64(timestamp) / 100_000; position < Tuning.EdgeShare || position > 1-Tuning.EdgeShare {
			t.Fatalf("candidate at %v lies in a dropped edge", position)
		}
	}
}

// A short video gets fewer
// candidates, still distinct and inside the edges, rather than none and the
// fixed 20% frame.
func TestAShortVideoStillGetsDistinctCandidates(t *testing.T) {
	for _, duration := range []int64{6_000, 3_000, 1_500, 400} {
		got := CandidateTimestamps(duration)
		if len(got) < 2 {
			t.Fatalf("candidates of a %d ms video = %v; want at least two", duration, got)
		}
		for index, timestamp := range got {
			position := float64(timestamp) / float64(duration)
			if position < Tuning.EdgeShare || position > 1-Tuning.EdgeShare {
				t.Fatalf("candidate %d ms of a %d ms video lies in a dropped edge", timestamp, duration)
			}
			if index > 0 && timestamp <= got[index-1] {
				t.Fatalf("candidates of a %d ms video = %v; want them distinct and in order", duration, got)
			}
		}
	}
	if got := CandidateTimestamps(6_000); got[len(got)-1] < 4_000 {
		t.Fatalf("candidates of a 6 s video = %v; want them spread past its middle", got)
	}
	if got := CandidateTimestamps(1); got != nil {
		t.Fatalf("candidates of a 1 ms video = %v; want none", got)
	}
}

// VR tiles are scored as the raw frame, as
// the spec says (pick a tile; cutting one eye out is not done). A side-by-side tile scores like a
// flat one and its still shows both eyes; a fisheye tile whose eye circles fill it is kept; one
// padded heavily with black is dropped as clipped, so a scene of such tiles keeps the placeholder.
func TestVRTilesAreScoredAsTheRawFrame(t *testing.T) {
	sideBySide := tile(func(x, y int) color.RGBA { return sharpScene.At(x%80*2, y).(color.RGBA) })
	fisheye := func(radius float64) image.Image {
		return tile(func(x, y int) color.RGBA {
			for _, centre := range []float64{40, 120} {
				if math.Hypot(float64(x)-centre, float64(y)-45) < radius {
					return sharpScene.At(x, y).(color.RGBA)
				}
			}
			return color.RGBA{0, 0, 0, 255}
		})
	}
	if got := Assess(sideBySide, 0.5); got.Dropped != "" || got.Score <= 0 {
		t.Fatalf("side-by-side tile = %+v; want it scored as the raw frame", got)
	}
	if got := Assess(fisheye(40), 0.5); got.Dropped != "" {
		t.Fatalf("fisheye tile filled by its eyes = %+v; want it kept", got)
	}
	if got := Assess(fisheye(30), 0.5); got.Dropped != "clipped" {
		t.Fatalf("fisheye tile padded with black = %+v; want it dropped as clipped (the known limit)", got)
	}
}

// Well under 1 ms a sprite tile.
func BenchmarkAssessATile(b *testing.B) {
	for b.Loop() {
		Assess(sharpScene, 0.5)
	}
}

// The same benchmark on a decoded sprite tile's own format.
func BenchmarkAssessAYCbCrTile(b *testing.B) {
	frame := image.NewYCbCr(image.Rect(0, 0, 160, 90), image.YCbCrSubsampleRatio420)
	for y := 0; y < 90; y++ {
		for x := 0; x < 160; x++ {
			r, g, bl, _ := sharpScene.At(x, y).RGBA()
			luma, cb, cr := color.RGBToYCbCr(uint8(r>>8), uint8(g>>8), uint8(bl>>8))
			frame.Y[frame.YOffset(x, y)] = luma
			frame.Cb[frame.COffset(x, y)], frame.Cr[frame.COffset(x, y)] = cb, cr
		}
	}
	for b.Loop() {
		Assess(frame, 0.5)
	}
}
