package httpapi

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const maxSourceDirectoryEntries = 500

type sourceDirectoryItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type sourceDirectoryResponse struct {
	Path       string                `json:"path"`
	ParentPath string                `json:"parentPath,omitempty"`
	Roots      []string              `json:"roots"`
	Items      []sourceDirectoryItem `json:"items"`
	Truncated  bool                  `json:"truncated"`
}

func cleanSourceBrowseRoots(roots []string) []string {
	if len(roots) > 32 {
		roots = roots[:32]
	}
	cleaned := make([]string, 0, len(roots))
	seen := make(map[string]struct{}, len(roots))
	for _, root := range roots {
		root = filepath.Clean(strings.TrimSpace(root))
		if root == "." || !filepath.IsAbs(root) {
			continue
		}
		if _, exists := seen[root]; exists {
			continue
		}
		seen[root] = struct{}{}
		cleaned = append(cleaned, root)
	}
	sort.Strings(cleaned)
	return cleaned
}

func (handler *Handler) browseSourceDirectories(response http.ResponseWriter, request *http.Request) {
	if len(handler.sourceBrowseRoots) == 0 {
		writeAPIError(response, request, http.StatusServiceUnavailable, "source_browse_unavailable",
			"No server media roots are available for browsing.")
		return
	}
	requested := strings.TrimSpace(request.URL.Query().Get("path"))
	if requested == "" {
		requested = handler.sourceBrowseRoots[0]
	}
	if len(requested) > 4096 {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"The requested directory path is too long.")
		return
	}
	requested = filepath.Clean(requested)
	root, ok := containingBrowseRoot(requested, handler.sourceBrowseRoots)
	if !ok {
		writeAPIError(response, request, http.StatusForbidden, "source_path_forbidden",
			"The requested directory is outside the configured media roots.")
		return
	}
	resolved, err := filepath.EvalSymlinks(requested)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeAPIError(response, request, http.StatusNotFound, "source_directory_not_found",
				"The requested directory was not found.")
			return
		}
		writeAPIError(response, request, http.StatusInternalServerError, "source_directory_unavailable",
			"The requested directory could not be read.")
		return
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil || !pathWithinRoot(resolved, resolvedRoot) {
		writeAPIError(response, request, http.StatusForbidden, "source_path_forbidden",
			"The requested directory is outside the configured media roots.")
		return
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		writeAPIError(response, request, http.StatusNotFound, "source_directory_not_found",
			"The requested directory was not found.")
		return
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			writeAPIError(response, request, http.StatusForbidden, "source_directory_forbidden",
				"The server cannot read this directory.")
			return
		}
		writeAPIError(response, request, http.StatusInternalServerError, "source_directory_unavailable",
			"The requested directory could not be read.")
		return
	}
	items := make([]sourceDirectoryItem, 0, min(len(entries), maxSourceDirectoryEntries))
	truncated := false
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if len(items) == maxSourceDirectoryEntries {
			truncated = true
			break
		}
		items = append(items, sourceDirectoryItem{Name: entry.Name(), Path: filepath.Join(requested, entry.Name())})
	}
	sort.Slice(items, func(left, right int) bool {
		return strings.ToLower(items[left].Name) < strings.ToLower(items[right].Name)
	})
	parent := ""
	if requested != root {
		candidate := filepath.Dir(requested)
		if pathWithinRoot(candidate, root) {
			parent = candidate
		}
	}
	writeJSON(response, http.StatusOK, sourceDirectoryResponse{
		Path: requested, ParentPath: parent, Roots: append([]string(nil), handler.sourceBrowseRoots...),
		Items: items, Truncated: truncated,
	})
}

func containingBrowseRoot(path string, roots []string) (string, bool) {
	for _, root := range roots {
		if pathWithinRoot(path, root) {
			return root, true
		}
	}
	return "", false
}

func pathWithinRoot(path, root string) bool {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
