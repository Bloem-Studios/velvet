package deployment

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The CycloneDX inventory of the source-built Intel stack. Its components are not
// Debian packages or language artifacts, so Trivy's image scan cannot see them; the release gate
// scans this file instead (scripts/deps/trivy-scan.sh), and the image ships it beside the lock at
// /usr/share/velvet/intel-media-stack.cdx.json.
const intelMediaSBOMPath = "../../media/intel-media-stack.cdx.json"

type cdxHash struct {
	Alg     string `json:"alg"`
	Content string `json:"content"`
}

type cdxReference struct {
	Type   string    `json:"type"`
	URL    string    `json:"url"`
	Hashes []cdxHash `json:"hashes,omitempty"`
}

type cdxCommit struct {
	UID string `json:"uid"`
	URL string `json:"url"`
}

type cdxLicense struct {
	Expression string `json:"expression"`
}

type cdxProperty struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type cdxComponent struct {
	BOMRef             string         `json:"bom-ref"`
	Type               string         `json:"type"`
	Name               string         `json:"name"`
	Version            string         `json:"version"`
	Description        string         `json:"description,omitempty"`
	Licenses           []cdxLicense   `json:"licenses,omitempty"`
	Purl               string         `json:"purl,omitempty"`
	ExternalReferences []cdxReference `json:"externalReferences,omitempty"`
	Pedigree           *struct {
		Commits []cdxCommit `json:"commits"`
	} `json:"pedigree,omitempty"`
	Properties []cdxProperty `json:"properties,omitempty"`
}

type cdxDependency struct {
	Ref       string   `json:"ref"`
	DependsOn []string `json:"dependsOn"`
}

type cdxBOM struct {
	BOMFormat   string `json:"bomFormat"`
	SpecVersion string `json:"specVersion"`
	Version     int    `json:"version"`
	Metadata    struct {
		Component cdxComponent `json:"component"`
	} `json:"metadata"`
	Components   []cdxComponent  `json:"components"`
	Dependencies []cdxDependency `json:"dependencies"`
}

type intelMediaSBOMLock struct {
	Release    string `json:"release"`
	Components []struct {
		Name       string   `json:"name"`
		Version    string   `json:"version"`
		Tag        string   `json:"tag"`
		Commit     string   `json:"commit"`
		Repository string   `json:"repository"`
		URL        string   `json:"url"`
		SHA256     string   `json:"sha256"`
		License    string   `json:"license"`
		Ships      []string `json:"ships"`
		Use        string   `json:"use"`
	} `json:"components"`
}

