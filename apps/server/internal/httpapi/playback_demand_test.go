package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type playbackDemandRecorder struct {
	mu       sync.Mutex
	requests []string
}

func (recorder *playbackDemandRecorder) SegmentRequested(sessionID string, sequence int) {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	recorder.requests = append(recorder.requests, sessionID+"#"+string(rune('0'+sequence)))
}

func (recorder *playbackDemandRecorder) PlaylistRequested(sessionID string) {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	recorder.requests = append(recorder.requests, sessionID+" playlist")
}

// TestSegmentRequestsReportPlaybackDemand feeds the delivery watchdog:
// every segment GET reports how far its viewer has fetched, and every media
// playlist GET that the viewer is still there; the master and HEAD requests
// report nothing.
func TestSegmentRequestsReportPlaybackDemand(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "playback", "session-1"), 0o750); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"master.m3u8": "#EXTM3U\n", "segment.m4s": "0123456789"} {
		if err := os.WriteFile(filepath.Join(root, "playback", "session-1", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	principal := httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user-1", Roles: []string{"user"}}
	store := &playbackSessionStoreStub{session: storage.PlaybackSession{ID: "session-1", Status: "running",
		OwnerSubjectDigest: httpapi.PrincipalIdentityDigest(principal)},
		resources: []storage.PlaybackResource{
			{ID: "master-1", SessionID: "session-1", Kind: "master", StorageKey: "playback/session-1/master.m3u8",
				ContentType: "application/vnd.apple.mpegurl", SizeBytes: 8, ChecksumSHA256: strings.Repeat("a", 64)},
			{ID: "segment-3", SessionID: "session-1", Kind: "segment", SequenceNumber: 3,
				StorageKey: "playback/session-1/segment.m4s", ContentType: "video/iso.segment", SizeBytes: 10,
				ChecksumSHA256: strings.Repeat("b", 64)},
			{ID: "media-1", SessionID: "session-1", Kind: "media", StorageKey: "playback/session-1/master.m3u8",
				ContentType: "application/vnd.apple.mpegurl", SizeBytes: 8, ChecksumSHA256: strings.Repeat("c", 64)},
		}}
	demand := &playbackDemandRecorder{}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{GeneratedAssetRoot: root, PlaybackSessions: store,
		PlaybackDemand: demand, Identity: identityResolverStub{principal: principal}}).Routes()
	for _, request := range []struct{ method, target string }{
		{http.MethodGet, "/api/v1/playback-sessions/session-1/master.m3u8"},
		{http.MethodHead, "/api/v1/playback-sessions/session-1/resources/segment-3"},
		{http.MethodGet, "/api/v1/playback-sessions/session-1/resources/segment-3"},
		{http.MethodHead, "/api/v1/playback-sessions/session-1/resources/media-1"},
		{http.MethodGet, "/api/v1/playback-sessions/session-1/resources/media-1"},
	} {
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, httptest.NewRequest(request.method, request.target, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", request.method, request.target, response.Code, response.Body.String())
		}
	}
	if !slices.Equal(demand.requests, []string{"session-1#3", "session-1 playlist"}) {
		t.Fatalf("demand reports = %v; want the segment 3 GET and the playlist GET", demand.requests)
	}
}
