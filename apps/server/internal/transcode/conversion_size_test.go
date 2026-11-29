package transcode

import "testing"

// conversionSizeContract is the picture an ordinary conversion produces: the
// source, the box a client asks for, then Core's expected size (Resolve: one
// scale for both sides, each floored and made even). The gateway's DeoVR port
// (conversionSize in apps/web/src/modules/webxr/server/derived-2d-size.js)
// checks itself against the same table, so the video JSON advertises it.
var conversionSizeContract = []struct{ width, height, boxW, boxH, pictureW, pictureH int64 }{
	{5760, 2880, 2960, 1480, 2958, 1478},
	{8192, 4096, 4096, 2048, 4096, 2048},
	{3840, 2160, 3840, 2160, 3840, 2160},
	{5000, 4800, 3024, 2904, 3024, 2902},
	{5760, 2880, 4096, 2048, 4096, 2048},
	{8192, 4096, 3426, 1712, 3424, 1712},
	{3072, 3072, 2096, 2096, 2096, 2096},
	{4096, 2048, 2960, 1480, 2960, 1480},
	{2160, 7680, 1152, 4096, 1152, 4096},
	{5760, 2880, 2160, 1080, 2160, 1080},
	{8192, 4096, 2880, 1440, 2880, 1440},
}

// Core's conversion size, which is not always the
// box: 5760 x 2880 in a 2960 x 1480 box is 2958 x 1478.
func TestConversionSizeContract(t *testing.T) {
	for _, row := range conversionSizeContract {
		plan, ok := Resolve(Source{Container: "mp4", VideoCodec: "hevc", AudioCodec: "aac", Width: row.width,
			Height: row.height, Bitrate: 1}, Client{Containers: []string{"mp4"}, VideoCodecs: []string{"h264"},
			AudioCodecs: []string{"aac"}, HDRFormats: []string{"sdr"}, MaxWidth: row.boxW, MaxHeight: row.boxH,
			MaxBitrate: 80_000_000, AllowTranscode: true})
		if !ok || plan.ExpectedWidth != row.pictureW || plan.ExpectedHeight != row.pictureH {
			t.Fatalf("%+v: Core expects %dx%d (ok %t)", row, plan.ExpectedWidth, plan.ExpectedHeight, ok)
		}
	}
}
