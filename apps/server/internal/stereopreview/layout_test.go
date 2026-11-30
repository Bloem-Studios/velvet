package stereopreview

import (
	"errors"
	"math"
	"testing"
)

func TestPlanCentreCropsEachEye(t *testing.T) {
	cases := []struct {
		name        string
		source      Source
		left, right Crop
	}{
		{"180 side by side", Source{Width: 4096, Height: 2048, Projection: "equirectangular_180", StereoLayout: "side_by_side"},
			Crop{X: 512, Y: 512, Width: 1024, Height: 1024}, Crop{X: 2560, Y: 512, Width: 1024, Height: 1024}},
		{"180 over under", Source{Width: 2048, Height: 4096, Projection: "equirectangular_180", StereoLayout: "top_bottom"},
			Crop{X: 512, Y: 512, Width: 1024, Height: 1024}, Crop{X: 512, Y: 2560, Width: 1024, Height: 1024}},
		{"360 side by side", Source{Width: 8192, Height: 2048, Projection: "equirectangular_360", StereoLayout: "side_by_side"},
			Crop{X: 1536, Y: 512, Width: 1024, Height: 1024}, Crop{X: 5632, Y: 512, Width: 1024, Height: 1024}},
		{"360 over under", Source{Width: 4096, Height: 4096, Projection: "equirectangular_360", StereoLayout: "top_bottom"},
			Crop{X: 1536, Y: 512, Width: 1024, Height: 1024}, Crop{X: 1536, Y: 2560, Width: 1024, Height: 1024}},
		{"fisheye named 200 degrees", Source{Width: 4000, Height: 2000, Projection: "fisheye_200", StereoLayout: "side_by_side"},
			Crop{X: 550, Y: 550, Width: 900, Height: 900}, Crop{X: 2550, Y: 550, Width: 900, Height: 900}},
		{"right eye first swaps the halves", Source{Width: 4096, Height: 2048, Projection: "equirectangular_180",
			StereoLayout: "side_by_side", EyeOrder: "right_first"},
			Crop{X: 2560, Y: 512, Width: 1024, Height: 1024}, Crop{X: 512, Y: 512, Width: 1024, Height: 1024}},
		{"rendering eye regions win", Source{Width: 4096, Height: 2048, Projection: "equirectangular_180",
			StereoLayout: "side_by_side", LeftEye: Region{U: .5, Width: .5, Height: 1}, RightEye: Region{Width: .5, Height: 1}},
			Crop{X: 2560, Y: 512, Width: 1024, Height: 1024}, Crop{X: 512, Y: 512, Width: 1024, Height: 1024}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			layout, err := Plan(test.source, DefaultEyeSize, DefaultCropDegrees)
			if err != nil {
				t.Fatal(err)
			}
			if layout.Left != test.left || layout.Right != test.right {
				t.Fatalf("crops = %+v | %+v, want %+v | %+v", layout.Left, layout.Right, test.left, test.right)
			}
			if layout.Packing != PackingSideBySide || layout.Crop != CropCentre || layout.EyeWidth != 480 ||
				layout.EyeHeight != 480 || layout.FrameWidth() != 960 || layout.FrameHeight() != 480 || !layout.Valid() {
				t.Fatalf("layout = %+v", layout)
			}
		})
	}
}

