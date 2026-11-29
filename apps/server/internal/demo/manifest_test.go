package demo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAndVerifyCorpusRequiresRightsAndExactBytes(t *testing.T) {
	root := t.TempDir()
	flat := []byte("flat demo media")
	vr := []byte("vr demo media")
	writeFixture(t, root, "flat/Velvet Demo Flat.mp4", flat)
	writeFixture(t, root, "vr/Velvet Demo VR180 SBS.mp4", vr)
	manifestPath := filepath.Join(root, "manifest.json")
	manifest := `{
  "schemaVersion":"velvet-demo-corpus-v1",
  "corpusId":"velvet-synthetic-demo-v1",
  "libraryName":"Velvet Public Demo",
  "assets":[
    {
      "id":"flat-captioned",
      "relativePath":"flat/Velvet Demo Flat.mp4",
      "sha256":"` + digest(flat) + `",
      "bytes":` + decimal(len(flat)) + `,
      "mediaType":"video/mp4",
      "source":"urn:velvet:generated:flat-captioned",
      "attribution":"Velvet Project synthetic test pattern",
      "spdxLicense":"CC0-1.0",
      "redistributionApproved":true,
      "generator":{"tool":"FFmpeg","version":"8.1.2","recipe":"lavfi:testsrc2+mov_text"},
      "presentation":{"kind":"flat","projection":"rectilinear","stereoLayout":"mono"},
      "captions":[{"language":"en","format":"mov_text","embedded":true}]
    },
    {
      "id":"vr180-sbs",
      "relativePath":"vr/Velvet Demo VR180 SBS.mp4",
      "sha256":"` + digest(vr) + `",
      "bytes":` + decimal(len(vr)) + `,
      "mediaType":"video/mp4",
      "source":"urn:velvet:generated:vr180-sbs",
      "attribution":"Velvet Project synthetic stereo test pattern",
      "spdxLicense":"CC0-1.0",
      "redistributionApproved":true,
      "generator":{"tool":"FFmpeg","version":"8.1.2","recipe":"lavfi:two-eye-sbs"},
      "presentation":{"kind":"vr180","projection":"equirectangular_180","stereoLayout":"side_by_side"},
      "captions":[]
    }
  ]
}`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	loaded, err := LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	verified, err := VerifyCorpus(context.Background(), loaded, root)
	if err != nil {
		t.Fatalf("verify corpus: %v", err)
	}
	if verified.CorpusID != "velvet-synthetic-demo-v1" || verified.AssetCount != 2 ||
		verified.TotalBytes != int64(len(flat)+len(vr)) {
		t.Fatalf("unexpected verified corpus: %#v", verified)
	}

	if err := os.WriteFile(filepath.Join(root, "flat/Velvet Demo Flat.mp4"), []byte("flat demo mediX"), 0o600); err != nil {
		t.Fatalf("mutate fixture: %v", err)
	}
	if _, err := VerifyCorpus(context.Background(), loaded, root); err == nil ||
		!strings.Contains(err.Error(), "checksum") {
		t.Fatalf("changed fixture was not rejected safely: %v", err)
	}
}

