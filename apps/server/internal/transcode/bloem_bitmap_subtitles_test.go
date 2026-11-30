package transcode

import "testing"

// Bloem: image-based subtitles (Blu-ray PGS, DVD/DVB bitmaps) cannot become WebVTT text; FFmpeg refuses
// ("Subtitle encoding currently only possible from text to text or bitmap to bitmap") and the failed caption
// extraction failed the whole playback. They are omitted instead, as for a client without subtitle support.
func TestResolveOmitsBitmapSubtitlesInsteadOfConvertingToWebVTT(t *testing.T) {
	for _, codec := range []string{"hdmv_pgs_subtitle", "pgssub", "dvd_subtitle", "dvb_subtitle", "xsub"} {
		plan, ok := Resolve(Source{Container: "matroska", VideoCodec: "h264", AudioCodec: "flac",
			SubtitleCodec: codec, Width: 1920, Height: 1080, Bitrate: 33_000_000}, Client{
			Containers: []string{"mp4"}, VideoCodecs: []string{"h264"}, AudioCodecs: []string{"aac"},
			SubtitleFormats: []string{"webvtt"}, MaxWidth: 1920, MaxHeight: 1080,
			MaxBitrate: 20_000_000, AllowRemux: true, AllowTranscode: true})
		if !ok || plan.Subtitle.Action != ActionOmit || plan.Subtitle.OutputCodec != "" {
			t.Fatalf("%s: subtitle plan = %#v ok=%t, want omitted", codec, plan.Subtitle, ok)
		}
		if !contains(plan.ReasonCodes, ReasonSubtitleOmitted) || contains(plan.ReasonCodes, ReasonSubtitleConversionRequired) {
			t.Fatalf("%s: reasons = %v, want subtitle_omitted only", codec, plan.ReasonCodes)
		}
	}
}

func TestResolveStillConvertsTextSubtitlesToWebVTT(t *testing.T) {
	for _, codec := range []string{"subrip", "ass", "mov_text"} {
		plan, ok := Resolve(Source{Container: "matroska", VideoCodec: "h264", AudioCodec: "aac",
			SubtitleCodec: codec, Width: 1920, Height: 1080, Bitrate: 8_000_000}, Client{
			Containers: []string{"mp4"}, VideoCodecs: []string{"h264"}, AudioCodecs: []string{"aac"},
			SubtitleFormats: []string{"webvtt"}, MaxWidth: 1920, MaxHeight: 1080,
			MaxBitrate: 20_000_000, AllowRemux: true, AllowTranscode: true})
		if !ok || plan.Subtitle.Action != ActionTranscode || plan.Subtitle.OutputCodec != "webvtt" {
			t.Fatalf("%s: subtitle plan = %#v ok=%t, want webvtt conversion", codec, plan.Subtitle, ok)
		}
	}
}
