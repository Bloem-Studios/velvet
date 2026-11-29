package filelifecycle_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/filelifecycle"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestMoveTrashRecoverAndDeleteAreTripleGatedAndPreserveIdentity(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "media", "velvet")
	if err := os.MkdirAll(filepath.Join(root, "scenes"), 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "scenes", "one.mp4")
	content := []byte("media-one")
	if err := os.WriteFile(path, content, 0o640); err != nil {
		t.Fatal(err)
	}
	modified := time.Now().UTC().Truncate(time.Second)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Managed media"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID, Name: "Velvet managed", Kind: storage.LibrarySourceKindFilesystem, Locator: root, Enabled: true, Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID, RelativePath: "scenes/one.mp4", SHA256: hex.EncodeToString(digest[:]), Size: int64(len(content)), ModifiedAt: modified, ObservedAt: modified}}); err != nil {
		t.Fatal(err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("locations %#v %v", locations, err)
	}
	original := locations[0]
	service, err := filelifecycle.New(database, filelifecycle.Config{WritableRoots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := service.Move(ctx, library.ID, original.ID, "scenes/renamed.mp4", filelifecycle.ConfirmMove, "actor-digest")
	if err != nil {
		t.Fatal(err)
	}
	if moved.LocationID != original.ID || moved.BlobID != original.BlobID {
		t.Fatalf("identity changed: %#v", moved)
	}
	if _, err := os.Stat(filepath.Join(root, "scenes", "renamed.mp4")); err != nil {
		t.Fatal(err)
	}
	trashed, err := service.Trash(ctx, library.ID, original.ID, filelifecycle.ConfirmTrash, "actor-digest")
	if err != nil || trashed.Status != "completed" {
		t.Fatalf("trash %#v %v", trashed, err)
	}
	locations, _ = database.ListFileLocations(ctx, library.ID)
	if locations[0].Available {
		t.Fatal("trashed media remained available")
	}
	recovered, err := service.Recover(ctx, library.ID, original.ID, filelifecycle.ConfirmRecover, "actor-digest")
	if err != nil || recovered.Status != "completed" {
		t.Fatalf("recover %#v %v", recovered, err)
	}
	locations, _ = database.ListFileLocations(ctx, library.ID)
	if !locations[0].Available || locations[0].RelativePath != "scenes/renamed.mp4" {
		t.Fatalf("recovery state %#v", locations[0])
	}
	metadata, err := service.RemoveMetadata(ctx, library.ID, original.ID, filelifecycle.ConfirmMetadata, "actor-digest")
	if err != nil || metadata.Status != "completed" {
		t.Fatalf("remove metadata %#v %v", metadata, err)
	}
	if _, err := os.Stat(filepath.Join(root, "scenes", "renamed.mp4")); err != nil {
		t.Fatalf("metadata removal touched bytes: %v", err)
	}
	locations, _ = database.ListFileLocations(ctx, library.ID)
	if locations[0].Cataloged {
		t.Fatal("metadata-only removal remained cataloged")
	}
	deleted, err := service.DeletePhysical(ctx, library.ID, original.ID, filelifecycle.ConfirmDelete, "actor-digest")
	if err != nil || deleted.Status != "completed" {
		t.Fatalf("delete %#v %v", deleted, err)
	}
	locations, _ = database.ListFileLocations(ctx, library.ID)
	if locations[0].Available {
		t.Fatal("deleted media advertised available")
	}
}

func TestPhysicalLifecycleRejectsReadOnlyContainmentCollisionRaceAndCrossDevice(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "managed")
	_ = os.MkdirAll(root, 0o750)
	path := filepath.Join(root, "a.mp4")
	_ = os.WriteFile(path, []byte("abc"), 0o640)
	modified := time.Now().UTC().Truncate(time.Second)
	_ = os.Chtimes(path, modified, modified)
	db, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	library, _ := db.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Gates"})
	source, _ := db.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID, Name: "Managed", Kind: storage.LibrarySourceKindFilesystem, Locator: root, Enabled: true, Writable: false})
	digest := sha256.Sum256([]byte("abc"))
	_ = db.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID, RelativePath: "a.mp4", SHA256: hex.EncodeToString(digest[:]), Size: 3, ModifiedAt: modified, ObservedAt: modified}})
	locations, _ := db.ListFileLocations(ctx, library.ID)
	service, _ := filelifecycle.New(db, filelifecycle.Config{WritableRoots: []string{root}})
	if _, err := service.Move(ctx, library.ID, locations[0].ID, "b.mp4", filelifecycle.ConfirmMove, "actor"); !errors.Is(err, filelifecycle.ErrReadOnly) {
		t.Fatalf("read-only: %v", err)
	}
	source.Writable = true
	_, _ = db.UpdateLibrarySource(ctx, source.ID, storage.CreateLibrarySourceParams{LibraryID: library.ID, Name: source.Name, Kind: source.Kind, Locator: source.Locator, Enabled: true, Writable: true})
	if _, err := service.Move(ctx, library.ID, locations[0].ID, "../escape.mp4", filelifecycle.ConfirmMove, "actor"); !errors.Is(err, filelifecycle.ErrPathEscape) {
		t.Fatalf("escape: %v", err)
	}
	if _, err := service.Move(ctx, storage.DefaultLibraryID, locations[0].ID, "wrong-owner.mp4", filelifecycle.ConfirmMove, "actor"); !errors.Is(err, storage.ErrFileLifecycleNotFound) {
		t.Fatalf("source ownership: %v", err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Move(ctx, library.ID, locations[0].ID, "linked/escaped.mp4", filelifecycle.ConfirmMove, "actor"); !errors.Is(err, filelifecycle.ErrPathEscape) {
		t.Fatalf("symlink escape: %v", err)
	}
	_ = os.WriteFile(filepath.Join(root, "collision.mp4"), []byte("x"), 0o640)
	if _, err := service.Move(ctx, library.ID, locations[0].ID, "collision.mp4", filelifecycle.ConfirmMove, "actor"); !errors.Is(err, filelifecycle.ErrCollision) {
		t.Fatalf("collision: %v", err)
	}
	_ = os.WriteFile(path, []byte("changed"), 0o640)
	if _, err := service.Move(ctx, library.ID, locations[0].ID, "race.mp4", filelifecycle.ConfirmMove, "actor"); !errors.Is(err, filelifecycle.ErrSourceChanged) {
		t.Fatalf("race: %v", err)
	}
	_ = os.WriteFile(path, []byte("abc"), 0o640)
	_ = os.Chtimes(path, modified, modified)
	service.SetRenameForTest(func(string, string) error { return syscall.EXDEV })
	if _, err := service.Move(ctx, library.ID, locations[0].ID, "cross.mp4", filelifecycle.ConfirmMove, "actor"); !errors.Is(err, filelifecycle.ErrCrossDevice) {
		t.Fatalf("cross-device: %v", err)
	}
	service.SetRenameForTest(func(string, string) error { return syscall.EACCES })
	if _, err := service.Move(ctx, library.ID, locations[0].ID, "denied.mp4", filelifecycle.ConfirmMove, "actor"); !errors.Is(err, filelifecycle.ErrPermission) {
		t.Fatalf("permission: %v", err)
	}
}

func TestDeletePhysicalDoesNotFollowRetargetedParent(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	root := filepath.Join(base, "managed")
	parent := filepath.Join(root, "checked")
	outside := filepath.Join(base, "outside")
	for _, directory := range []string{parent, outside} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	content := []byte("dummy-media")
	modified := time.Now().UTC().Truncate(time.Second)
	for _, directory := range []string{parent, outside} {
		path := filepath.Join(directory, "one.mp4")
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Retarget test"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{
		LibraryID: library.ID, Name: "Managed", Kind: storage.LibrarySourceKindFilesystem,
		Locator: root, Enabled: true, Writable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{
		LibraryID: library.ID, SourceID: source.ID, RelativePath: "checked/one.mp4",
		SHA256: hex.EncodeToString(digest[:]), Size: int64(len(content)), ModifiedAt: modified, ObservedAt: modified,
	}}); err != nil {
		t.Fatal(err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("locations: %v %v", locations, err)
	}
	store := &recordingFailureStore{Database: database, onBegin: func() error {
		if err := os.Rename(parent, parent+"-parked"); err != nil {
			return err
		}
		return os.Symlink(outside, parent)
	}}
	service, err := filelifecycle.New(store, filelifecycle.Config{WritableRoots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeletePhysical(ctx, library.ID, locations[0].ID, filelifecycle.ConfirmDelete, "actor"); err == nil {
		t.Fatal("delete followed a parent replaced after validation")
	}
	for _, path := range []string{filepath.Join(outside, "one.mp4"), filepath.Join(parent+"-parked", "one.mp4")} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != string(content) {
			t.Fatalf("delete changed %s: %q %v", path, got, err)
		}
	}
}

type recordingFailureStore struct {
	*storage.Database
	onBegin          func() error
	operationID      string
	code             string
	restoreAvailable bool
}

func (store *recordingFailureStore) BeginFileLifecycleOperation(ctx context.Context, target storage.FileLifecycleTarget, action, toPath, actor string) (storage.FileLifecycleOperation, error) {
	operation, err := store.Database.BeginFileLifecycleOperation(ctx, target, action, toPath, actor)
	if err != nil || store.onBegin == nil {
		return operation, err
	}
	return operation, store.onBegin()
}

func (store *recordingFailureStore) FailFileLifecycleOperation(ctx context.Context, operationID, code string, restoreAvailable bool) error {
	store.operationID = operationID
	store.code = code
	store.restoreAvailable = restoreAvailable
	return store.Database.FailFileLifecycleOperation(ctx, operationID, code, restoreAvailable)
}

func TestRecoverRecordsFailureWhenCreatingDestinationFails(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "managed")
	if err := os.MkdirAll(filepath.Join(root, "blocked"), 0o750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "blocked", "one.mp4")
	content := []byte("media-one")
	if err := os.WriteFile(path, content, 0o640); err != nil {
		t.Fatal(err)
	}
	modified := time.Now().UTC().Truncate(time.Second)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Recovery failure library"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Managed", Kind: storage.LibrarySourceKindFilesystem, Locator: root, Enabled: true, Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "blocked/one.mp4", SHA256: hex.EncodeToString(digest[:]), Size: int64(len(content)),
		ModifiedAt: modified, ObservedAt: modified}}); err != nil {
		t.Fatal(err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("list file locations: %#v, %v", locations, err)
	}
	store := &recordingFailureStore{Database: database}
	service, err := filelifecycle.New(store, filelifecycle.Config{WritableRoots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Trash(ctx, library.ID, locations[0].ID, filelifecycle.ConfirmTrash, "actor"); err != nil {
		t.Fatalf("trash media: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "blocked")); err != nil {
		t.Fatalf("remove recovery parent: %v", err)
	}
	store.onBegin = func() error {
		return os.WriteFile(filepath.Join(root, "blocked"), []byte("not a directory"), 0o640)
	}

	operation, err := service.Recover(ctx, library.ID, locations[0].ID, filelifecycle.ConfirmRecover, "actor")
	if err == nil {
		t.Fatal("recover succeeded despite a destination parent that is a file")
	}
	if store.operationID != operation.ID || store.code != "filesystem_failed" || store.restoreAvailable {
		t.Fatalf("recover failure was not recorded: operation=%#v store=%#v", operation, store)
	}
}

// File lifecycle resolves a source's locator as the
// kernel does: with a/jump -> b/child, the source "a/jump/../lib" is b/lib, so
// a move acts on b/lib's file, never on a/lib's; and a move target with ".."
// is refused, never cleaned.
func TestLifecycleResolvesTheLocatorAsWritten(t *testing.T) {
	ctx := context.Background()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("media-b")
	for dir, data := range map[string][]byte{"a/lib": []byte("media-a"), "b/lib": content} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, dir, "one.mp4"), data, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(base, "b", "child"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "b", "child"), filepath.Join(base, "a", "jump")); err != nil {
		t.Fatal(err)
	}
	modified := time.Now().UTC().Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(base, "b", "lib", "one.mp4"), modified, modified); err != nil {
		t.Fatal(err)
	}
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Jumping"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Jumping", Kind: storage.LibrarySourceKindFilesystem, Locator: base + "/a/jump/../lib", Enabled: true,
		Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(content)
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "one.mp4", SHA256: hex.EncodeToString(digest[:]), Size: int64(len(content)), ModifiedAt: modified,
		ObservedAt: modified}}); err != nil {
		t.Fatal(err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("locations %#v %v", locations, err)
	}
	service, err := filelifecycle.New(database, filelifecycle.Config{WritableRoots: []string{base}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Move(ctx, library.ID, locations[0].ID, "x/../two.mp4", filelifecycle.ConfirmMove,
		"actor"); err == nil {
		t.Fatal("a move target with .. was accepted")
	}
	if _, err := service.Move(ctx, library.ID, locations[0].ID, "two.mp4", filelifecycle.ConfirmMove, "actor"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, "b", "lib", "two.mp4")); err != nil {
		t.Fatalf("the move did not act on b/lib, where the locator leads: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(base, "a", "lib", "one.mp4")); err != nil || string(data) != "media-a" {
		t.Fatalf("a/lib's file = %q, %v; want it untouched", data, err)
	}
}
