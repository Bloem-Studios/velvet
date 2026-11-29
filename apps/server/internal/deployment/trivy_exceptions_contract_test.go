package deployment

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/trivyexceptions"
)

// The image vulnerability gates may skip a finding only when it is named exactly, explained, and
// set to expire within 60 days: an expired entry stops applying, so the gate fails again and
// someone decides afresh. No wildcard or whole-package exceptions, and the CI step must use this
// file. The rules are internal/trivyexceptions', which the release gate runs too
// (cmd/velvet-trivy-exceptions, before Trivy); that package's tests cover each rule.
func TestTrivyExceptionsAreNarrowAndExpire(t *testing.T) {
	// The server's file serves CI's critical gate and the release gate; the Web's and each
	// third-party image's own (scripts/deps/trivyignore/<repository>.yaml), the release gate
	// (scripts/deps/scan-images.sh).
	paths := []string{"../../.trivyignore.yaml", "../../../web/.trivyignore.yaml"}
	thirdParty := 0
	err := filepath.WalkDir("../../../../scripts/deps/trivyignore", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if filepath.Ext(path) != ".yaml" {
			t.Errorf("%s: a third-party image's exceptions file is <repository>.yaml", path)
			return nil
		}
		paths = append(paths, path)
		thirdParty++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if thirdParty < 3 {
		t.Errorf("%d third-party exception files; Postgres, Valkey and the data-init helper have one each", thirdParty)
	}
	for _, path := range paths {
		for _, problem := range trivyexceptions.Check(mustRead(t, path), time.Now()) {
			t.Error(path + ": " + problem)
		}
	}
	workflow := string(mustRead(t, "../../../../.github/workflows/ci.yml"))
	if !strings.Contains(workflow, "--severity CRITICAL --ignorefile .trivyignore.yaml velvet-server:test") {
		t.Error("ci.yml's server image scan does not use apps/server/.trivyignore.yaml")
	}
}

// The release gate checks the exception files with the same rules before Trivy reads them, and
// fails rather than scanning when it cannot.
func TestReleaseGateChecksExceptionsBeforeTrivy(t *testing.T) {
	gate := string(mustRead(t, "../../../../scripts/deps/scan-images.sh"))
	check := strings.Index(gate, "scripts/deps/check-trivy-ignores.sh")
	scan := strings.Index(gate, "scripts/deps/trivy-scan.sh")
	if check < 0 || scan < 0 || check > scan {
		t.Error("scan-images.sh does not check the exception files before it runs Trivy")
	}
	wrapper := string(mustRead(t, "../../../../scripts/deps/check-trivy-ignores.sh"))
	if !strings.Contains(wrapper, "./cmd/velvet-trivy-exceptions") {
		t.Error("check-trivy-ignores.sh does not run cmd/velvet-trivy-exceptions")
	}
}
