package playback

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// ffmpegStage packages a short test pattern the way delivery does.
func ffmpegStage(t *testing.T, video ...string) string {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	root := t.TempDir()
	arguments := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24", "-f", "lavfi", "-i", "sine=frequency=440",
		"-t", "7", "-map", "0:v:0", "-map", "1:a:0"}
	arguments = append(arguments, video...)
	arguments = append(arguments, "-force_key_frames", "expr:gte(t,n_forced*2)", "-c:a", "aac",
		"-f", "hls", "-hls_time", "2", "-hls_playlist_type", "event", "-hls_segment_type", "fmp4",
		"-hls_flags", "independent_segments+temp_file", "-hls_fmp4_init_filename", "init.mp4",
		"-hls_segment_filename", filepath.Join(root, "segment-%06d.m4s"), filepath.Join(root, "media.m3u8"))
	if output, err := exec.Command(ffmpeg, arguments...).CombinedOutput(); err != nil {
		t.Skipf("encoder unavailable: %v %s", err, output)
	}
	return root
}

func resourceOfKind(t *testing.T, resources []storage.CreatePlaybackResourceParams, kind string) (storage.CreatePlaybackResourceParams, bool) {
	t.Helper()
	for _, resource := range resources {
		if resource.Kind == kind {
			return resource, true
		}
	}
	return storage.CreatePlaybackResourceParams{}, false
}

func readResource(t *testing.T, root string, resource storage.CreatePlaybackResourceParams) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, resource.StorageKey))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

var byteRangeLine = regexp.MustCompile(`^#EXT-X-BYTERANGE:(\d+)@(\d+)$`)

func TestIFramePlaylistCoversEverySegmentKeyframe(t *testing.T) {
	for _, test := range []struct {
		name, codecs string
		video        []string
	}{
		{"h264", `CODECS="avc1.64`, []string{"-c:v", "libx264", "-pix_fmt", "yuv420p"}},
		{"hevc", `CODECS="hvc1.1.6.L`, []string{"-c:v", "libx265", "-tag:v", "hvc1", "-pix_fmt", "yuv420p",
			"-x265-params", "log-level=error"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := ffmpegStage(t, test.video...)
			resources, err := rewritePlaybackPackage(context.Background(), "session", root, 1_000_000)
			if err != nil {
				t.Fatal(err)
			}
			master, _ := resourceOfKind(t, resources, "master")
			iframe, ok := resourceOfKind(t, resources, "iframe_manifest")
			if !ok || iframe.ContentType != "application/vnd.apple.mpegurl" || iframe.SequenceNumber != 0 {
				t.Fatalf("no I-frame manifest resource: %+v", resources)
			}
			init, _ := resourceOfKind(t, resources, "init")
			masterBody := readResource(t, root, master)
			uri := `URI="/api/v1/playback-sessions/session/resources/` + iframe.ID + `"`
			var streamInf string
			for _, line := range strings.Split(masterBody, "\n") {
				if strings.HasPrefix(line, "#EXT-X-I-FRAME-STREAM-INF:") {
					streamInf = line
				}
			}
			if !strings.Contains(streamInf, "BANDWIDTH=") || !strings.Contains(streamInf, "AVERAGE-BANDWIDTH=") ||
				!strings.Contains(streamInf, test.codecs) || !strings.Contains(streamInf, "RESOLUTION=320x180") ||
				!strings.HasSuffix(streamInf, uri) {
				t.Fatalf("master I-frame stream is incomplete:\n%s", masterBody)
			}
			body := readResource(t, root, iframe)
			for _, tag := range []string{"#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-I-FRAMES-ONLY\n", "#EXT-X-TARGETDURATION:",
				"#EXT-X-MAP:URI=\"/api/v1/playback-sessions/session/resources/" + init.ID + "\"", "#EXT-X-ENDLIST"} {
				if !strings.Contains(body, tag) {
					t.Fatalf("I-frame playlist lacks %q:\n%s", tag, body)
				}
			}
			segments := map[string]storage.CreatePlaybackResourceParams{}
			for _, resource := range resources {
				if resource.Kind == "segment" {
					segments["/api/v1/playback-sessions/session/resources/"+resource.ID] = resource
				}
			}
			initBytes, err := os.ReadFile(filepath.Join(root, init.StorageKey))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(body, "\n")
			ranges := 0
			for index, line := range lines {
				match := byteRangeLine.FindStringSubmatch(line)
				if match == nil {
					continue
				}
				ranges++
				segment, ok := segments[lines[index+1]]
				if !ok {
					t.Fatalf("byte range is not followed by a segment URI: %q", lines[index+1])
				}
				length, _ := strconv.ParseInt(match[1], 10, 64)
				offset, _ := strconv.ParseInt(match[2], 10, 64)
				data, err := os.ReadFile(filepath.Join(root, segment.StorageKey))
				if err != nil || offset+length > int64(len(data)) || length >= int64(len(data)) {
					t.Fatalf("range %d@%d does not fit a %d-byte segment", length, offset, len(data))
				}
				if string(data[offset+4:offset+8]) != "moof" {
					t.Fatalf("range does not start at a moof")
				}
				// The init plus the range alone must decode as a keyframe.
				probe := filepath.Join(t.TempDir(), "iframe.mp4")
				if err := os.WriteFile(probe, append(append([]byte{}, initBytes...), data[offset:offset+length]...), 0o600); err != nil {
					t.Fatal(err)
				}
				output, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries",
					"frame=key_frame,pict_type", "-of", "csv=p=0", probe).Output()
				if err != nil || !strings.HasPrefix(strings.TrimSpace(string(output)), "1,I") {
					t.Fatalf("range does not decode to a keyframe: %v %q", err, output)
				}
			}
			if ranges != len(segments) || ranges < 3 {
				t.Fatalf("I-frame playlist lists %d of %d segments", ranges, len(segments))
			}
		})
	}
}

