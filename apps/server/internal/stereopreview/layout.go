// Package stereopreview plans the stereo preview of a stereo scene: for each
// eye of a side-by-side or over-under source, a region of that eye's image,
// scaled and packed left|right.
//
//   - Spherical sources (equirectangular 180 or 360, and fisheye lenses whose
//     field of view is known) keep the center of each eye, where projection
//     distortion is lowest, as a square eye (crop "centre").
//   - Rectilinear stereo (3D films) has no distortion to avoid, so each eye
//     is kept whole and scaled to fit, keeping its aspect (crop "full_eye").
//
// The plan is pure geometry. Storage records it in the preview asset's
// identity, so a change of eye size, crop angle or source layout is a new
// asset, and the generator only applies the crops it names. Every crop lies
// inside its own eye's region, rounded inward, so it never takes a pixel of
// the other eye.
package stereopreview

import (
	"errors"
	"math"
	"sort"
	"strings"
)

const (
	// PackingSideBySide is the only packing a stereo preview uses: the left
	// eye on the left half of the frame, the right eye on the right half.
	PackingSideBySide = "side_by_side"

	// CropCentre keeps the center cropDegrees of a spherical eye; CropFullEye
	// keeps a rectilinear eye whole.
	CropCentre  = "centre"
	CropFullEye = "full_eye"

	// DefaultEyeSize is the width and height of each center-cropped eye, and
	// the box a whole eye is fitted into, in pixels.
	DefaultEyeSize int64 = 480
	MinEyeSize     int64 = 128
	// MaxEyeSize keeps the packed frame within the preview geometry bound
	// of 1920 pixels across.
	MaxEyeSize int64 = 960

	// DefaultCropDegrees is the angle, horizontally and vertically, the
	// center crop of each eye covers.
	DefaultCropDegrees int64 = 90
	MinCropDegrees     int64 = 30
	MaxCropDegrees     int64 = 180

	// MinSourceWidth and MinSourceHeight bound the sources a stereo preview
	// is planned for, so every eye crop holds a usable picture.
	MinSourceWidth  int64 = 256
	MinSourceHeight int64 = 128
	// minCropPixels is the smallest crop or eye side a plan accepts.
	minCropPixels int64 = 16
)

// StereoLayouts are the presentation stereo layouts a stereo preview is made
// for, as the catalog stores them.
var StereoLayouts = []string{"side_by_side", "top_bottom"}

// EquirectangularProjections are the spherical projections whose field of
// view the name implies.
var EquirectangularProjections = map[string][2]float64{
	"equirectangular": {360, 180}, "equirectangular_360": {360, 180}, "equirectangular_180": {180, 180},
}

// RectilinearProjections are the projection names of an ordinary (flat)
// picture, whose stereo eyes are kept whole.
var RectilinearProjections = []string{"", "flat", "rectilinear", "2d"}

// FisheyeLenses are the fisheye lens profiles whose field of view is known,
// by the normalized (lower-case) profile name the catalog stores. They match
// the lens words the filename parser records (filenameparser, VR words
// 2.1.0). A fisheye with another profile gets no stereo preview: its picture
// is not cropped from a guessed angle.
var FisheyeLenses = map[string]float64{
	"mkx200":     200, // Fujinon/Kandao MKX200
	"mkx220":     220, // MKX220
	"vrca220":    220, // VR Camera Adapter 220
	"rf52":       190, // Canon RF 5.2mm F2.8 L Dual Fisheye
	"fisheye190": 190, // the parser's FISHEYE190 lens word
}

// NamedFisheyeProjections are the fisheye projection names that state their
// field of view. They are used only when the presentation names no lens.
var NamedFisheyeProjections = map[string]float64{
	"fisheye_180": 180, "fisheye_190": 190, "fisheye_200": 200, "fisheye_220": 220,
}

var ErrNotStereo = errors.New("source has no stereo preview")

// Region is a normalized texture region of the source frame, as presentation
// rendering metadata records each eye.
type Region struct {
	U, V, Width, Height float64
}

