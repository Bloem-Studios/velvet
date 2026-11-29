package scanner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestScanPersistsNewChangedAndReusedCounts(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	library, err := db.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Incremental"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("first.mp4", "first content")
	_, err = db.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID, Name: "Scenes", Kind: storage.LibrarySourceKindFilesystem, Locator: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	service := New(db)
	defer service.Close()
	scan := func() storage.ScanCounters {
		t.Helper()
		job, _, err := service.Start(ctx, library.ID)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			job, err = service.Get(ctx, library.ID, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if job.Status == storage.ScanJobCompleted {
				return job.Counters
			}
			if job.Status == storage.ScanJobFailed {
				t.Fatalf("scan failed: %+v", job)
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("scan did not finish")
		return storage.ScanCounters{}
	}
	if c := scan(); c.NewFiles != 1 || c.ChangedFiles != 0 || c.HashedFiles != 1 {
		t.Fatalf("new file: %+v", c)
	}
	if c := scan(); c.NewFiles != 0 || c.ChangedFiles != 0 || c.UnchangedFiles != 1 || c.BytesHashed != 0 {
		t.Fatalf("reuse: %+v", c)
	}
	write("first.mp4", "changed content has different size")
	write("second.mp4", "second content")
	if c := scan(); c.NewFiles != 1 || c.ChangedFiles != 1 || c.HashedFiles != 2 {
		t.Fatalf("changed and new: %+v", c)
	}
}