// Each known fisheye lens is cropped against its own field of view: the
// center 90 degrees of an equidistant image circle filling a 2000 px eye is
// 2000·90/fov pixels across.
func TestPlanCropsFisheyeByTheLensFieldOfView(t *testing.T) {
	for _, lens := range []struct {
		profile, projection string
		fov                 float64
	}{
		{"MKX200", "fisheye_200", 200},
		{"mkx220", "fisheye", 220},
		{"VRCA220", "fisheye", 220},
		{"RF52", "fisheye", 190},
		{"FISHEYE190", "fisheye_190", 190},
		// A named lens wins over the angle a projection name states.
		{"MKX220", "fisheye_200", 220},
	} {
		t.Run(lens.profile, func(t *testing.T) {
			layout, err := Plan(Source{Width: 4000, Height: 2000, Projection: lens.projection, StereoLayout: "side_by_side",
				LensProfile: lens.profile}, DefaultEyeSize, DefaultCropDegrees)
			if err != nil {
				t.Fatal(err)
			}
			want := int64(math.Floor(2000*90/lens.fov)) &^ 1
			if diff := layout.Left.Width - want; diff < -2 || diff > 0 || layout.Left.Width != layout.Left.Height ||
				layout.Right.Width != layout.Left.Width || layout.SourceFieldOfView != lens.fov ||
				layout.SourceLens == "" || !layout.Valid() {
				t.Fatalf("%s crop = %+v, want about %d px across", lens.profile, layout, want)
			}
			if centre := float64(layout.Left.X) + float64(layout.Left.Width)/2; math.Abs(centre-1000) > 2 {
				t.Fatalf("%s left crop is centered at %.1f, want 1000", lens.profile, centre)
			}
		})
	}
	for _, unknown := range []Source{
		{Width: 4000, Height: 2000, Projection: "fisheye_200", StereoLayout: "side_by_side", LensProfile: "homemade190"},
		{Width: 4000, Height: 2000, Projection: "fisheye", StereoLayout: "side_by_side"},
		{Width: 4000, Height: 2000, Projection: "fisheye_235", StereoLayout: "side_by_side"},
	} {
		if _, err := Plan(unknown, DefaultEyeSize, DefaultCropDegrees); !errors.Is(err, ErrNotStereo) {
			t.Fatalf("unknown lens %q/%q planned: %v", unknown.LensProfile, unknown.Projection, err)
		}
		if Eligible(unknown.Projection, unknown.StereoLayout, unknown.LensProfile) {
			t.Fatalf("unknown lens %q/%q is eligible", unknown.LensProfile, unknown.Projection)
		}
	}
}

func TestPlanUsesAReviewedLensCalibration(t *testing.T) {
	// A reviewed calibration: the axis is right of the eye's middle and the
	// image circle is smaller than the eye, so the crop follows both.
	lens := Lens{FocalScale: 1 / (100 * math.Pi / 180), CenterX: .55, CenterY: .5, RadiusX: .4, RadiusY: .4,
		Coefficients: []float64{0}}
	layout, err := Plan(Source{Width: 4000, Height: 2000, Projection: "fisheye_200", StereoLayout: "side_by_side",
		LensProfile: "MKX200", LeftLens: lens, RightLens: lens}, DefaultEyeSize, DefaultCropDegrees)
	if err != nil {
		t.Fatal(err)
	}
	// Radius at 45 degrees: 0.45 of the circle, 0.45·0.4·2000 = 360 px.
	if layout.Left != (Crop{X: 740, Y: 640, Width: 720, Height: 720}) ||
		layout.Right != (Crop{X: 2740, Y: 640, Width: 720, Height: 720}) {
		t.Fatalf("calibrated crops = %+v | %+v", layout.Left, layout.Right)
	}
}

// An eye boundary on an odd pixel is rounded inward on both sides, so no
// crop takes a pixel of the other eye.
func TestPlanRoundsCropsInsideOddSizedEyes(t *testing.T) {
	for _, source := range []Source{
		{Width: 1002, Height: 501, Projection: "equirectangular_180", StereoLayout: "side_by_side"},
		{Width: 1001, Height: 500, Projection: "equirectangular_180", StereoLayout: "side_by_side"},
		{Width: 501, Height: 1002, Projection: "equirectangular_180", StereoLayout: "top_bottom"},
		{Width: 1001, Height: 1001, Projection: "equirectangular_360", StereoLayout: "top_bottom"},
		{Width: 3842, Height: 1081, Projection: "rectilinear", StereoLayout: "side_by_side"},
		{Width: 1921, Height: 2161, Projection: "rectilinear", StereoLayout: "top_bottom"},
		{Width: 1002, Height: 501, Projection: "fisheye_190", StereoLayout: "side_by_side"},
	} {
		layout, err := Plan(source, DefaultEyeSize, DefaultCropDegrees)
		if err != nil {
			t.Fatalf("%+v: %v", source, err)
		}
		left, right := defaultEyeRegions(normalizedStereoLayout(source.StereoLayout), "")
		for _, eye := range []struct {
			crop   Crop
			region Region
		}{{layout.Left, left}, {layout.Right, right}} {
			x0, y0, x1, y1 := pixelBounds(source.Width, source.Height, eye.region)
			if float64(eye.crop.X) < x0 || float64(eye.crop.Y) < y0 ||
				float64(eye.crop.X+eye.crop.Width) > x1 || float64(eye.crop.Y+eye.crop.Height) > y1 {
				t.Fatalf("%+v: crop %+v leaves its eye [%.1f,%.1f]-[%.1f,%.1f]", source, eye.crop, x0, y0, x1, y1)
			}
		}
		if !layout.Valid() {
			t.Fatalf("%+v: layout %+v is not valid", source, layout)
		}
	}
}

