package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The I-frame playlist is a playback resource like any other: owner-scoped,
// HEAD and GET, and revalidated because it grows with the encode.
func TestIFrameManifestResourceUsesPlaybackAuthorization(t *testing.T) {
	root := t.TempDir()
	body := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-I-FRAMES-ONLY\n"
	if err := os.MkdirAll(filepath.Join(root, "playback", "session-1"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "playback", "session-1", "iframes.m3u8"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	owner := httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user-1", Roles: []string{"user"}}
	store := &playbackSessionStoreStub{session: storage.PlaybackSession{ID: "session-1", Status: "running",
		OwnerSubjectDigest: httpapi.PrincipalIdentityDigest(owner)},
		resources: []storage.PlaybackResource{{ID: "iframes-1", SessionID: "session-1", Kind: "iframe_manifest",
			StorageKey: "playback/session-1/iframes.m3u8", ContentType: "application/vnd.apple.mpegurl",
			SizeBytes: int64(len(body)), ChecksumSHA256: strings.Repeat("a", 64)}}}
	handler := func(identity identityResolverStub) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{GeneratedAssetRoot: root, PlaybackSessions: store,
			Identity: identity}).Routes()
	}
	const path = "/api/v1/playback-sessions/session-1/resources/iframes-1"
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		response := httptest.NewRecorder()
		handler(identityResolverStub{principal: owner}).ServeHTTP(response, httptest.NewRequest(method, path, nil))
		wantBody := body
		if method == http.MethodHead {
			wantBody = ""
		}
		if response.Code != http.StatusOK || response.Body.String() != wantBody ||
			response.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" ||
			response.Header().Get("Cache-Control") != "private, no-cache" {
			t.Fatalf("%s I-frame manifest: code=%d headers=%v body=%q", method, response.Code, response.Header(),
				response.Body.String())
		}
	}
	other := httptest.NewRecorder()
	handler(identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user-2",
		Roles: []string{"user"}}}).ServeHTTP(other, httptest.NewRequest(http.MethodGet, path, nil))
	if other.Code != http.StatusNotFound {
		t.Fatalf("another user read the I-frame manifest: %d", other.Code)
	}
	anonymous := httptest.NewRecorder()
	handler(identityResolverStub{err: httpapi.ErrUnauthenticated}).ServeHTTP(anonymous,
		httptest.NewRequest(http.MethodHead, path, nil))
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("an anonymous request read the I-frame manifest: %d", anonymous.Code)
	}
}
