package deployment_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFixtureSmokePinsDisposablePathsOverInheritedProductionSettings(t *testing.T) {
	root := t.TempDir()
	profile := filepath.Join(root, "deploy", "compose")
	media := filepath.Join(root, "synthetic")
	bin := filepath.Join(root, "bin")
	for _, path := range []string{profile, media, bin, filepath.Join(root, "apps", "server")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile("../../../../deploy/compose/run-smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(profile, "run-smoke.sh"), string(script))
	write(filepath.Join(profile, "preflight.sh"), "#!/bin/sh\nexit 0\n")
	write(filepath.Join(media, ".velvet-smoke-fixture"), "synthetic\n")
	for _, name := range []string{"node", "go"} {
		write(filepath.Join(bin, name), "#!/bin/sh\nexit 0\n")
	}
	capture := filepath.Join(root, "captured")
	write(filepath.Join(bin, "docker"), "#!/bin/sh\nprintf '%s\\n' \"$VELVET_DATA_PATH\" \"$VELVET_MEDIA_PATH\" \"$VELVET_WEB_PORT\" > \"$SMOKE_CAPTURE\"\nexit 1\n")
	command := exec.Command("sh", filepath.Join(profile, "run-smoke.sh"))
	command.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "TMPDIR="+root,
		"SMOKE_CAPTURE="+capture, "SMOKE_FIXTURE_MEDIA_PATH="+media,
		"VELVET_DATA_PATH=/production/data", "VELVET_MEDIA_PATH=/production/media", "VELVET_WEB_PORT=13000")
	// Stop at the first Docker call: no real containers or external paths are touched.
	_ = command.Run()
	observed, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	values := strings.Split(strings.TrimSpace(string(observed)), "\n")
	if len(values) != 3 || !strings.HasPrefix(values[0], root+"/velvet-smoke.") || !strings.HasSuffix(values[0], "/data") || values[1] != media || values[2] != "0" {
		t.Fatalf("inherited settings escaped fixture isolation: %q", values)
	}
}
