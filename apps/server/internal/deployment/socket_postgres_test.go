package deployment

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// The release gate's rollback check proves that an older
// server refusing a newer schema leaves the database unchanged, by comparing
// a digest of it before and after. A plain pg_dump writes a random
// \restrict key each time, so two dumps of unchanged data differ; the digest
// must not. This runs the gate's own helper against a real PostgreSQL
// (VELVET_CONFORMANCE_POSTGRES_IMAGE selects the server, PostgreSQL 18 pinned by digest
// by default), so it needs Docker.
func TestRollbackCheckDigestIsStableForUnchangedData(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker is required to run the release gate's PostgreSQL helper")
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("the Docker daemon is required to run the release gate's PostgreSQL helper")
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	container := "velvet-digest-check-" + hex.EncodeToString(suffix)
	volume := container + "-socket"
	helper := func(arguments ...string) string {
		t.Helper()
		command := exec.Command("../../scripts/socket-postgres.sh", arguments...)
		command.Env = os.Environ()
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("socket-postgres.sh %s: %v\n%s", strings.Join(arguments, " "), err, output)
		}
		return strings.TrimSpace(string(output))
	}
	t.Cleanup(func() { _ = exec.Command("../../scripts/socket-postgres.sh", "stop", container, volume).Run() })
	helper("start", container, volume, "velvet")
	helper("psql", container, "velvet", "-c", "CREATE TABLE gate (id BIGINT PRIMARY KEY); INSERT INTO gate VALUES (1)")

	before := helper("dump-digest", container, "velvet")
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(before) {
		t.Fatalf("dump-digest printed %q, want a SHA-256", before)
	}
	if after := helper("dump-digest", container, "velvet"); after != before {
		t.Fatalf("digest of unchanged data changed: %s then %s", before, after)
	}
	helper("psql", container, "velvet", "-c", "INSERT INTO gate VALUES (2)")
	if changed := helper("dump-digest", container, "velvet"); changed == before {
		t.Fatal("digest did not change when the data did")
	}
}

// The rollback step takes both of its digests with that helper.
func TestRollbackCheckComparesTheHelpersDigests(t *testing.T) {
	payload, err := os.ReadFile("../../../../.github/workflows/release-container.yml")
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(payload)
	start := strings.Index(workflow, "- name: Prove rollback refusal is diagnostic and non-destructive")
	if start < 0 {
		t.Fatal("release workflow has no rollback refusal step")
	}
	step := workflow[start:]
	if end := strings.Index(step[1:], "\n      - "); end >= 0 {
		step = step[:end+1]
	}
	if strings.Count(step, "socket-postgres.sh dump-digest velvet-offline-postgres velvet") != 2 ||
		strings.Contains(step, "pg_dump") {
		t.Fatalf("rollback step must take both digests with socket-postgres.sh dump-digest:\n%s", step)
	}
}