// Lens is a fisheye eye's calibration, normalized to its eye region, as
// presentation rendering metadata records it: an equidistant model whose
// normalized radius at angle θ from the axis is FocalScale·θ·(1 + c1·θ² +
// c2·θ⁴ …), measured in RadiusX and RadiusY from CenterX, CenterY.
//
// A calibration with coefficients is a reviewed one and is used as it is.
// Without coefficients the catalog only derived FocalScale from the
// presentation's field of view, which may be generic, so the plan uses the
// lens's own field of view instead, with the recorded center and radius.
type Lens struct {
	FocalScale                         float64
	CenterX, CenterY, RadiusX, RadiusY float64
	Coefficients                       []float64
}

// Source is the rendition and presentation a stereo preview is made from.
type Source struct {
	Width, Height int64
	Projection    string
	StereoLayout  string
	EyeOrder      string
	LensProfile   string
	// LeftEye and RightEye are the presentation's eye regions; zero regions
	// are derived from StereoLayout and EyeOrder.
	LeftEye, RightEye Region
	// LeftLens and RightLens are the fisheye calibration of each eye; zero
	// lenses are the equidistant model of the lens's field of view.
	LeftLens, RightLens Lens
}

// Crop is a pixel rectangle of the source frame.
type Crop struct {
	X      int64 `json:"x"`
	Y      int64 `json:"y"`
	Width  int64 `json:"width"`
	Height int64 `json:"height"`
}

// Layout is a planned stereo preview: what the generator crops from the
// source for each eye, and what the packed clip holds.
type Layout struct {
	Packing   string `json:"packing"`
	Crop      string `json:"crop"`
	EyeWidth  int64  `json:"eyeWidth"`
	EyeHeight int64  `json:"eyeHeight"`
	// CropDegrees is the center crop's angle; zero for a whole eye.
	CropDegrees        int64  `json:"cropDegrees,omitempty"`
	SourceProjection   string `json:"sourceProjection"`
	SourceStereoLayout string `json:"sourceStereoLayout"`
	// SourceLens and SourceFieldOfView name the fisheye lens and the field
	// of view the center crop was measured against.
	SourceLens        string  `json:"sourceLens,omitempty"`
	SourceFieldOfView float64 `json:"sourceFieldOfView,omitempty"`
	SourceWidth       int64   `json:"sourceWidth"`
	SourceHeight      int64   `json:"sourceHeight"`
	Left              Crop    `json:"left"`
	Right             Crop    `json:"right"`
}

// FrameWidth and FrameHeight are the packed clip's dimensions.
func (layout Layout) FrameWidth() int64  { return 2 * layout.EyeWidth }
func (layout Layout) FrameHeight() int64 { return layout.EyeHeight }

// Valid reports whether layout is a plan Plan could have made: a side by
// side packing of two even eyes in bounds, square for a center crop, with
// each crop inside its own half of the source.
func (layout Layout) Valid() bool {
	kind, ok := projectionKind(layout.SourceProjection)
	stereo := normalizedStereoLayout(layout.SourceStereoLayout)
	if !ok || stereo == "" || layout.Packing != PackingSideBySide || layout.EyeWidth%2 != 0 || layout.EyeHeight%2 != 0 ||
		layout.EyeWidth < minCropPixels || layout.EyeHeight < minCropPixels ||
		max(layout.EyeWidth, layout.EyeHeight) > MaxEyeSize || max(layout.EyeWidth, layout.EyeHeight) < MinEyeSize {
		return false
	}
	switch layout.Crop {
	case CropCentre:
		if kind == kindRectilinear || layout.EyeWidth != layout.EyeHeight ||
			layout.CropDegrees < MinCropDegrees || layout.CropDegrees > MaxCropDegrees {
			return false
		}
	case CropFullEye:
		if kind != kindRectilinear || layout.CropDegrees != 0 {
			return false
		}
	default:
		return false
	}
	inside := func(crop Crop) bool {
		return crop.X >= 0 && crop.Y >= 0 && crop.Width >= minCropPixels && crop.Height >= minCropPixels &&
			crop.X%2 == 0 && crop.Y%2 == 0 && crop.Width%2 == 0 && crop.Height%2 == 0 &&
			crop.X+crop.Width <= layout.SourceWidth && crop.Y+crop.Height <= layout.SourceHeight
	}
	// The eyes never share a pixel.
	apart := layout.Left.X+layout.Left.Width <= layout.Right.X || layout.Right.X+layout.Right.Width <= layout.Left.X ||
		layout.Left.Y+layout.Left.Height <= layout.Right.Y || layout.Right.Y+layout.Right.Height <= layout.Left.Y
	return inside(layout.Left) && inside(layout.Right) && apart
}

