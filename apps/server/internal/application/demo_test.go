package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/demo"
)

func TestDeploymentInfoVerifiesDemoCorpusBeforeStartup(t *testing.T) {
	root := t.TempDir()
	flat := []byte("flat")
	vr := []byte("vr")
	for name, payload := range map[string][]byte{"flat.mp4": flat, "vr.mp4": vr} {
		if err := os.WriteFile(filepath.Join(root, name), payload, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	manifest := demo.Manifest{SchemaVersion: demo.SchemaVersion, CorpusID: "demo-v1", LibraryName: "Demo", Assets: []demo.Asset{
		{ID: "flat", RelativePath: "flat.mp4", SHA256: testDigest(flat), Bytes: int64(len(flat)), MediaType: "video/mp4",
			Source: "urn:velvet:generated:flat", Attribution: "Synthetic", SPDXLicense: "CC0-1.0", RedistributionApproved: true,
			Generator:    demo.Generator{Tool: "FFmpeg", Version: "8.1.2", Recipe: "flat"},
			Presentation: demo.Presentation{Kind: "flat", Projection: "rectilinear", StereoLayout: "mono"},
			Captions:     []demo.Caption{{Language: "en", Format: "mov_text", Embedded: true}}},
		{ID: "vr", RelativePath: "vr.mp4", SHA256: testDigest(vr), Bytes: int64(len(vr)), MediaType: "video/mp4",
			Source: "urn:velvet:generated:vr", Attribution: "Synthetic", SPDXLicense: "CC0-1.0", RedistributionApproved: true,
			Generator:    demo.Generator{Tool: "FFmpeg", Version: "8.1.2", Recipe: "vr"},
			Presentation: demo.Presentation{Kind: "vr180", Projection: "equirectangular_180", StereoLayout: "side_by_side"}},
	}}
	manifestPath := filepath.Join(root, "manifest.json")
	payload, err := json.Marshal(manifest)
	if err != nil || os.WriteFile(manifestPath, payload, 0o600) != nil {
		t.Fatalf("write manifest: %v", err)
	}

	info, err := resolveDeploymentInfo(context.Background(), config.Config{DeploymentMode: "demo", DeploymentID: "public-demo",
		DemoCorpusManifest: manifestPath, DemoCorpusRoot: root})
	if err != nil {
		t.Fatalf("resolve demo deployment: %v", err)
	}
	if info.Mode != "demo" || info.InstanceID != "public-demo" || info.CorpusID != "demo-v1" {
		t.Fatalf("unexpected deployment info: %#v", info)
	}

	if err := os.WriteFile(filepath.Join(root, "vr.mp4"), []byte("changed"), 0o600); err != nil {
		t.Fatalf("mutate corpus: %v", err)
	}
	if _, err := resolveDeploymentInfo(context.Background(), config.Config{DeploymentMode: "demo", DeploymentID: "public-demo",
		DemoCorpusManifest: manifestPath, DemoCorpusRoot: root}); err == nil {
		t.Fatal("application accepted a changed demo corpus")
	}
}

func TestProductionDeploymentNeverLoadsDemoFallback(t *testing.T) {
	info, err := resolveDeploymentInfo(context.Background(), config.Config{DeploymentMode: "production",
		DemoCorpusManifest: filepath.Join(t.TempDir(), "missing.json")})
	if err != nil || info.Mode != "production" || info.InstanceID != "" || info.CorpusID != "" {
		t.Fatalf("production deployment touched demo fallback state: %#v %v", info, err)
	}
}

func testDigest(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}
