package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	directory := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	good := write("good.yaml", "vulnerabilities:\n  - id: CVE-2026-6653\n    expired_at: 2026-12-18\n    statement: unreachable\n")
	loose := write("loose.yaml", "vulnerabilities:\n  - {id: CVE-2024-9998, statement: flow}\n")
	now := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)

	for name, test := range map[string]struct {
		paths  []string
		today  string
		status int
		stderr string
	}{
		"every file passes":          {paths: []string{good}, status: 0},
		"one file fails":             {paths: []string{good, loose}, status: 1, stderr: loose + ": CVE-2024-9998: no expired_at date"},
		"VELVET_TODAY sets the day":  {paths: []string{good}, today: "2026-12-18", status: 1, stderr: "expired on 2026-12-18"},
		"a bad VELVET_TODAY":         {paths: []string{good}, today: "tomorrow", status: 2, stderr: "VELVET_TODAY"},
		"no file named":              {status: 2, stderr: "usage"},
		"a file that does not exist": {paths: []string{filepath.Join(directory, "missing.yaml")}, status: 2, stderr: "missing.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := run(test.paths, test.today, now, &stdout, &stderr); got != test.status {
				t.Fatalf("exit %d, want %d; stderr %q", got, test.status, stderr.String())
			}
			if !strings.Contains(stderr.String(), test.stderr) {
				t.Errorf("stderr %q, want it to contain %q", stderr.String(), test.stderr)
			}
		})
	}
}
