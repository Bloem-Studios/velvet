package generatedassets

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The seek video decodes keyframes only, keeps one eye, drops
// audio, and encodes small keyframe-dense H.264, on the GPU first.
func TestSeekVideoArgsDecodeKeyframesAndKeepOneEye(t *testing.T) {
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetVideo), Width: 480, Height: 480,
		DurationMS: 600_000, Eye: storage.SeekVideoEyeRightHalf}
	software := strings.Join(seekVideoArgs(ffmpegGenerator{path: "ffmpeg"}, "in.mp4", "out.mp4", params), " ")
	for _, want := range []string{"-skip_frame nokey -i in.mp4", "crop=trunc(iw/4)*2:ih:iw-trunc(iw/4)*2:0,fps=2,scale=480:480",
		"tpad=stop_mode=clone:stop=-1", "-t 600.000", "-progress pipe:1", "-an", "-c:v libx264",
		"-g 2 -keyint_min 2", "-sc_threshold 0", "-movflags +faststart", "out.mp4"} {
		if !strings.Contains(software, want) {
			t.Fatalf("software seek video args %q lack %q", software, want)
		}
	}
	if strings.Contains(software, "vaapi") {
		t.Fatalf("software seek video used the GPU: %s", software)
	}
	hardware := strings.Join(seekVideoArgs(ffmpegGenerator{path: "ffmpeg", hwaccel: "vaapi", device: "/dev/dri/renderD128"},
		"in.mp4", "out.mp4", params), " ")
	for _, want := range []string{"-hwaccel vaapi -hwaccel_device /dev/dri/renderD128 -hwaccel_output_format vaapi -skip_frame nokey",
		"scale_vaapi=w=960:h=480", "hwdownload,format=nv12,crop=trunc(iw/4)*2:ih:iw-trunc(iw/4)*2:0,fps=2"} {
		if !strings.Contains(hardware, want) {
			t.Fatalf("VAAPI seek video args %q lack %q", hardware, want)
		}
	}
	params.Eye, params.Width, params.Height = "", 320, 320
	flat := strings.Join(seekVideoArgs(ffmpegGenerator{path: "ffmpeg"}, "in.mp4", "out.mp4", params), " ")
	if strings.Contains(flat, "crop=") || !strings.Contains(flat, "scale=320:320") {
		t.Fatalf("flat seek video args = %s", flat)
	}
	topBottom := strings.Join(seekVideoArgs(ffmpegGenerator{path: "ffmpeg", hwaccel: "vaapi"}, "in.mp4", "out.mp4",
		GenerateThumbnailParams{Width: 480, Height: 480, DurationMS: 1_000, Eye: storage.SeekVideoEyeTopHalf}), " ")
	if !strings.Contains(topBottom, "scale_vaapi=w=480:h=960") || !strings.Contains(topBottom, "crop=iw:trunc(ih/4)*2:0:0") {
		t.Fatalf("top-bottom seek video args = %s", topBottom)
	}
}

func TestSeekVideoValidationAcceptsOnlySilentSmallFullLengthH264(t *testing.T) {
	params := GenerateThumbnailParams{Width: 480, Height: 480, DurationMS: 600_000}
	valid := `{"streams":[{"codec_type":"video","codec_name":"h264","width":480,"height":480}],"format":{"duration":"590.0"}}`
	if err := checkSeekVideoProbe([]byte(valid), params); err != nil {
		t.Fatalf("valid seek video rejected: %v", err)
	}
	for name, probe := range map[string]string{
		"audio":  `{"streams":[{"codec_type":"video","codec_name":"h264","width":480,"height":480},{"codec_type":"audio"}],"format":{"duration":"590"}}`,
		"large":  `{"streams":[{"codec_type":"video","codec_name":"h264","width":960,"height":480}],"format":{"duration":"590"}}`,
		"codec":  `{"streams":[{"codec_type":"video","codec_name":"hevc","width":480,"height":480}],"format":{"duration":"590"}}`,
		"short":  `{"streams":[{"codec_type":"video","codec_name":"h264","width":480,"height":480}],"format":{"duration":"60"}}`,
		"absent": `{"streams":[],"format":{"duration":"590"}}`,
		// Keyframe-only decoding used to stop at the last keyframe.
		"early end": `{"streams":[{"codec_type":"video","codec_name":"h264","width":480,"height":480}],"format":{"duration":"500"}}`,
		"overlong":  `{"streams":[{"codec_type":"video","codec_name":"h264","width":480,"height":480}],"format":{"duration":"640"}}`,
	} {
		if err := checkSeekVideoProbe([]byte(probe), params); err == nil {
			t.Fatalf("%s seek video accepted", name)
		}
	}
}

func TestSeekVideoTimeoutGrowsWithTheSourceAndIsBounded(t *testing.T) {
	if got := seekVideoTimeout(0, []byte(`{"durationMs":3600000}`)); got != defaultSeekTimeout+15*time.Minute {
		t.Fatalf("hour-long seek video timeout = %s", got)
	}
	if got := seekVideoTimeout(time.Minute, []byte(`{"durationMs":360000000}`)); got != seekVideoMaxTimeout {
		t.Fatalf("very long seek video timeout = %s", got)
	}
}

// The seek video covers the whole timeline even when the
// source's last keyframe is seconds before its end.
func TestSeekVideoCoversTheWholeTimelineWithRealFFmpeg(t *testing.T) {
	ffmpeg, ffmpegErr := exec.LookPath("ffmpeg")
	ffprobe, ffprobeErr := exec.LookPath("ffprobe")
	if ffmpegErr != nil || ffprobeErr != nil {
		t.Skip("ffmpeg and ffprobe are not installed")
	}
	directory := t.TempDir()
	source := filepath.Join(directory, "source.mp4")
	// Keyframes every 2 s in a 12.5 s side-by-side source: the last one is at 12 s.
	if output, err := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-f", "lavfi", "-i",
		"testsrc2=size=1920x960:rate=30:duration=12.5", "-c:v", "libx264", "-g", "60", "-pix_fmt", "yuv420p",
		"-y", source).CombinedOutput(); err != nil {
		t.Fatalf("make source: %v %s", err, output)
	}
	params := GenerateThumbnailParams{AssetType: string(storage.SeekAssetVideo), Width: 480, Height: 480,
		DurationMS: 12_500, Eye: storage.SeekVideoEyeLeftHalf}
	output := filepath.Join(directory, "seek.mp4")
	if err := (ffmpegGenerator{path: ffmpeg}).generateSeekVideo(context.Background(), source, output, params); err != nil {
		t.Fatal(err)
	}
	if err := validateSeekVideo(context.Background(), output, params, ffprobe); err != nil {
		t.Fatalf("seek video does not cover its source: %v", err)
	}
}
