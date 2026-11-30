package deployment

import (
	"os"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

// Velvet's own sessions send jit=off, but other clients of the bundled PostgreSQL (psql,
// pg_dump, an operator's tools) would still get JIT. Every shipped Compose file that runs
// PostgreSQL sets it on the server's command line instead, never through ALTER SYSTEM.
func TestShippedComposePostgresRunsWithJITOff(t *testing.T) {
	services := map[string]string{
		"../../../../deploy/compose/compose.yaml": "postgres",
		"../../compose.yaml":                      "postgres",
		"../../compose.offline.yaml":              "postgres",
		"../../compose.rootless.yaml":             "postgres",
		"../../demo/compose.yaml":                 "postgres-demo",
	}
	for path, service := range services {
		payload, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var compose struct {
			Services map[string]struct {
				Command []string `yaml:"command"`
			} `yaml:"services"`
		}
		if err := yaml.Unmarshal(payload, &compose); err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		command := compose.Services[service].Command
		if len(command) == 0 || command[0] != "postgres" {
			t.Errorf("%s: %s must run the postgres server explicitly, got %q", path, service, command)
			continue
		}
		index := slices.Index(command, "jit=off")
		if index < 1 || command[index-1] != "-c" {
			t.Errorf("%s: %s must pass -c jit=off on its command line, got %q", path, service, command)
		}
	}
}
