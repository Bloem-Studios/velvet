package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A VR player streams the original file directly (no transcode,
// no download reservation) when policy allows original media and the
// rendition fits the playback limits.
func TestRenditionMediaStreamsTheOriginalInlineForCatalogReaders(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "scene.mp4"), []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := &playbackSessionStoreStub{original: storage.OriginalMediaLocation{SourceRoot: root,
		RelativePath: "scene.mp4", SizeBytes: 10, SHA256: strings.Repeat("c", 64), LibraryID: "library-1",
		Width: 8192, Height: 4096, Bitrate: 80_000_000}}
	for _, principal := range []httpapi.Principal{
		{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}},
		{Kind: httpapi.PrincipalUserDevice, Subject: "viewer", Roles: []string{"user"}, CredentialID: "quest"},
	} {
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{PlaybackSessions: store,
			Identity: identityResolverStub{principal: principal}})
		request := httptest.NewRequest(http.MethodGet, "/api/v1/scenes/scene-1/renditions/rendition-1/media", nil)
		request.Header.Set("Range", "bytes=2-5")
		response := httptest.NewRecorder()
		handler.Routes().ServeHTTP(response, request)
		if response.Code != http.StatusPartialContent || response.Body.String() != "2345" ||
			!strings.HasPrefix(response.Header().Get("Content-Disposition"), "inline") ||
			response.Header().Get("Content-Type") != "video/mp4" ||
			response.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s: direct original not streamed: %d %v %q", principal.Kind, response.Code,
				response.Header(), response.Body.String())
		}
		head := httptest.NewRecorder()
		handler.Routes().ServeHTTP(head, httptest.NewRequest(http.MethodHead,
			"/api/v1/scenes/scene-1/renditions/rendition-1/media", nil))
		if head.Code != http.StatusOK || head.Header().Get("Accept-Ranges") != "bytes" {
			t.Fatalf("%s: direct original HEAD: %d %v", principal.Kind, head.Code, head.Header())
		}
	}
	missing := httpapi.NewTestHandler(t, httpapi.Dependencies{PlaybackSessions: &playbackSessionStoreStub{},
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "viewer", Roles: []string{"user"}}}})
	notFound := httptest.NewRecorder()
	missing.Routes().ServeHTTP(notFound, httptest.NewRequest(http.MethodGet,
		"/api/v1/scenes/scene-1/renditions/rendition-1/media", nil))
	if notFound.Code != http.StatusNotFound {
		t.Fatalf("missing original answered %d", notFound.Code)
	}
}

func TestRenditionMediaHonorsOriginalMediaAndPlaybackLimitPolicy(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "scene.mkv"), []byte("mkv"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := &playbackSessionStoreStub{original: storage.OriginalMediaLocation{SourceRoot: root,
		RelativePath: "scene.mkv", SizeBytes: 3, SHA256: strings.Repeat("d", 64), LibraryID: "library-1",
		Width: 8192, Height: 4096, Bitrate: 80_000_000}}
	for name, patch := range map[string]storage.ClientPolicyPatch{
		"original media":  {OriginalMediaAllowed: new(false)},
		"playback width":  {MaxPlaybackWidth: new(int64(4096))},
		"playback height": {MaxPlaybackHeight: new(int64(2048))},
		"bitrate":         {MaxPlaybackBitrate: new(int64(40_000_000))},
	} {
		database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.UpsertClientPolicyScope(ctx, "production", "device_class", "protocol", patch, 0); err != nil {
			t.Fatal(err)
		}
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{PlaybackSessions: store, ClientPolicies: database,
			Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
				Subject: "viewer", Roles: []string{"user"}}}})
		request := httptest.NewRequest(http.MethodGet, "/api/v1/scenes/scene-1/renditions/rendition-1/media", nil)
		request.Header.Set("Velvet-Device-Class", "protocol")
		response := httptest.NewRecorder()
		handler.Routes().ServeHTTP(response, request)
		if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "original_media_denied_by_policy") {
			t.Fatalf("%s policy not enforced: %d %s", name, response.Code, response.Body.String())
		}
		_ = database.Close()
	}
}