func TestManifestRejectsUnknownFieldsUnapprovedRightsAndUnsafePaths(t *testing.T) {
	base := `{
  "schemaVersion":"velvet-demo-corpus-v1","corpusId":"demo-v1","libraryName":"Demo",
  "assets":[
    {"id":"flat","relativePath":"flat.mp4","sha256":"` + strings.Repeat("a", 64) + `","bytes":1,
     "mediaType":"video/mp4","source":"urn:velvet:generated:flat","attribution":"Synthetic",
     "spdxLicense":"CC0-1.0","redistributionApproved":true,
     "generator":{"tool":"FFmpeg","version":"8.1.2","recipe":"flat"},
     "presentation":{"kind":"flat","projection":"rectilinear","stereoLayout":"mono"},
     "captions":[{"language":"en","format":"mov_text","embedded":true}]},
    {"id":"vr","relativePath":"vr.mp4","sha256":"` + strings.Repeat("b", 64) + `","bytes":1,
     "mediaType":"video/mp4","source":"urn:velvet:generated:vr","attribution":"Synthetic",
     "spdxLicense":"CC0-1.0","redistributionApproved":true,
     "generator":{"tool":"FFmpeg","version":"8.1.2","recipe":"vr"},
     "presentation":{"kind":"vr180","projection":"equirectangular_180","stereoLayout":"side_by_side"},
     "captions":[]}
  ]}`
	for name, payload := range map[string]string{
		"unknown field":         strings.Replace(base, `"libraryName":"Demo"`, `"libraryName":"Demo","endpoint":"https://production.invalid"`, 1),
		"unapproved rights":     strings.Replace(base, `"redistributionApproved":true`, `"redistributionApproved":false`, 1),
		"unsafe relative path":  strings.Replace(base, `"relativePath":"flat.mp4"`, `"relativePath":"../flat.mp4"`, 1),
		"missing caption proof": strings.Replace(base, `"captions":[{"language":"en","format":"mov_text","embedded":true}]`, `"captions":[]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "manifest.json")
			if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
				t.Fatalf("write manifest: %v", err)
			}
			if _, err := LoadManifest(path); err == nil {
				t.Fatal("invalid demo manifest was accepted")
			}
		})
	}
}

func TestApprovedLicenseIncludesAttributedOpenMedia(t *testing.T) {
	if !approvedLicense("CC-BY-3.0") {
		t.Fatal("CC BY 3.0 demo media was not accepted")
	}
}

func TestVerifyCorpusRejectsSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.mp4")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatalf("write outside fixture: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "flat.mp4")); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	manifest := validManifestForPaths(t, root, "flat.mp4", "vr.mp4")
	writeFixture(t, root, "vr.mp4", []byte("v"))
	manifest.Assets[0].SHA256 = digest([]byte("x"))
	manifest.Assets[0].Bytes = 1
	manifest.Assets[1].SHA256 = digest([]byte("v"))
	manifest.Assets[1].Bytes = 1
	if _, err := VerifyCorpus(context.Background(), manifest, root); err == nil ||
		!strings.Contains(err.Error(), "regular file") {
		t.Fatalf("symlinked corpus asset was not rejected: %v", err)
	}
}

func validManifestForPaths(t *testing.T, _ string, flatPath, vrPath string) Manifest {
	t.Helper()
	return Manifest{SchemaVersion: SchemaVersion, CorpusID: "demo-v1", LibraryName: "Demo", Assets: []Asset{
		{ID: "flat", RelativePath: flatPath, SHA256: strings.Repeat("a", 64), Bytes: 1,
			MediaType: "video/mp4", Source: "urn:velvet:generated:flat", Attribution: "Synthetic",
			SPDXLicense: "CC0-1.0", RedistributionApproved: true,
			Generator:    Generator{Tool: "FFmpeg", Version: "8.1.2", Recipe: "flat"},
			Presentation: Presentation{Kind: "flat", Projection: "rectilinear", StereoLayout: "mono"},
			Captions:     []Caption{{Language: "en", Format: "mov_text", Embedded: true}}},
		{ID: "vr", RelativePath: vrPath, SHA256: strings.Repeat("b", 64), Bytes: 1,
			MediaType: "video/mp4", Source: "urn:velvet:generated:vr", Attribution: "Synthetic",
			SPDXLicense: "CC0-1.0", RedistributionApproved: true,
			Generator:    Generator{Tool: "FFmpeg", Version: "8.1.2", Recipe: "vr"},
			Presentation: Presentation{Kind: "vr180", Projection: "equirectangular_180", StereoLayout: "side_by_side"}},
	}}
}

func writeFixture(t *testing.T, root, relative string, contents []byte) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create fixture directory: %v", err)
	}
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

func digest(contents []byte) string {
	sum := sha256.Sum256(contents)
	return hex.EncodeToString(sum[:])
}

func decimal(value int) string {
	const digits = "0123456789"
	if value == 0 {
		return "0"
	}
	result := ""
	for value > 0 {
		result = string(digits[value%10]) + result
		value /= 10
	}
	return result
}
