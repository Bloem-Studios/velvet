package deployment

import (
	"os"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/demo"
)

func TestDemoDeploymentIsSeparateAndProductionRemainsTheDefaultImage(t *testing.T) {
	payload, err := os.ReadFile("../../demo/compose.yaml")
	if err != nil {
		t.Fatalf("read demo Compose contract: %v", err)
	}
	compose := string(payload)
	for _, required := range []string{
		"name: velvet-demo",
		"target: demo",
		"VELVET_DEPLOYMENT_MODE: demo",
		"VELVET_DEMO_DATA_ROOT: /data",
		"VELVET_DEMO_DATA_PATH",
		"VELVET_DEMO_CORPUS_PATH",
		"VELVET_DEMO_OIDC_ISSUER",
		"VELVET_DEMO_OIDC_CLIENT_ID",
		".velvet-demo-root",
		"target: /media/demo\n        read_only: true",
		"VELVET_METADATA_IMAGE_IMPORTS: \"false\"",
	} {
		if !strings.Contains(compose, required) {
			t.Errorf("demo Compose contract is missing %q", required)
		}
	}
	for _, forbidden := range []string{"source: ./data", "VELVET_MEDIA_PATH", "VELVET_POSTGRES_PASSWORD", "VELVET_BOOTSTRAP_DEVICE_TOKEN"} {
		if strings.Contains(compose, forbidden) {
			t.Fatalf("demo deployment can reuse production configuration through %q", forbidden)
		}
	}
	if strings.Contains(compose, "chown -R") {
		t.Fatal("demo initialization may recursively mutate an accidentally reused data tree")
	}
	dockerfile, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	contents := strings.TrimSpace(string(dockerfile))
	if !strings.Contains(contents, "FROM runtime-base AS demo") ||
		!strings.Contains(contents, "org.velvet-project.deployment-mode=\"demo\"") ||
		!strings.Contains(contents, "org.velvet-project.telemetry-policy=\"disabled\"") ||
		!strings.Contains(contents, "org.velvet-project.distribution-policy=\"local-conformance-only\"") ||
		!strings.HasSuffix(contents, "ENTRYPOINT [\"/velvet-server\"]") {
		t.Fatal("demo image is not isolated behind an explicit target with production remaining the default")
	}
}

func TestApprovedDemoManifestAndGeneratorArePinned(t *testing.T) {
	manifest, err := demo.LoadManifest("../../demo/corpus/manifest.json")
	if err != nil {
		t.Fatalf("load approved demo manifest: %v", err)
	}
	if manifest.CorpusID != "velvet-synthetic-demo-v1" || len(manifest.Assets) != 3 {
		t.Fatalf("unexpected demo corpus inventory: %#v", manifest)
	}
	for _, asset := range manifest.Assets {
		if !asset.RedistributionApproved || len(asset.SHA256) != 64 || asset.Attribution == "" || asset.Source == "" {
			t.Fatalf("demo asset lacks release evidence: %#v", asset)
		}
		switch asset.ID {
		case "flat-captioned", "vr180-sbs":
			if asset.SPDXLicense != "CC0-1.0" || asset.Generator.Version != "8.1.2" {
				t.Fatalf("synthetic demo asset lacks pinned generation evidence: %#v", asset)
			}
		case "big-buck-bunny-720p-30s":
			if asset.SPDXLicense != "CC-BY-3.0" || asset.Generator.Version != "2008" {
				t.Fatalf("Big Buck Bunny asset lacks pinned provenance: %#v", asset)
			}
		default:
			t.Fatalf("unreviewed demo asset in approved inventory: %#v", asset)
		}
	}
	script, err := os.ReadFile("../../scripts/create-demo-corpus.sh")
	if err != nil {
		t.Fatalf("read demo corpus generator: %v", err)
	}
	generator := string(script)
	for _, required := range []string{"--network=none", "-cpuflags 0", "-filter_threads 1", "-threads:v 1", "-threads:a 1", "sha256sum", "Velvet_Demo_Flat_Captioned.mp4", "Velvet_Demo_VR180_SBS.mp4", "Big_Buck_Bunny_720p_30s.mp4"} {
		if !strings.Contains(generator, required) {
			t.Errorf("demo corpus generator is missing %q", required)
		}
	}
}
