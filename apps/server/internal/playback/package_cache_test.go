package playback

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestCompletedPackageCacheRejectsIncompleteOrTruncatedPackages(t *testing.T) {
	service := &DeliveryService{config: DeliveryConfig{PersistentRoot: t.TempDir()}}
	raw := t.TempDir()
	if err := os.WriteFile(filepath.Join(raw, "media.m3u8"), []byte("#EXTM3U\n#EXT-X-ENDLIST\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raw, "segment-000000.m4s"), []byte("complete segment"), 0o600); err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("a", 64)
	if err := service.cacheCompletedPackage(context.Background(), key, raw, nil); err != nil {
		t.Fatal(err)
	}
	root := service.cachedPackageRoot(key)
	if root == "" {
		t.Fatal("completed cache unavailable")
	}
	if err := os.WriteFile(filepath.Join(root, "segment-000000.m4s"), []byte("truncated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if service.cachedPackageRoot(key) != "" {
		t.Fatal("truncated cached package was reused")
	}
}

func TestPackageIdentitySeparatesContentAndOutputPlansButNotOwners(t *testing.T) {
	work := storage.PlaybackSessionWork{SourceSHA256: strings.Repeat("a", 64), Session: storage.PlaybackSession{Intent: "direct"}}
	key := playbackPackageKey(work)
	other := work
	other.Session.ID = "new"
	other.Session.OwnerSubjectDigest = strings.Repeat("b", 64)
	if playbackPackageKey(other) != key {
		t.Fatal("authorization identity changed the immutable byte cache key")
	}
	other = work
	other.SourceSHA256 = strings.Repeat("c", 64)
	if playbackPackageKey(other) == key {
		t.Fatal("different source bytes shared a cache key")
	}
	other = work
	other.Session.StereoLayout = "top_bottom"
	if playbackPackageKey(other) == key {
		t.Fatal("different layout shared a cache key")
	}
	other = work
	other.Session.HorizontalFOV = 120
	if playbackPackageKey(other) == key {
		t.Fatal("different horizontal projection shared a cache key")
	}
	other = work
	other.Session.VerticalFOV = 100
	if playbackPackageKey(other) == key {
		t.Fatal("different vertical projection shared a cache key")
	}
	other = work
	other.Session.Intent = "transcode"
	if playbackPackageKey(other) == key {
		t.Fatal("different stream plan shared a cache key")
	}
}
