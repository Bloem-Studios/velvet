package deployment

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// posixShell is dash where it is installed (Debian's /bin/sh, which runs the image build), so the
// tests see the shell without pipefail the scripts are written for.
func posixShell(t *testing.T) string {
	t.Helper()
	if dash, err := exec.LookPath("dash"); err == nil {
		return dash
	}
	return "sh"
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// hw-smoke.sh passes a decode only if FFmpeg ran it with -xerror, finished it and decoded frames:
// an exit status of 0 alone is not enough, since FFmpeg conceals decode errors by default.
func TestHardwareSmokeNeedsDecodedFrames(t *testing.T) {
	script, err := filepath.Abs("../../../../scripts/media/hw-smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, result string
		succeed      bool
		reason       string
	}{
		{"decoded", "frame=42\nprogress=end\n", true, ""},
		{"no frames", "frame=0\nprogress=end\n", false, "no frame decoded"},
		{"unfinished", "frame=5\nprogress=continue\n", false, "did not report the end"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "hevc8.mkv"), "8", 0o644)
			writeFile(t, filepath.Join(dir, "hevc10.mkv"), "10", 0o644)
			writeFile(t, filepath.Join(dir, "result"), test.result, 0o644)
			// A fake docker: no image to create, -hwaccels lists vaapi only, every other run
			// records its arguments and prints the result.
			writeFile(t, filepath.Join(dir, "docker"), `#!/bin/sh
case "$1" in create) exit 1 ;; rm) exit 0 ;; esac
for argument do [ "$argument" != -hwaccels ] || { printf 'Hardware acceleration methods:\nvaapi\n'; exit 0; }; done
echo "$*" >>"$FAKE_DIR/runs"
cat "$FAKE_DIR/result"
`, 0o755)
			command := exec.Command(posixShell(t), script, "--device", "/dev/null", "--render-gid", "0", "velvet-server:test",
				filepath.Join(dir, "hevc8.mkv"), filepath.Join(dir, "hevc10.mkv"))
			command.Env = append(os.Environ(), "DOCKER="+filepath.Join(dir, "docker"), "FAKE_DIR="+dir, "TMPDIR="+dir)
			output, err := command.CombinedOutput()
			if test.succeed != (err == nil) {
				t.Fatalf("error %v, want success %v:\n%s", err, test.succeed, output)
			}
			if !test.succeed && !strings.Contains(string(output), test.reason) {
				t.Errorf("output does not say %q:\n%s", test.reason, output)
			}
			runs := strings.Split(strings.TrimSpace(string(mustRead(t, filepath.Join(dir, "runs")))), "\n")
			decodes := 0
			for _, run := range runs {
				if !strings.Contains(run, "-xerror") || !strings.Contains(run, "-progress pipe:1") {
					t.Errorf("a run without -xerror and -progress: %s", run)
				}
				if strings.Contains(run, "-i /media/") {
					decodes++
					if !strings.Contains(run, "-t 20 -i /media/") {
						t.Errorf("a decode without its -t bound: %s", run)
					}
				}
			}
			if decodes != 4 {
				t.Errorf("%d decodes ran, want 4 (VAAPI 8/10-bit and key frames 8/10-bit; no qsv listed)", decodes)
			}
		})
	}
}

// scripts/media/hw-smoke.sh runs only the image's own FFmpeg as its entrypoint, in throwaway
// containers with one render node, the render group and a read-only media mount: the image has no
// shell, so the script never needs one in it.
func TestHardwareSmokeNeedsNoShellInTheImage(t *testing.T) {
	script := string(mustRead(t, "../../../../scripts/media/hw-smoke.sh"))
	for _, required := range []string{
		"--entrypoint /opt/velvet-media/bin/ffmpeg",
		"--device \"$device\"",
		"--group-add \"$render_gid\"",
		",readonly",
		"-init_hw_device vaapi",
		"-hwaccel qsv",
		"-skip_frame nokey",
		"--rm",
		"-xerror",
		"-progress pipe:1",
		"grep -qx 'progress=end'",
		`-skip_frame nokey $decode -t "$seconds"`,
	} {
		if !strings.Contains(script, required) {
			t.Errorf("hw-smoke.sh is missing %q", required)
		}
	}
	for _, forbidden := range []string{"docker exec", "--entrypoint sh", "--entrypoint /bin/sh", "--entrypoint bash", "--privileged"} {
		if strings.Contains(script, forbidden) {
			t.Errorf("hw-smoke.sh uses %q", forbidden)
		}
	}
}
