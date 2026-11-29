package httpapi_test

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/localmetadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Importing local metadata for a scene whose
// source was saved with a relative locator reads nothing, even with the
// working directory holding a matching NFO, and answers 409.
func TestLocalMetadataNeverReadsAnUnresolvedSource(t *testing.T) {
	ctx := context.Background()
	dsn := storagetest.DSN(t)
	db, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	library, err := db.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Legacy"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := db.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Legacy", Kind: storage.LibrarySourceKindFilesystem, Locator: "/placeholder/legacy", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := db.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "scene.mp4", SHA256: strings.Repeat("e", 64), Size: 42, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	locations, _ := db.ListFileLocations(ctx, library.ID)
	graph, err := db.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "Legacy scene", Editions: []storage.CreateEditionParams{{Name: "Original",
			Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
				StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{{BlobID: locations[0].BlobID, Label: "Original",
					Container: "mp4", VideoCodec: "h264", AudioCodec: "aac", Width: 640, Height: 360,
					Bitrate: 1_000_000, DurationMS: 60_000}}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err := raw.ExecContext(ctx, `UPDATE library_sources SET locator = 'legacy/media' WHERE id = $1`, source.ID); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "legacy", "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "legacy", "media", "scene.nfo"),
		[]byte(`<movie><title>Unrelated</title></movie>`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	parser := &localNFOParser{enabled: true}
	service := localmetadata.New(db, parser, nil, t.TempDir())
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "nfo-admin", Roles: []string{"admin"}}}, Audit: db, Scenes: db,
		LocalMetadata: service})
	answer := performJSONRequest(t, handler.Routes(), http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/scenes/"+graph.Scene.ID+"/local-metadata", map[string]any{}, http.StatusConflict)
	if answer["error"].(map[string]any)["code"] != "source_locator_unresolved" {
		t.Fatalf("answer %#v; want source_locator_unresolved", answer)
	}
	if parser.sawXML {
		t.Fatal("an NFO from the working directory was read")
	}
}
