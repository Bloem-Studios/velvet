package main

import (
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/config"
)

func TestBootstrapConfigRequiresExplicitDemoMode(t *testing.T) {
	if _, err := bootstrapConfig(config.Config{DeploymentMode: "production"}); err == nil {
		t.Fatal("production mode was allowed to bootstrap demo data")
	}
	input := config.Config{DeploymentMode: "demo", DatabaseDriver: "postgres", DatabaseDSN: "host=/data/instance/postgres dbname=velvet_demo user=velvet_demo",
		DemoDataRoot:       "/data",
		DemoCorpusManifest: "/demo/manifest.json", DemoCorpusRoot: "/media/demo", FFprobePath: "/opt/ffprobe",
		FFprobeConcurrency: 2, FFprobeTimeout: 20 * time.Second}
	result, err := bootstrapConfig(input)
	if err != nil {
		t.Fatalf("map demo bootstrap configuration: %v", err)
	}
	if result.DatabaseDSN != input.DatabaseDSN || result.DataRoot != input.DemoDataRoot ||
		result.ManifestPath != input.DemoCorpusManifest ||
		result.CorpusRoot != input.DemoCorpusRoot || result.Timeout != 15*time.Minute {
		t.Fatalf("unexpected bootstrap configuration: %#v", result)
	}
}
