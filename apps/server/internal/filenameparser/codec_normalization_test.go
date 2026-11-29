package filenameparser_test

import (
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/filenameparser"
)

func TestParseNormalizesDottedH26xCodecSpellingsCaseInsensitively(t *testing.T) {
	cases := map[string]string{
		"Movie.Title.2020.1080p.H.264-GRP.mkv": "H.264",
		"Movie.Title.2020.1080p.h.265-GRP.mkv": "HEVC",
		"Movie Title 2020 2160p H.265 HDR.mkv": "HEVC",
		"Movie.Title.2020.720p.h.263-GRP.mkv":  "",
	}
	for path, want := range cases {
		result := filenameparser.Parse(filenameparser.Input{RelativePath: path,
			Now: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)})
		if result.Technical.VideoCodec != want {
			t.Fatalf("%s: video codec = %q, want %q", path, result.Technical.VideoCodec, want)
		}
	}
}

func BenchmarkParseReleaseName(b *testing.B) {
	input := filenameparser.Input{RelativePath: "Studio/2024/Movie.Title.2024.2160p.UHD.BluRay.H.265.10bit.HDR.DTS-HD.MA.5.1-GRP.mkv",
		Now: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)}
	b.ReportAllocs()
	for b.Loop() {
		filenameparser.Parse(input)
	}
}
