package transcode

import "testing"

// H.264 level 5.2, which every DeoVR headset decodes: a long side of at most 4096, at most
// 36,864 macroblocks a frame (MaxFS) and at most 2,073,600 a second (MaxMBPS). Past any is level 6.
const (
	deovrH264Side                 = 4096
	deovrH264Macroblocks          = 36_864
	deovrH264MacroblocksPerSecond = 2_073_600
)

func macroblocks(width, height int64) int64 { return ((width + 15) / 16) * ((height + 15) / 16) }

func withinLevel52(width, height int64, fps float64) bool {
	blocks := macroblocks(width, height)
	return width <= deovrH264Side && height <= deovrH264Side && blocks <= deovrH264Macroblocks &&
		float64(blocks)*fps <= deovrH264MacroblocksPerSecond
}

// DeoVR asks for a rung whose box allows a frame past H.264 level
// 5.2 at its frame rate without H.264, so Core copies the source or refuses; and every other rung
// with a box the gateway fitted within level 5.2 at the source frame rate (fitH264 in
// deovr-devices.js: the frame rate is kept and the picture shrinks, aspect kept, even sides).
// Core keeps the source frame rate. Whatever forces a conversion (a bitrate above the rung's, or a
// policy that forces conversion), Core never answers DeoVR with H.264 past level 5.2: not past 4096
// on a side, not past 36,864 macroblocks, and not past 2,073,600 macroblocks a second. This
// asserts that property, not Core's sizing of a conversion, so it holds whichever way Core fits an
// H.264 picture.
func TestDeoVRRungsNeverGetH264PastLevel52(t *testing.T) {
	sources := []struct {
		source       Source
		fps          float64
		boxW, boxH   int64 // the H.264 rung box the gateway seals (fitH264 at fps)
		stereoLayout string
		derived      bool // one eye of a packed frame (DeoVR mono)
	}{
		{Source{VideoCodec: "hevc", Width: 8192, Height: 4096, Bitrate: 120_000_000}, 60, 4096, 2048, "", false},
		{Source{VideoCodec: "hevc", Width: 8192, Height: 4096, Bitrate: 60_000_000}, 90, 3426, 1712, "", false},
		{Source{VideoCodec: "hevc", Width: 2160, Height: 7680, Bitrate: 120_000_000}, 60, 1152, 4096, "", false},
		{Source{VideoCodec: "h264", Width: 2160, Height: 7680, Bitrate: 60_000_000}, 30, 1152, 4096, "", false},
		{Source{VideoCodec: "av1", Width: 8192, Height: 4096, Bitrate: 60_000_000}, 60, 4096, 2048, "", false},
		{Source{VideoCodec: "hevc", Width: 4320, Height: 4320, Bitrate: 60_000_000}, 30, 3072, 3072, "", false},
		{Source{VideoCodec: "hevc", Width: 5760, Height: 5760, Bitrate: 120_000_000}, 60, 2960, 2960, "", false},
		{Source{VideoCodec: "av1", Width: 8192, Height: 8192, Bitrate: 60_000_000}, 90, 2416, 2416, "", false},
		{Source{VideoCodec: "av1", Width: 8192, Height: 8192, Bitrate: 60_000_000}, 120, 2096, 2096, "", false},
		{Source{VideoCodec: "h264", Width: 5000, Height: 4800, Bitrate: 60_000_000}, 60, 3024, 2904, "", false},
		{Source{VideoCodec: "h264", Width: 4096, Height: 2304, Bitrate: 60_000_000}, 60, 3956, 2224, "", false},
		// A right-first 4096 x 8192 top-bottom frame shown as one eye: the eye is 4096 x 4096.
		{Source{VideoCodec: "hevc", Width: 4096, Height: 8192, Bitrate: 60_000_000}, 60, 2960, 2960, "top_bottom", true},
		// A right-first 8192 x 4096 side-by-side frame shown as one eye: 4096 x 4096 too.
		{Source{VideoCodec: "hevc", Width: 8192, Height: 4096, Bitrate: 60_000_000}, 60, 2960, 2960, "side_by_side", true},
		// A right-first 7680 x 4320 side-by-side frame at 30 fps: a 3840 x 4320 eye.
		{Source{VideoCodec: "hevc", Width: 7680, Height: 4320, Bitrate: 60_000_000}, 30, 2886, 3248, "side_by_side", true},
	}
	client := func(codecs []string, width, height int64) Client {
		return Client{Containers: []string{"mp4"}, VideoCodecs: codecs, AudioCodecs: []string{"aac"},
			HDRFormats: []string{"sdr"}, MaxWidth: width, MaxHeight: height, MaxBitrate: 80_000_000,
			AllowRemux: true, AllowTranscode: true}
	}
	for _, test := range sources {
		test.source.Container, test.source.AudioCodec = "mp4", "aac"
		if !withinLevel52(test.boxW, test.boxH, test.fps) {
			t.Fatalf("the gateway box %dx%d at %.0f fps is past level 5.2", test.boxW, test.boxH, test.fps)
		}
		rungs := map[string]Client{
			// A copy rung: its box allows a frame past level 5.2, so H.264 is left out.
			"copy rung": client([]string{"hevc", "vp9", "av1"}, 8192, 8192),
			// The H.264 rung: the gateway's fitted box.
			"H.264 rung": client([]string{"h264", "hevc", "vp9", "av1"}, test.boxW, test.boxH),
		}
		for name, rung := range rungs {
			for _, forced := range []bool{false, true} {
				rung.ForceVideoTranscode = forced || test.derived // a one-eye picture is always converted
				plan, ok := Resolve(test.source, rung)
				if ok && test.derived {
					eye := &EyeRegion{U: 0.5, Width: 0.5, Height: 1}
					if test.stereoLayout == "top_bottom" {
						eye = &EyeRegion{V: 0.5, Width: 1, Height: 0.5}
					}
					ok = ApplyDerived2DEnvelope(&plan, Presentation{StereoLayout: test.stereoLayout, EyeRegion: eye})
				}
				if !ok || plan.Video.OutputCodec != "h264" {
					continue // refused, or not H.264: nothing DeoVR cannot decode
				}
				if !withinLevel52(plan.ExpectedWidth, plan.ExpectedHeight, test.fps) {
					blocks := macroblocks(plan.ExpectedWidth, plan.ExpectedHeight)
					t.Fatalf("%s, %s %dx%d at %.0f fps %s, forced %t: H.264 %dx%d (%d macroblocks, %.0f a second)",
						name, test.source.VideoCodec, test.source.Width, test.source.Height, test.fps,
						test.stereoLayout, forced, plan.ExpectedWidth, plan.ExpectedHeight, blocks,
						float64(blocks)*test.fps)
				}
			}
		}
	}

	// A 4096 x 4096 H.264 box is past level 5.2 though both sides are 4096 (65,536 macroblocks),
	// and 3072 x 3072 is within it at 30 fps but not at 60 (2,211,840 a second).
	if withinLevel52(4096, 4096, 30) || !withinLevel52(3072, 3072, 30) || withinLevel52(3072, 3072, 60) ||
		!withinLevel52(4096, 2160, 60) || withinLevel52(4096, 2304, 60) {
		t.Fatal("level 5.2 limits are wrong")
	}

	// The copy rung copies a source within its bitrate at full size, and refuses one above it.
	within := Source{Container: "mp4", VideoCodec: "hevc", AudioCodec: "aac", Width: 8192, Height: 4096,
		Bitrate: 60_000_000}
	copyRung := client([]string{"hevc", "vp9"}, 8192, 8192)
	if plan, ok := Resolve(within, copyRung); !ok || plan.Video.Action != ActionCopy || plan.ExpectedWidth != 8192 {
		t.Fatalf("copy rung = %+v (ok %t)", plan, ok)
	}
	over := within
	over.Bitrate = 120_000_000
	if plan, ok := Resolve(over, copyRung); ok {
		t.Fatalf("a source above the rung bitrate was planned without H.264: %+v", plan.Video)
	}
}
