package deployment_test

import (
	"archive/tar"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStackImagePinsAcceptDockerAndOCIArchiveFormats(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	script, err := os.ReadFile("../../../../deploy/compose/build-local-images.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, function, ok := strings.Cut(string(script), "transfer_image_id() {\n")
	if !ok {
		t.Fatal("image pin function missing")
	}
	function, _, ok = strings.Cut(function, "\n}\n")
	if !ok {
		t.Fatal("image pin function terminator missing")
	}
	digest := strings.Repeat("a", 64)
	for _, test := range []struct {
		name   string
		config string
		tag    string
		valid  bool
	}{
		{"docker24", digest + ".json", "velvet:test", true},
		{"oci", "blobs/sha256/" + digest, "velvet:test", true},
		{"malformed_digest", "blobs/sha256/not-a-digest", "velvet:test", false},
		{"unexpected_path", "nested/" + digest + ".json", "velvet:test", false},
		{"missing_tag", digest + ".json", "unrelated:test", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			manifest, err := json.Marshal([]map[string]any{{"Config": test.config, "RepoTags": []string{test.tag}}})
			if err != nil {
				t.Fatal(err)
			}
			archive := filepath.Join(t.TempDir(), "images.tar")
			file, err := os.Create(archive)
			if err != nil {
				t.Fatal(err)
			}
			writer := tar.NewWriter(file)
			if err := writer.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(manifest))}); err != nil {
				t.Fatal(err)
			}
			if _, err := writer.Write(manifest); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			command := exec.Command("sh", "-c", "transfer_image_id() {\n"+function+"\n}\ntransfer_image_id velvet:test")
			command.Env = append(os.Environ(), "TRANSFER_ARCHIVE="+archive)
			output, err := command.CombinedOutput()
			if test.valid {
				if err != nil || string(output) != "sha256:"+digest {
					t.Fatalf("incorrect image pin: %q, %v", output, err)
				}
			} else if err == nil {
				t.Fatalf("invalid archive accepted: %q", output)
			}
		})
	}
}
