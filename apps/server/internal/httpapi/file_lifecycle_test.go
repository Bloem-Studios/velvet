package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/filelifecycle"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestPhysicalFileActionsRequireAdminAndExactConfirmation(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "media", "velvet")
	_ = os.MkdirAll(root, 0o750)
	bytes := []byte("fixture")
	_ = os.WriteFile(filepath.Join(root, "one.mp4"), bytes, 0o640)
	modified := time.Now().UTC().Truncate(time.Second)
	_ = os.Chtimes(filepath.Join(root, "one.mp4"), modified, modified)
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "API"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID, Name: "Managed", Kind: storage.LibrarySourceKindFilesystem, Locator: root, Enabled: true, Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(bytes)
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID, RelativePath: "one.mp4", SHA256: hex.EncodeToString(digest[:]), Size: int64(len(bytes)), ModifiedAt: modified, ObservedAt: modified}}); err != nil {
		t.Fatal(err)
	}
	locations, _ := database.ListFileLocations(ctx, library.ID)
	service, _ := filelifecycle.New(database, filelifecycle.Config{WritableRoots: []string{root}})
	path := "/api/v1/libraries/" + library.ID + "/files/" + locations[0].ID + "/move"
	user := httpapi.NewTestHandler(t, httpapi.Dependencies{
		FileLifecycle: service,
		Audit:         database,
		Identity:      identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user", Roles: []string{"user"}}},
	})
	denied := httptest.NewRecorder()
	deniedRequest := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"confirmation":"MOVE_FILE","targetRelativePath":"two.mp4"}`))
	deniedRequest.Header.Set("Velvet-API-Version", "v1")
	user.Routes().ServeHTTP(denied, deniedRequest)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("user action: %d %s", denied.Code, denied.Body.String())
	}
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{
		FileLifecycle: service,
		Audit:         database,
		Identity:      identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin", Roles: []string{"admin"}}},
	})
	bad := httptest.NewRecorder()
	badRequest := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"confirmation":"YES","targetRelativePath":"two.mp4"}`))
	badRequest.Header.Set("Velvet-API-Version", "v1")
	admin.Routes().ServeHTTP(bad, badRequest)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("weak confirmation: %d %s", bad.Code, bad.Body.String())
	}
	completed := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"confirmation":"MOVE_FILE","targetRelativePath":"two.mp4"}`))
	request.Header.Set("Velvet-API-Version", "v1")
	admin.Routes().ServeHTTP(completed, request)
	if completed.Code != http.StatusOK || !strings.Contains(completed.Body.String(), `"status":"completed"`) {
		t.Fatalf("admin move: %d %s", completed.Code, completed.Body.String())
	}
}
