package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowseSourceDirectoriesStaysInsideConfiguredRoots(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Movies", "TV"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatalf("create directory %s: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "readme.txt"), []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("create file: %v", err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "Outside")); err != nil {
		t.Fatalf("create escaping symlink: %v", err)
	}

	handler := NewTestHandler(t, Dependencies{
		SourceBrowseRoots: []string{root},
	})
	response := httptest.NewRecorder()
	handler.browseSourceDirectories(response, httptest.NewRequest(http.MethodGet,
		"/api/v1/system/source-directories?path="+root, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("browse configured root returned %d: %s", response.Code, response.Body.String())
	}
	var body sourceDirectoryResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Items) != 2 || body.Items[0].Name != "Movies" || body.Items[1].Name != "TV" {
		t.Fatalf("expected only sorted in-root directories, got %#v", body.Items)
	}
	if body.Path != root || body.ParentPath != "" {
		t.Fatalf("unexpected root navigation: %#v", body)
	}

	denied := httptest.NewRecorder()
	handler.browseSourceDirectories(denied, httptest.NewRequest(http.MethodGet,
		"/api/v1/system/source-directories?path="+outside, nil))
	if denied.Code != http.StatusForbidden {
		t.Fatalf("outside path returned %d, want %d", denied.Code, http.StatusForbidden)
	}
}