func TestPlanKeepsWholeEyesOfStereoFilms(t *testing.T) {
	sbs, err := Plan(Source{Width: 3840, Height: 1080, Projection: "rectilinear", StereoLayout: "side_by_side"},
		DefaultEyeSize, DefaultCropDegrees)
	if err != nil {
		t.Fatal(err)
	}
	if sbs.Crop != CropFullEye || sbs.CropDegrees != 0 || sbs.SourceProjection != "rectilinear" ||
		sbs.Left != (Crop{Width: 1920, Height: 1080}) || sbs.Right != (Crop{X: 1920, Width: 1920, Height: 1080}) ||
		sbs.EyeWidth != 480 || sbs.EyeHeight != 270 || sbs.FrameWidth() != 960 || !sbs.Valid() {
		t.Fatalf("side-by-side film = %+v", sbs)
	}
	// Half-height over-under: each eye 1920x540 shows 16:9 squeezed; the
	// plan keeps the stored aspect and leaves display aspect to the player.
	ou, err := Plan(Source{Width: 1080, Height: 1920, Projection: "", StereoLayout: "top_bottom", EyeOrder: "right_first"},
		DefaultEyeSize, DefaultCropDegrees)
	if err != nil {
		t.Fatal(err)
	}
	if ou.Crop != CropFullEye || ou.Left != (Crop{Y: 960, Width: 1080, Height: 960}) ||
		ou.Right != (Crop{Width: 1080, Height: 960}) || ou.EyeWidth != 480 || ou.EyeHeight != 426 || !ou.Valid() {
		t.Fatalf("over-under film = %+v", ou)
	}
	if !Eligible("rectilinear", "side_by_side", "") || !Eligible("flat", "top_bottom", "") {
		t.Fatal("stereo films are not eligible")
	}
}

func TestPlanUsesTheConfiguredEyeSizeAndAngle(t *testing.T) {
	layout, err := Plan(Source{Width: 4096, Height: 2048, Projection: "equirectangular_180", StereoLayout: "sbs"}, 640, 120)
	if err != nil {
		t.Fatal(err)
	}
	// 120 of 180 degrees of a 2048 eye is 1365.3, centered on 1024, rounded
	// inward: 342 to 1706.
	if layout.EyeWidth != 640 || layout.CropDegrees != 120 || layout.Left.X != 342 || layout.Left.Width != 1364 ||
		layout.SourceStereoLayout != "side_by_side" {
		t.Fatalf("layout = %+v", layout)
	}
}

func TestPlanLeavesMonoAndCubemapAlone(t *testing.T) {
	for _, source := range []Source{
		{Width: 4096, Height: 2048, Projection: "equirectangular_360", StereoLayout: "mono"},
		{Width: 1920, Height: 1080, Projection: "rectilinear", StereoLayout: "mono"},
		{Width: 3840, Height: 2560, Projection: "cubemap_360", StereoLayout: "top_bottom"},
	} {
		if _, err := Plan(source, DefaultEyeSize, DefaultCropDegrees); !errors.Is(err, ErrNotStereo) {
			t.Fatalf("%+v planned: %v", source, err)
		}
		if Eligible(source.Projection, source.StereoLayout, "") {
			t.Fatalf("%+v is eligible", source)
		}
	}
	if _, err := Plan(Source{Width: 200, Height: 100, Projection: "equirectangular_180", StereoLayout: "side_by_side"},
		DefaultEyeSize, DefaultCropDegrees); err == nil {
		t.Fatal("tiny source planned")
	}
	if _, err := Plan(Source{Width: 4096, Height: 2048, Projection: "equirectangular_180", StereoLayout: "side_by_side"},
		2000, DefaultCropDegrees); err == nil {
		t.Fatal("oversized eye planned")
	}
}