func TestIFramePlaylistOmittedWhenSegmentsCannotBeParsed(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"media.m3u8": "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:2.000,\nsegment-000000.m4s\n#EXT-X-ENDLIST\n",
		"init.mp4":   "init", "segment-000000.m4s": "segment",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	resources, err := rewritePlaybackPackage(context.Background(), "session", root, 0)
	if err != nil {
		t.Fatalf("an unparsable segment failed packaging: %v", err)
	}
	if _, ok := resourceOfKind(t, resources, "iframe_manifest"); ok {
		t.Fatal("an unparsable package published an I-frame manifest")
	}
	master, _ := resourceOfKind(t, resources, "master")
	if body := readResource(t, root, master); strings.Contains(body, "I-FRAME") {
		t.Fatalf("master lists an I-frame playlist that was not published:\n%s", body)
	}
}

func TestIFramePlaylistKeepsOffsetGaps(t *testing.T) {
	root := ffmpegStage(t, "-c:v", "libx264", "-pix_fmt", "yuv420p")
	resources, err := rewritePlaybackSnapshot(context.Background(), "session", root, 1_000_000,
		map[string]namedPlaybackResource{}, map[string]string{}, newIFrameIndex(), 0, 4000)
	if err != nil {
		t.Fatal(err)
	}
	iframe, ok := resourceOfKind(t, resources, "iframe_manifest")
	if !ok {
		t.Fatal("offset session has no I-frame manifest")
	}
	body := readResource(t, root, iframe)
	gap := "#EXTINF:2.000,\n#EXT-X-GAP\n" + gapSegmentURI("session") + "\n"
	if strings.Count(body, gap) != 2 || strings.Contains(body, "#EXT-X-START") ||
		strings.Index(body, "#EXT-X-BYTERANGE") < strings.LastIndex(body, "#EXT-X-GAP") {
		t.Fatalf("offset I-frame playlist does not cover the scene timeline:\n%s", body)
	}
}

func TestIFrameIndexParsesEachSegmentOnce(t *testing.T) {
	root := ffmpegStage(t, "-c:v", "libx264", "-pix_fmt", "yuv420p")
	index := newIFrameIndex()
	lines := []string{"#EXTM3U", "#EXT-X-MAP:URI=\"init\"", "#EXTINF:2.000,", "segment"}
	build := func() error {
		_, err := buildIFramePlaylist(root, lines, map[int]string{1: "init.mp4"}, map[int]string{3: "segment-000000.m4s"}, index)
		return err
	}
	if err := build(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "segment-000000.m4s")); err != nil {
		t.Fatal(err)
	}
	if err := build(); err != nil {
		t.Fatalf("a cached segment was read again: %v", err)
	}
}

func TestHEVCCodecString(t *testing.T) {
	hvcC := make([]byte, 23)
	hvcC[1] = 0x01                                   // Main, main tier
	binary.BigEndian.PutUint32(hvcC[2:], 0x60000000) // compatible with Main and Main 10
	hvcC[6], hvcC[12] = 0xb0, 93                     // progressive, non-packed, frame-only; level 3.1
	box := append(binary.BigEndian.AppendUint32(nil, 8+uint32(len(hvcC))), "hvcC"...)
	codecs, err := sampleEntryCodecs("hvc1", append(box, hvcC...))
	if err != nil || codecs != "hvc1.1.6.L93.B0" {
		t.Fatalf("HEVC codec string = %q, %v", codecs, err)
	}
	hvcC[1] = 0x22 // Main 10, high tier
	binary.BigEndian.PutUint32(hvcC[2:], 0x20000000)
	hvcC[6], hvcC[12] = 0x90, 150
	codecs, _ = sampleEntryCodecs("hev1", append(box, hvcC...))
	if codecs != "hev1.2.4.H150.90" {
		t.Fatalf("HEVC Main 10 codec string = %q", codecs)
	}
	if _, err := sampleEntryCodecs("dvh1", nil); err == nil {
		t.Fatal("Dolby Vision entry got an I-frame playlist")
	}
}

func mp4TestBox(kind string, payload ...[]byte) []byte {
	size := 8
	for _, part := range payload {
		size += len(part)
	}
	box := append(binary.BigEndian.AppendUint32(nil, uint32(size)), kind...)
	for _, part := range payload {
		box = append(box, part...)
	}
	return box
}

func TestLeadingKeyframeRejectsNonSyncSample(t *testing.T) {
	be := func(values ...uint32) []byte {
		out := []byte{}
		for _, value := range values {
			out = binary.BigEndian.AppendUint32(out, value)
		}
		return out
	}
	track := iframeTrack{trackID: 1}
	moof := func(firstFlags uint32) []byte {
		tfhd := mp4TestBox("tfhd", be(0x020000, 1))
		// data offset, first sample flags, one sample size
		trun := mp4TestBox("trun", be(0x000205, 1, 200, firstFlags, 1000))
		return mp4TestBox("traf", tfhd, trun)
	}
	start, length, err := leadingKeyframe(moof(0x02000000), 64, track)
	if err != nil || start != 264 || length != 1000 {
		t.Fatalf("keyframe = %d+%d, %v", start, length, err)
	}
	if _, _, err := leadingKeyframe(moof(0x01010000), 64, track); !errors.Is(err, errIFrameUnsupported) {
		t.Fatalf("a non-sync first sample was listed: %v", err)
	}
	if _, _, err := leadingKeyframe(moof(0), 64, iframeTrack{trackID: 2}); !errors.Is(err, errIFrameUnsupported) {
		t.Fatalf("a moof without the video track was listed: %v", err)
	}
}
