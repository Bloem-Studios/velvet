//go:build unix

package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestArchiveImageFIFOReplacement(t *testing.T) {
	if root := os.Getenv("VELVET_IMAGE_FIFO_ROOT"); root != "" {
		testArchiveImageFIFOChild(t, root, os.Getenv("VELVET_IMAGE_FIFO_DSN"))
		return
	}
	root := t.TempDir()
	// The child runs with a minimal environment, so it is handed its
	// database rather than the administrator DSN.
	dsn := storagetest.DSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestArchiveImageFIFOReplacement$", "-test.v")
	cmd.Env = []string{"VELVET_IMAGE_FIFO_ROOT=" + root, "VELVET_IMAGE_FIFO_DSN=" + dsn, "TMPDIR=" + root, "GOMAXPROCS=2"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child failed (watchdog=%v): %v\n%s", ctx.Err(), err, output)
	}
}

func testArchiveImageFIFOChild(t *testing.T, root, dsn string) {
	// Constant limits: Rlimit is uint64 on Linux and darwin, int64 on FreeBSD.
	for resource, limit := range map[int]syscall.Rlimit{syscall.RLIMIT_CPU: {Cur: 5, Max: 5},
		syscall.RLIMIT_NOFILE: {Cur: 128, Max: 128}, syscall.RLIMIT_FSIZE: {Cur: 16 << 20, Max: 16 << 20}} {
		if err := syscall.Setrlimit(resource, &limit); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Scratch"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Scratch", Kind: storage.LibrarySourceKindFilesystem, Locator: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("scratch archive image")
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	member, err := writer.Create("page.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "photos.zip")
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(archive.Bytes())
	memberDigest := sha256.Sum256(payload)
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "photos.zip", SHA256: hex.EncodeToString(digest[:]), Size: int64(archive.Len()), ModifiedAt: now, ObservedAt: now,
		ArchiveMembers: []storage.ObservedArchiveMember{{RelativePath: "page.jpg", SHA256: hex.EncodeToString(memberDigest[:]), Size: int64(len(payload))}}}}); err != nil {
		t.Fatal(err)
	}
	page, err := database.ListCatalogImages(ctx, library.ID, time.Time{}, "", 20)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("archive fixture images=%+v err=%v", page.Items, err)
	}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{ImageGalleries: database,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "reader", Roles: []string{"user"}}}}).Routes()
	url := "/api/v1/libraries/" + library.ID + "/images/" + page.Items[0].ID + "/original"
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	fmt.Println("requesting substituted FIFO archive")
	response := httptest.NewRecorder()
	requestContext, cancelRequest := context.WithCancel(ctx)
	defer cancelRequest()
	timer := time.AfterFunc(250*time.Millisecond, cancelRequest)
	defer timer.Stop()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, url, nil).WithContext(requestContext))
	if response.Code != http.StatusNotFound {
		t.Fatalf("FIFO response=%d %s", response.Code, response.Body.String())
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, url, nil)
	request.Header.Set("Range", "bytes=0-6")
	response = httptest.NewRecorder()
	routes.ServeHTTP(response, request)
	if response.Code != http.StatusPartialContent || response.Body.String() != string(payload[:7]) {
		t.Fatalf("subsequent regular archive Range response=%d %q", response.Code, response.Body.String())
	}
}