// Eligible reports whether a presentation with this projection, stereo
// layout and lens profile gets a stereo preview.
func Eligible(projection, stereoLayout, lensProfile string) bool {
	if normalizedStereoLayout(stereoLayout) == "" {
		return false
	}
	kind, ok := projectionKind(projection)
	if !ok {
		return false
	}
	if kind == kindFisheye {
		_, _, ok = fisheyeFieldOfView(projection, lensProfile)
	}
	return ok
}

// Plan plans the stereo preview of source: a center crop of cropDegrees by
// cropDegrees scaled to an eyeSize square for a spherical source, or the
// whole eye fitted into eyeSize by eyeSize for a rectilinear one. It returns
// ErrNotStereo for a source that gets no stereo preview, including a fisheye
// whose lens is unknown, and an error for geometry it cannot crop.
func Plan(source Source, eyeSize, cropDegrees int64) (Layout, error) {
	stereo := normalizedStereoLayout(source.StereoLayout)
	kind, ok := projectionKind(source.Projection)
	if stereo == "" || !ok {
		return Layout{}, ErrNotStereo
	}
	if eyeSize < MinEyeSize || eyeSize > MaxEyeSize || cropDegrees < MinCropDegrees || cropDegrees > MaxCropDegrees {
		return Layout{}, errors.New("stereo preview eye size or crop angle is out of range")
	}
	if source.Width < MinSourceWidth || source.Height < MinSourceHeight {
		return Layout{}, errors.New("stereo preview source is too small")
	}
	left, right := source.LeftEye, source.RightEye
	if left == (Region{}) || right == (Region{}) {
		left, right = defaultEyeRegions(stereo, source.EyeOrder)
	}
	eyeSize &^= 1
	layout := Layout{Packing: PackingSideBySide, SourceProjection: normalize(source.Projection),
		SourceStereoLayout: stereo, SourceWidth: source.Width, SourceHeight: source.Height}
	var crop func(Region, Lens) (Crop, error)
	switch kind {
	case kindRectilinear:
		layout.Crop, layout.SourceProjection = CropFullEye, "rectilinear"
		crop = func(region Region, _ Lens) (Crop, error) { return wholeEye(source.Width, source.Height, region) }
	case kindEquirectangular:
		fov := EquirectangularProjections[layout.SourceProjection]
		layout.Crop, layout.CropDegrees, layout.EyeWidth, layout.EyeHeight = CropCentre, cropDegrees, eyeSize, eyeSize
		crop = func(region Region, _ Lens) (Crop, error) {
			return equirectangularCrop(source.Width, source.Height, region, float64(cropDegrees), fov[0], fov[1])
		}
	case kindFisheye:
		lens, fov, known := fisheyeFieldOfView(source.Projection, source.LensProfile)
		if !known {
			return Layout{}, ErrNotStereo
		}
		layout.Crop, layout.CropDegrees, layout.EyeWidth, layout.EyeHeight = CropCentre, cropDegrees, eyeSize, eyeSize
		layout.SourceLens, layout.SourceFieldOfView = lens, fov
		crop = func(region Region, calibration Lens) (Crop, error) {
			return fisheyeCrop(source.Width, source.Height, region, calibration, float64(cropDegrees), fov)
		}
	}
	var err error
	if layout.Left, err = crop(left, source.LeftLens); err != nil {
		return Layout{}, err
	}
	if layout.Right, err = crop(right, source.RightLens); err != nil {
		return Layout{}, err
	}
	if kind == kindRectilinear {
		// Both eyes are the same size; the packed eye fits the left one into
		// the eye box, keeping its aspect.
		layout.EyeWidth, layout.EyeHeight = fit(layout.Left.Width, layout.Left.Height, eyeSize)
		if layout.EyeWidth < minCropPixels || layout.EyeHeight < minCropPixels {
			return Layout{}, errors.New("stereo preview eye is too narrow")
		}
	}
	return layout, nil
}

