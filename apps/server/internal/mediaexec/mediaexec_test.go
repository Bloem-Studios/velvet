package mediaexec_test

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/mediaexec"
)

func TestTheWhitelistPrecedesEveryInput(t *testing.T) {
	whitelist := []string{"-protocol_whitelist", mediaexec.ProtocolWhitelist}
	for _, item := range []struct {
		name      string
		arguments []string
		ffmpeg    []string
		ffprobe   []string
	}{
		{"one input", []string{"-v", "error", "-i", "in.mp4", "-y", "out.jpg"},
			append(append([]string{"-v", "error"}, whitelist...), "-i", "in.mp4", "-y", "out.jpg"),
			append(append([]string{}, whitelist...), "-v", "error", "-i", "in.mp4", "-y", "out.jpg")},
		{"two inputs", []string{"-i", "a.mp4", "-i", "b.mp4", "out.mp4"},
			append(append(append(append([]string{}, whitelist...), "-i", "a.mp4"), whitelist...), "-i", "b.mp4", "out.mp4"), nil},
		{"positional ffprobe input", []string{"-v", "error", "-show_format", "in.mp4"}, nil,
			append(append([]string{}, whitelist...), "-v", "error", "-show_format", "in.mp4")},
		{"version", []string{"-hide_banner", "-version"}, []string{"-hide_banner", "-version"}, []string{"-hide_banner", "-version"}},
		{"encoders", []string{"-hide_banner", "-encoders"}, []string{"-hide_banner", "-encoders"}, []string{"-hide_banner", "-encoders"}},
	} {
		if item.ffmpeg != nil {
			if got := mediaexec.FFmpegArgs(item.arguments); !slices.Equal(got, item.ffmpeg) {
				t.Errorf("%s: ffmpeg %q, want %q", item.name, got, item.ffmpeg)
			}
		}
		if item.ffprobe != nil {
			if got := mediaexec.FFprobeArgs(item.arguments); !slices.Equal(got, item.ffprobe) {
				t.Errorf("%s: ffprobe %q, want %q", item.name, got, item.ffprobe)
			}
		}
	}
	if mediaexec.ProtocolWhitelist != "file,crypto,data" {
		t.Fatalf("whitelist %q: Velvet reads only local files", mediaexec.ProtocolWhitelist)
	}
}

// listener counts connections to a local port standing in for any network source.
func listener(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	socket, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = socket.Close() })
	var connections atomic.Int64
	go func() {
		for {
			connection, err := socket.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			_ = connection.Close()
		}
	}()
	return "http://" + socket.Addr().String(), &connections
}

func tool(t *testing.T, env, name string) string {
	t.Helper()
	if pinned := strings.TrimSpace(os.Getenv(env)); pinned != "" {
		path, err := exec.LookPath(pinned)
		if err != nil {
			t.Fatalf("pinned %s is missing: %v", name, err)
		}
		return path
	}
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not on PATH and %s is unset", name, env)
	}
	return path
}

// An input that names the network fails closed and opens no connection (the
// packaged build has network protocols compiled in). Without the whitelist the same input does
// connect, which shows the fixture reaches the listener.
func TestNetworkInputFailsClosedWithoutConnecting(t *testing.T) {
	ffmpeg := tool(t, "VELVET_FFMPEG_PATH", "ffmpeg")
	ffprobe := tool(t, "VELVET_FFPROBE_PATH", "ffprobe")
	base, connections := listener(t)
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func(command *exec.Cmd) error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		command = exec.CommandContext(ctx, command.Path, command.Args[1:]...)
		return command.Run()
	}
	ctx := context.Background()

	// Control: a network URL given directly, without the whitelist, connects.
	_ = run(exec.CommandContext(ctx, ffprobe, "-v", "error", "-rw_timeout", "2000000", base+"/control.mp4"))
	if connections.Load() == 0 {
		t.Fatal("control: ffprobe without the whitelist did not connect; the fixture does not reach the listener")
	}
	connections.Store(0)

	inputs := map[string]string{
		"direct URL":   base + "/direct.mp4",
		"local HLS":    write("list.m3u8", "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\n"+base+"/seg.ts\n#EXT-X-ENDLIST\n"),
		"local DASH":   write("manifest.mpd", `<?xml version="1.0"?><MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT2S" minBufferTime="PT1S" profiles="urn:mpeg:dash:profile:isoff-on-demand:2011"><BaseURL>`+base+`/</BaseURL><Period><AdaptationSet mimeType="video/mp4"><Representation id="1" bandwidth="1000"><BaseURL>video.mp4</BaseURL></Representation></AdaptationSet></Period></MPD>`),
		"local concat": write("list.ffconcat", "ffconcat version 1.0\nfile '"+base+"/part.mp4'\n"),
	}
	for name, input := range inputs {
		probe := mediaexec.FFprobe(ctx, ffprobe, "-v", "error", "-show_format", input)
		if err := run(probe); err == nil {
			t.Errorf("%s: ffprobe read it", name)
		}
		read := mediaexec.FFmpeg(ctx, ffmpeg, "-nostdin", "-v", "error", "-i", input, "-frames:v", "1", "-f", "null", "-")
		if err := run(read); err == nil {
			t.Errorf("%s: ffmpeg read it", name)
		}
		if got := connections.Load(); got != 0 {
			t.Fatalf("%s: %d connections reached the listener", name, got)
		}
	}
}
