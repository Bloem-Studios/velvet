// Command velvet-trivy-exceptions fails when a Trivy exception file has an entry the release
// vulnerability gate does not accept (internal/trivyexceptions): one that has expired, expires
// more than 60 days ahead or never, lacks a statement, names anything but one CVE or GHSA, or
// uses a wildcard path; or a file with any key, section or shape it does not understand.
//
//	velvet-trivy-exceptions <.trivyignore.yaml>...
//
// scripts/deps/scan-images.sh runs it before Trivy. The day is today in UTC; VELVET_TODAY
// (YYYY-MM-DD) sets another, for tests. Exits 0 when every file passes, 1 when one does not,
// and 2 when it could not check (no file named, an unreadable file, a bad VELVET_TODAY).
package main

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/trivyexceptions"
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv("VELVET_TODAY"), time.Now(), os.Stdout, os.Stderr))
}

func run(paths []string, todayOverride string, now time.Time, stdout, stderr io.Writer) int {
	if len(paths) == 0 {
		fmt.Fprintln(stderr, "usage: velvet-trivy-exceptions <.trivyignore.yaml>...")
		return 2
	}
	if todayOverride != "" {
		day, err := time.Parse(time.DateOnly, todayOverride)
		if err != nil {
			fmt.Fprintf(stderr, "velvet-trivy-exceptions: VELVET_TODAY %q is not YYYY-MM-DD\n", todayOverride)
			return 2
		}
		now = day
	}
	status := 0
	for _, path := range paths {
		contents, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(stderr, "velvet-trivy-exceptions: %v\n", err)
			return 2
		}
		problems := trivyexceptions.Check(contents, now)
		for _, problem := range problems {
			fmt.Fprintf(stderr, "%s: %s\n", path, problem)
		}
		if len(problems) > 0 {
			status = 1
		} else {
			fmt.Fprintf(stdout, "ok: %s: every exception is narrow, explained and unexpired\n", path)
		}
	}
	return status
}
