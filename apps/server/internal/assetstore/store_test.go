package assetstore_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/assetstore"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/s3fixture"
)

func TestConcurrentS3PublicationUsesOneImmutableObject(t *testing.T) {
	remote := s3fixture.New(t)
	ctx := context.Background()
	store, err := assetstore.New(ctx, t.TempDir(), assetstore.Config{Backend: "s3", Bucket: "artwork", Region: "us-east-1", Endpoint: remote.URL, PathStyle: true, AllowHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(staged, []byte("same generation"), 0600); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan assetstore.Published, 8)
	failures := make(chan error, 8)
	var workers sync.WaitGroup
	for range 8 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			result, err := store.Publish(ctx, "asset.jpg", staged)
			results <- result
			failures <- err
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	var key string
	for result := range results {
		if key != "" && result.Key != key {
			t.Fatal("concurrent references diverged")
		}
		key = result.Key
	}
	if remote.Count() != 1 || remote.Puts() != 1 {
		t.Fatalf("duplicate publication: objects=%d writes=%d", remote.Count(), remote.Puts())
	}
}

func TestS3SelectionPreservesLegacyLocalReadsAndRejectsEscapingSymlinks(t *testing.T) {
	remote := s3fixture.New(t)
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "legacy.jpg"), []byte("legacy"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape.jpg")); err != nil {
		t.Fatal(err)
	}
	store, err := assetstore.New(ctx, root, assetstore.Config{Backend: "s3", Bucket: "artwork", Region: "us-east-1", Endpoint: remote.URL, PathStyle: true, AllowHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	file, err := store.Open(ctx, "legacy.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || string(data) != "legacy" {
		t.Fatalf("legacy: %q %v", data, err)
	}
	if _, err := store.Open(ctx, "escape.jpg"); err == nil {
		t.Fatal("escaped storage root")
	}
	if remote.Count() != 0 {
		t.Fatal("reading local bytes uploaded them")
	}
}

func TestPublicationAndRestartReadsLocalAndS3(t *testing.T) {
	remote := s3fixture.New(t)
	for _, backend := range []string{"local", "s3"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			cfg := assetstore.Config{Backend: backend, Bucket: "artwork", Region: "us-east-1", Endpoint: remote.URL, PathStyle: true, AllowHTTP: true, Prefix: "velvet"}
			store, err := assetstore.New(ctx, root, cfg)
			if err != nil {
				t.Fatal(err)
			}
			staged := filepath.Join(t.TempDir(), "output")
			if err := os.WriteFile(staged, []byte("verified-thumbnail"), 0600); err != nil {
				t.Fatal(err)
			}
			first, err := store.Publish(ctx, "asset.jpg", staged)
			if err != nil {
				t.Fatal(err)
			}
			second, err := store.Publish(ctx, "asset.jpg", staged)
			if err != nil || first != second {
				t.Fatalf("retry: %#v %#v %v", first, second, err)
			}
			// A fresh store reading persisted references does not require process cache.
			cfg.Backend = "local"
			restarted, err := assetstore.New(ctx, root, cfg)
			if err != nil {
				t.Fatal(err)
			}
			file, err := restarted.Open(ctx, first.Key)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := file.Seek(9, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(file)
			if err != nil || string(data) != "thumbnail" {
				t.Fatalf("range: %q %v", data, err)
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			data, err = io.ReadAll(file)
			if err != nil || string(data) != "verified-thumbnail" {
				t.Fatalf("read: %q %v", data, err)
			}
			if backend == "s3" && remote.Puts() != 1 {
				t.Fatalf("retry uploaded duplicate: %d", remote.Puts())
			}
		})
	}
}

func TestS3FailuresAndTargetChangesAreNotMissingObjects(t *testing.T) {
	remote := s3fixture.New(t)
	cfg := assetstore.Config{Backend: "s3", Bucket: "artwork", Region: "us-east-1", Endpoint: remote.URL, PathStyle: true, AllowHTTP: true}
	ctx := context.Background()
	store, err := assetstore.New(ctx, t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(staged, []byte("artwork"), 0600); err != nil {
		t.Fatal(err)
	}
	remote.Fail(403)
	if _, err := store.Publish(ctx, "asset.jpg", staged); !errors.Is(err, assetstore.ErrUnavailable) {
		t.Fatalf("publish failure: %v", err)
	}
	remote.Fail(0)
	asset, err := store.Publish(ctx, "asset.jpg", staged)
	if err != nil {
		t.Fatal(err)
	}
	remote.Fail(403)
	if _, err := store.Open(ctx, asset.Key); !errors.Is(err, assetstore.ErrUnavailable) || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("outage: %v", err)
	}
	remote.Fail(0)
	remote.Fail(404) // A missing/unreachable bucket is not a missing individual asset.
	if _, err := store.Open(ctx, asset.Key); !errors.Is(err, assetstore.ErrUnavailable) || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing bucket classified as missing artwork: %v", err)
	}
	remote.Fail(0)
	cfg.Bucket = "another-bucket"
	other, err := assetstore.New(ctx, t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Open(ctx, asset.Key); !errors.Is(err, assetstore.ErrUnavailable) {
		t.Fatalf("target switch: %v", err)
	}
	if _, err := store.Open(ctx, "../outside"); err == nil {
		t.Fatal("path traversal accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.Publish(cancelled, "cancelled.jpg", staged); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

// A removed managed file is gone from either backend and
// no longer opens, removing it again is not an error, and a reference that
// could escape the store is refused.
func TestRemoveDeletesLocalAndS3Files(t *testing.T) {
	ctx := context.Background()
	remote := s3fixture.New(t)
	staged := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(staged, []byte("clip frame"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, config := range []assetstore.Config{{}, {Backend: "s3", Bucket: "artwork", Region: "us-east-1",
		Endpoint: remote.URL, PathStyle: true, AllowHTTP: true}} {
		store, err := assetstore.New(ctx, t.TempDir(), config)
		if err != nil {
			t.Fatal(err)
		}
		published, err := store.Publish(ctx, "asset.jpg", staged)
		if err != nil {
			t.Fatal(err)
		}
		if file, err := store.Open(ctx, published.Key); err != nil {
			t.Fatalf("%q open before remove: %v", config.Backend, err)
		} else {
			_ = file.Close()
		}
		for range 2 {
			if err := store.Remove(ctx, published.Key); err != nil {
				t.Fatalf("%q remove %s: %v", config.Backend, published.Key, err)
			}
		}
		if _, err := store.Open(ctx, published.Key); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%q open after remove = %v; want not exist", config.Backend, err)
		}
		if err := store.Remove(ctx, "../outside.jpg"); !errors.Is(err, assetstore.ErrInvalid) {
			t.Fatalf("%q escaping reference = %v", config.Backend, err)
		}
	}
	if remote.Count() != 0 {
		t.Fatalf("the S3 object was kept: %d objects", remote.Count())
	}
}
