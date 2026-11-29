package generatedassets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestMediaInputMatchingScanIdentitySkipsTheHash(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "scene.mp4")
	if err := os.WriteFile(path, []byte("cataloged bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	modified := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	location := storage.InspectionLocation{SourceRoot: root, RelativePath: "scene.mp4",
		Size: int64(len("cataloged bytes")), ModifiedAt: modified.Add(400 * time.Millisecond)}
	// A wrong digest proves the file was trusted by its size and timestamp.
	wrong := hex.EncodeToString(make([]byte, sha256.Size))
	if err := verifyMediaInput(context.Background(), location, path, wrong); err != nil {
		t.Fatalf("matching size and modification second should be trusted: %v", err)
	}

	location.Size++
	if err := verifyMediaInput(context.Background(), location, path, wrong); err == nil {
		t.Fatal("a size change must fall back to hashing the source")
	}
	location.Size--
	location.ModifiedAt = modified.Add(time.Minute)
	if err := verifyMediaInput(context.Background(), location, path, wrong); err == nil {
		t.Fatal("a timestamp change must fall back to hashing the source")
	}
	sum := sha256.Sum256([]byte("cataloged bytes"))
	if err := verifyMediaInput(context.Background(), location, path, hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("an unchanged digest still verifies after the fallback: %v", err)
	}
}

func TestMediaInputWithoutScanIdentityIsHashed(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "member.jpg")
	if err := os.WriteFile(path, []byte("archive member"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	wrong := hex.EncodeToString(make([]byte, sha256.Size))
	for name, location := range map[string]storage.InspectionLocation{
		"unknown identity": {SourceRoot: root, RelativePath: "member.jpg"},
		"archive member": {SourceRoot: root, RelativePath: "photos.zip", ArchiveMemberPath: "member.jpg",
			Size: info.Size(), ModifiedAt: info.ModTime()},
	} {
		if err := verifyMediaInput(context.Background(), location, path, wrong); err == nil {
			t.Fatalf("%s was trusted without hashing", name)
		}
	}
}