// intelMediaSBOM is the SBOM the lock implies, byte for byte: no timestamp or serial number, so
// the same lock always gives the same file. Each component is identified by its GitHub purl at the
// pinned tag, with the commit in its pedigree and the archive SHA-256 on its distribution
// reference (the hash is of the source archive the image builds from, not of a shipped binary).
func intelMediaSBOM(t *testing.T) []byte {
	t.Helper()
	var lock intelMediaSBOMLock
	readJSON(t, "../../media/intel-media-stack.lock.json", &lock)
	var bom cdxBOM
	bom.BOMFormat = "CycloneDX"
	bom.SpecVersion = "1.5"
	bom.Version = 1
	bom.Metadata.Component = cdxComponent{
		BOMRef:      "velvet-server-intel-media-stack",
		Type:        "application",
		Name:        "velvet-server-intel-media-stack",
		Version:     strings.TrimSpace(strings.SplitN(lock.Release, "(", 2)[0]),
		Description: "Intel's media stack built from pinned upstream source in the Velvet server image (amd64): " + lock.Release + ". Generated from media/intel-media-stack.lock.json.",
	}
	root := cdxDependency{Ref: bom.Metadata.Component.BOMRef, DependsOn: []string{}}
	for _, component := range lock.Components {
		repository := strings.TrimPrefix(component.Repository, "https://github.com/")
		purl := "pkg:github/" + repository + "@" + component.Tag
		entry := cdxComponent{
			BOMRef:      purl,
			Type:        "library",
			Name:        component.Name,
			Version:     component.Version,
			Description: component.Use,
			Licenses:    []cdxLicense{{Expression: component.License}},
			Purl:        purl,
			ExternalReferences: []cdxReference{
				{Type: "vcs", URL: component.Repository},
				{Type: "distribution", URL: component.URL, Hashes: []cdxHash{{Alg: "SHA-256", Content: component.SHA256}}},
			},
			Pedigree: &struct {
				Commits []cdxCommit `json:"commits"`
			}{Commits: []cdxCommit{{UID: component.Commit, URL: component.Repository + "/commit/" + component.Commit}}},
		}
		for _, file := range component.Ships {
			entry.Properties = append(entry.Properties, cdxProperty{Name: "velvet:ships", Value: file})
		}
		bom.Components = append(bom.Components, entry)
		root.DependsOn = append(root.DependsOn, purl)
		bom.Dependencies = append(bom.Dependencies, cdxDependency{Ref: purl, DependsOn: []string{}})
	}
	bom.Dependencies = append([]cdxDependency{root}, bom.Dependencies...)
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(bom); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// The committed SBOM is exactly what the lock implies; VELVET_UPDATE_INTEL_MEDIA_SBOM=1 rewrites it
// after a lock change. build-intel-media.sh checks the same agreement in the image build, and the
// image ships it.
func TestIntelMediaSBOMMatchesTheLock(t *testing.T) {
	want := intelMediaSBOM(t)
	if os.Getenv("VELVET_UPDATE_INTEL_MEDIA_SBOM") == "1" {
		if err := os.WriteFile(intelMediaSBOMPath, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := mustRead(t, intelMediaSBOMPath); !bytes.Equal(got, want) {
		t.Fatalf("media/intel-media-stack.cdx.json does not match the lock; regenerate it with\n"+
			"  VELVET_UPDATE_INTEL_MEDIA_SBOM=1 go test -run TestIntelMediaSBOMMatchesTheLock ./internal/deployment/\nwant:\n%s", want)
	}
	var bom cdxBOM
	readJSON(t, intelMediaSBOMPath, &bom)
	for _, component := range bom.Components {
		if !strings.HasPrefix(component.Purl, "pkg:github/intel/") || !strings.Contains(component.Purl, "@") {
			t.Errorf("%s has purl %q", component.Name, component.Purl)
		}
	}

	dockerfile := string(mustRead(t, "../../Dockerfile"))
	_, amd64 := dockerfileStage(t, dockerfile, "intel-media-amd64")
	for _, text := range []string{
		"COPY media/intel-media-stack.cdx.json /tmp/intel-media-stack.cdx.json",
		"RUN build-intel-media /tmp/intel-media-stack.lock.json /tmp/intel-media-stack.cdx.json /tmp/intel-media-sources /out",
	} {
		if !strings.Contains(amd64, text) {
			t.Errorf("stage intel-media-amd64 is missing %q", text)
		}
	}
	script := string(mustRead(t, "../../scripts/build-intel-media.sh"))
	for _, text := range []string{
		`check_sbom "$lock" "$sbom"`,
		`cp "$sbom" "$out/usr/share/velvet/intel-media-stack.cdx.json"`,
	} {
		if !strings.Contains(script, text) {
			t.Errorf("build-intel-media.sh is missing %q", text)
		}
	}
	rootfs := string(mustRead(t, "../../scripts/runtime-rootfs.sh"))
	if !strings.Contains(rootfs, "/usr/share/velvet/intel-media-stack.cdx.json") {
		t.Error("runtime-rootfs.sh check does not require the SBOM in the image")
	}

	// The release gate scans it with the same rule and exceptions as the images.
	scan := string(mustRead(t, "../../../../scripts/deps/trivy-scan.sh"))
	for _, text := range []string{
		"sbom=apps/server/media/intel-media-stack.cdx.json",
		`sbom --ignorefile apps/server/.trivyignore.yaml "$sbom"`,
	} {
		if !strings.Contains(scan, text) {
			t.Errorf("scripts/deps/trivy-scan.sh is missing %q", text)
		}
	}
}
