package filenameparser

import "testing"

func TestDetectVRNamingConventions(t *testing.T) {
	tests := []struct {
		name, path         string
		explicit           bool
		projection, stereo string
		lens               string
		fov                float64
		degrees            int
		eyeOrder           string
	}{
		// SLR's suffixes put the field of view next to the packing.
		{name: "slr lr 180", path: "SLR Originals/Studio_Title_LR_180.mp4", explicit: true,
			projection: "equirectangular_180", stereo: "side_by_side", fov: 180, degrees: 180},
		{name: "slr 180 lr", path: "studio-title-180_LR.mp4", explicit: true,
			projection: "equirectangular_180", stereo: "side_by_side", fov: 180, degrees: 180},
		{name: "slr 7k 180 lr", path: "studio_title_7k_180_LR.mp4", explicit: true,
			projection: "equirectangular_180", stereo: "side_by_side", fov: 180, degrees: 180},
		{name: "deovr 180x180 3dh", path: "mixvr-bouncy-bridesmaids-180_180x180_3dh_LR.mp4", explicit: true,
			projection: "equirectangular_180", stereo: "side_by_side", fov: 180, degrees: 180},
		{name: "deovr 3dh 180", path: "Scene_3dh_180.mp4", explicit: true,
			projection: "equirectangular_180", stereo: "side_by_side", fov: 180, degrees: 180},
		{name: "top bottom 360", path: "Scene_360_TB.mp4", explicit: true,
			projection: "equirectangular_360", stereo: "top_bottom", fov: 360, degrees: 360},
		{name: "3dv 360", path: "Scene_3dv_360.mp4", explicit: true,
			projection: "equirectangular_360", stereo: "top_bottom", fov: 360, degrees: 360},
		{name: "right first", path: "Scene_180_RL.mp4", explicit: true,
			projection: "equirectangular_180", stereo: "side_by_side", fov: 180, degrees: 180, eyeOrder: "right_first"},
		{name: "legacy vr180", path: "VirtualTulip/clip.vr180.3630p.mp4", explicit: true,
			projection: "equirectangular_180", fov: 180, degrees: 180},
		{name: "legacy oculus 180", path: "BaDuckVR_Tilda_Bello_oculus_180.mp4", explicit: true,
			projection: "equirectangular_180", fov: 180, degrees: 180},
		{name: "studio-prefixed vr180", path: "BaDuckVR180_Scene.mp4", explicit: true,
			projection: "equirectangular_180", fov: 180, degrees: 180},
		{name: "hyphenated side-by-side", path: "clip_180_side-by-side.mp4", explicit: true,
			projection: "equirectangular_180", stereo: "side_by_side", fov: 180, degrees: 180},
		{name: "hyphenated over-under", path: "clip-360-over-under.mp4", explicit: true,
			projection: "equirectangular_360", stereo: "top_bottom", fov: 360, degrees: 360},
		// "mono" is no VR marker: next to a number it stays a hint.
		{name: "mono next to 360", path: "scene_mono_360.mp4", stereo: "mono", degrees: 360},
		{name: "180 mono", path: "scene_180_mono.mp4", stereo: "mono", degrees: 180},
		{name: "vr180 mono", path: "scene_vr180_mono.mp4", explicit: true, projection: "equirectangular_180",
			stereo: "mono", fov: 180, degrees: 180},
		{name: "hyphenated right-first", path: "clip_180_LR_right-first.mp4", explicit: true,
			projection: "equirectangular_180", stereo: "side_by_side", fov: 180, degrees: 180, eyeOrder: "right_first"},
		{name: "vr360 between hyphens", path: "Studio-Scene-VR360-4K.mp4", explicit: true,
			projection: "equirectangular_360", fov: 360, degrees: 360},
		// Fisheye lenses map to the fisheye projections Core models, with the
		// lens recorded.
		{name: "mkx200", path: "Studio_Scene_MKX200_LR.mp4", explicit: true,
			projection: "fisheye_200", stereo: "side_by_side", lens: "MKX200", fov: 200},
		{name: "mkx220", path: "studio-scene-mkx220.mp4", explicit: true, projection: "fisheye_220", lens: "MKX220", fov: 220},
		{name: "vrca220", path: "Scene.VRCA220.8K.mp4", explicit: true, projection: "fisheye_220", lens: "VRCA220", fov: 220},
		{name: "rf52", path: "Scene_RF52_180.mp4", explicit: true, projection: "fisheye_190", lens: "RF52", fov: 190,
			degrees: 180},
		{name: "fisheye190", path: "Scene_FISHEYE190.mp4", explicit: true, projection: "fisheye_190", lens: "FISHEYE190",
			fov: 190},
		{name: "lens beats equirectangular word", path: "Scene_vr180_MKX200.mp4", explicit: true,
			projection: "fisheye_200", lens: "MKX200", fov: 200, degrees: 0},
		{name: "fisheye200 projection word", path: "Scene_fisheye200.mp4", explicit: true, projection: "fisheye_200",
			fov: 200},
		// Stereo words alone, and bare numbers, are hints, not proof.
		{name: "3dh alone", path: "Scene_3dh.mp4", stereo: "side_by_side"},
		{name: "3dv alone", path: "Scene_3dv.mp4", stereo: "top_bottom"},
		{name: "flat 3d film", path: "Aviary.2009.3D.HSBS.1080p.mkv", stereo: "side_by_side"},
		{name: "bare 180", path: "Scene_180.mp4", degrees: 180},
		{name: "title 360 degrees", path: "360 Degrees of Summer.mp4", degrees: 360},
		{name: "year", path: "Summer.Movie.2018.1080p.mkv"},
		{name: "1800", path: "Scene_oculus_1800.mp4"},
		{name: "not oculus", path: "Scene_notoculus_180.mp4", degrees: 180},
		{name: "folder only", path: "vr/oculus_180/LR_180/Scene.mp4"},
		{name: "8k studio name", path: "something-sweet-8K.mp4"},
		{name: "dimensions in name", path: "vxwz-7K-7260x3630.mp4"},
		// Markers match whole tokens, never substrings.
		{name: "vr1800", path: "Studio_vr1800.mp4"},
		{name: "vr1800p", path: "Studio.vr1800p.mp4"},
		{name: "vr3600", path: "Studio vr3600.mp4"},
		{name: "vr180 inside a number", path: "Studio_2vr180.mp4"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			hint := DetectVR(test.path)
			if hint.Explicit != test.explicit || hint.Projection != test.projection || hint.StereoLayout != test.stereo ||
				hint.LensProfile != test.lens || hint.HorizontalFOV != test.fov || hint.Degrees != test.degrees ||
				hint.EyeOrder != test.eyeOrder {
				t.Fatalf("DetectVR(%q) = %#v", test.path, hint)
			}
			if test.lens != "" && hint.VerticalFOV != test.fov {
				t.Fatalf("fisheye vertical field of view = %v, want %v", hint.VerticalFOV, test.fov)
			}
		})
	}
}

// The release parser reads the same VR word table, so a new VR word is a
// technical token and stays out of the title.
func TestParserSharesVRWordTable(t *testing.T) {
	for word, entry := range vrWords {
		kind, value := classifyTechnical(word)
		if kind != entry.kind || value != entry.value {
			t.Fatalf("classifyTechnical(%q) = %s %s, want %s %s", word, kind, value, entry.kind, entry.value)
		}
	}
	result := Parse(Input{RelativePath: "Studio/Sunset Beach 3dh MKX220.mp4"})
	if result.Title != "Sunset Beach" || result.Technical.StereoLayout != "side_by_side" ||
		result.Technical.LensProfile != "MKX220" || result.ParserVersion != Version {
		t.Fatalf("VR words were not parsed as technical tokens: %#v", result)
	}
}