type kindOfProjection uint8

const (
	kindEquirectangular kindOfProjection = iota
	kindFisheye
	kindRectilinear
)

func projectionKind(projection string) (kindOfProjection, bool) {
	projection = normalize(projection)
	if _, ok := EquirectangularProjections[projection]; ok {
		return kindEquirectangular, true
	}
	for _, rectilinear := range RectilinearProjections {
		if projection == rectilinear {
			return kindRectilinear, true
		}
	}
	if strings.HasPrefix(projection, "fisheye") {
		return kindFisheye, true
	}
	return 0, false
}

// fisheyeFieldOfView is a fisheye's lens and field of view: the named lens
// profile's, or, with no profile, the angle a projection name states. An
// unknown profile, or no profile and a projection without an angle, is not
// known.
func fisheyeFieldOfView(projection, lensProfile string) (string, float64, bool) {
	if lens := normalize(lensProfile); lens != "" {
		fov, ok := FisheyeLenses[lens]
		return lens, fov, ok
	}
	fov, ok := NamedFisheyeProjections[normalize(projection)]
	return "", fov, ok
}

// equirectangularCrop is the center of one eye's region covering degrees of
// a field of view horizontal by vertical. Equirectangular images map angle
// linearly to distance along both axes, so the crop is the same fraction of
// the eye as degrees is of its field of view.
func equirectangularCrop(width, height int64, region Region, degrees, horizontal, vertical float64) (Crop, error) {
	x0, y0, x1, y1, err := eyeBounds(width, height, region)
	if err != nil {
		return Crop{}, err
	}
	halfWidth := (x1 - x0) * math.Min(1, degrees/horizontal) / 2
	halfHeight := (y1 - y0) * math.Min(1, degrees/vertical) / 2
	centreX, centreY := (x0+x1)/2, (y0+y1)/2
	return inward(centreX-halfWidth, centreY-halfHeight, centreX+halfWidth, centreY+halfHeight, x0, y0, x1, y1)
}

// fisheyeCrop is the region of one eye within degrees/2 of the lens axis,
// by the lens calibration (see Lens): centered on the calibrated center, and
// as wide and tall as the calibrated radius at that angle. An angle past the
// lens's field of view is held to it.
func fisheyeCrop(width, height int64, region Region, lens Lens, degrees, fieldOfView float64) (Crop, error) {
	x0, y0, x1, y1, err := eyeBounds(width, height, region)
	if err != nil {
		return Crop{}, err
	}
	limit := fieldOfView * math.Pi / 360
	theta := math.Min(degrees*math.Pi/360, limit)
	if lens.CenterX == 0 && lens.CenterY == 0 && lens.RadiusX == 0 && lens.RadiusY == 0 {
		lens.CenterX, lens.CenterY, lens.RadiusX, lens.RadiusY = .5, .5, .5, .5
	}
	focalScale := 1 / limit
	polynomial := 1.0
	if len(lens.Coefficients) > 0 && lens.FocalScale > 0 {
		focalScale = lens.FocalScale
		power := theta * theta
		for _, coefficient := range lens.Coefficients {
			polynomial += coefficient * power
			power *= theta * theta
		}
	}
	radial := focalScale * theta * polynomial
	finite := func(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
	if !finite(radial) || radial <= 0 || !finite(lens.CenterX) || !finite(lens.CenterY) ||
		!finite(lens.RadiusX) || !finite(lens.RadiusY) || lens.RadiusX <= 0 || lens.RadiusY <= 0 {
		return Crop{}, errors.New("stereo preview lens calibration is invalid")
	}
	eyeWidth, eyeHeight := x1-x0, y1-y0
	centreX, centreY := x0+lens.CenterX*eyeWidth, y0+lens.CenterY*eyeHeight
	halfWidth, halfHeight := radial*lens.RadiusX*eyeWidth, radial*lens.RadiusY*eyeHeight
	return inward(centreX-halfWidth, centreY-halfHeight, centreX+halfWidth, centreY+halfHeight, x0, y0, x1, y1)
}

func wholeEye(width, height int64, region Region) (Crop, error) {
	x0, y0, x1, y1, err := eyeBounds(width, height, region)
	if err != nil {
		return Crop{}, err
	}
	return inward(x0, y0, x1, y1, x0, y0, x1, y1)
}

// inward is the even-aligned pixel rectangle inside the wanted rectangle and
// inside the eye: its edges are rounded toward the rectangle's inside, so it
// never takes a pixel beyond its eye's region, of the other eye or outside
// the frame.
func inward(left, top, right, bottom, eyeLeft, eyeTop, eyeRight, eyeBottom float64) (Crop, error) {
	const epsilon = 1e-6
	x0, y0 := ceilEven(math.Max(left, eyeLeft)-epsilon), ceilEven(math.Max(top, eyeTop)-epsilon)
	x1, y1 := floorEven(math.Min(right, eyeRight)+epsilon), floorEven(math.Min(bottom, eyeBottom)+epsilon)
	crop := Crop{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
	if crop.Width < minCropPixels || crop.Height < minCropPixels {
		return Crop{}, errors.New("stereo preview eye crop is too small")
	}
	return crop, nil
}

func eyeBounds(width, height int64, region Region) (float64, float64, float64, float64, error) {
	finite := func(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
	if !finite(region.U) || !finite(region.V) || !finite(region.Width) || !finite(region.Height) ||
		region.U < 0 || region.V < 0 || region.Width <= 0 || region.Height <= 0 ||
		region.U+region.Width > 1.0000001 || region.V+region.Height > 1.0000001 {
		return 0, 0, 0, 0, errors.New("stereo preview eye region is invalid")
	}
	x0, y0, x1, y1 := pixelBounds(width, height, region)
	return x0, y0, x1, y1, nil
}

func pixelBounds(width, height int64, region Region) (float64, float64, float64, float64) {
	x0, y0 := region.U*float64(width), region.V*float64(height)
	return x0, y0, math.Min(float64(width), x0+region.Width*float64(width)),
		math.Min(float64(height), y0+region.Height*float64(height))
}

// fit scales width by height to fit a box by box square, keeping its aspect,
// with even sides.
func fit(width, height, box int64) (int64, int64) {
	if width >= height {
		return box &^ 1, int64(math.Floor(float64(box)*float64(height)/float64(width))) &^ 1
	}
	return int64(math.Floor(float64(box)*float64(width)/float64(height))) &^ 1, box &^ 1
}

func defaultEyeRegions(stereo, eyeOrder string) (Region, Region) {
	left, right := Region{U: 0, V: 0, Width: .5, Height: 1}, Region{U: .5, V: 0, Width: .5, Height: 1}
	if stereo == "top_bottom" {
		left, right = Region{U: 0, V: 0, Width: 1, Height: .5}, Region{U: 0, V: .5, Width: 1, Height: .5}
	}
	if normalize(eyeOrder) == "right_first" {
		left, right = right, left
	}
	return left, right
}

func normalizedStereoLayout(value string) string {
	switch normalize(value) {
	case "side_by_side", "sbs":
		return "side_by_side"
	case "top_bottom", "over_under", "tb":
		return "top_bottom"
	}
	return ""
}

// SortedKeys returns a map's keys in order, for building deterministic SQL
// from FisheyeLenses, NamedFisheyeProjections and EquirectangularProjections.
func SortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func ceilEven(value float64) int64 {
	rounded := int64(math.Ceil(value))
	if rounded%2 != 0 {
		rounded++
	}
	return rounded
}

func floorEven(value float64) int64 { return int64(math.Floor(value)) &^ 1 }

func normalize(value string) string { return strings.ToLower(strings.TrimSpace(value)) }
