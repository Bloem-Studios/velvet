package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// An administrator reads, corrects, and resets a presentation's projection;
// a stale request is refused and other users are forbidden.
func TestPresentationProjectionCorrectionRoutes(t *testing.T) {
	ctx := context.Background()
	database := openVRRouteDatabase(t)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Projection routes"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "scenes", Kind: storage.LibrarySourceKindFilesystem, Locator: "/media/scenes", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "scene_vr180.mp4", SHA256: strings.Repeat("d", 64), Size: 10, ModifiedAt: now,
		ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	work, err := database.ClaimPendingInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteInspection(ctx, storage.InspectionResult{BlobID: work.BlobID, Container: "mp4",
		VideoCodec: "hevc", Width: 3840, Height: 2160, DurationMS: 60_000}); err != nil {
		t.Fatal(err)
	}
	scenes, err := database.ListScenes(ctx, library.ID)
	if err != nil || len(scenes) != 1 {
		t.Fatalf("scenes = %#v %v", scenes, err)
	}
	graph, err := database.GetCanonicalSceneGraph(ctx, scenes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/libraries/" + library.ID + "/presentations/" +
		graph.Editions[0].Presentations[0].Presentation.ID + "/projection"
	admin := vrRoutes(t, database, "admin")
	user := vrRoutes(t, database, "user")
	type projection struct {
		Kind, Projection, StereoLayout, Revision string
		Evidence                                 *struct{ Origin, Value, ReviewStatus string }
	}
	type apiError struct{ Error struct{ Code string } }
	var read projection
	serveVRRequest(t, admin, http.MethodGet, path, "", http.StatusOK, &read)
	if read.Kind != "vr" || read.Evidence == nil || read.Evidence.Origin != "filename" || read.Revision == "" {
		t.Fatalf("read = %#v", read)
	}
	seen := `"expectedRevision":"` + read.Revision + `"`
	serveVRRequest(t, user, http.MethodGet, path, "", http.StatusForbidden, nil)
	serveVRRequest(t, user, http.MethodPut, path,
		`{"kind":"flat","projection":"rectilinear","stereoLayout":"mono",`+seen+`}`, http.StatusForbidden, nil)
	serveVRRequest(t, admin, http.MethodPut, path,
		`{"kind":"flat","projection":"equirectangular_180","stereoLayout":"mono",`+seen+`}`,
		http.StatusBadRequest, nil)
	serveVRRequest(t, admin, http.MethodPut, path, `{"kind":"flat","projection":"rectilinear","stereoLayout":"mono"}`,
		http.StatusBadRequest, nil)
	var set projection
	serveVRRequest(t, admin, http.MethodPut, path,
		`{"kind":"flat","projection":"rectilinear","stereoLayout":"mono",`+seen+`}`, http.StatusOK, &set)
	if set.Kind != "flat" || set.Evidence == nil || set.Evidence.Origin != "manual" ||
		set.Evidence.ReviewStatus != "accepted" || set.Revision == "" || set.Revision == read.Revision {
		t.Fatalf("set = %#v", set)
	}
	var stale apiError
	serveVRRequest(t, admin, http.MethodPut, path,
		`{"kind":"vr","projection":"equirectangular_180","stereoLayout":"mono",`+seen+`}`,
		http.StatusConflict, &stale)
	if stale.Error.Code != "projection_evidence_changed" {
		t.Fatalf("stale set = %#v", stale)
	}
	serveVRRequest(t, admin, http.MethodDelete, path, `{`+seen+`}`, http.StatusConflict, nil)
	var reset projection
	serveVRRequest(t, admin, http.MethodDelete, path, `{"expectedRevision":"`+set.Revision+`"}`, http.StatusOK, &reset)
	if reset.Kind != "vr" || reset.Evidence == nil || reset.Evidence.Origin != "filename" ||
		reset.Evidence.ReviewStatus != "pending" {
		t.Fatalf("reset = %#v", reset)
	}
	// A reset needs an available file to detect from: a scan that no longer
	// finds the file marks it unavailable.
	job, _, err := database.StartSourceScanJob(ctx, library.ID, source.ID)
	if err != nil || database.MarkScanJobRunning(ctx, job.ID) != nil {
		t.Fatalf("start scan: %v", err)
	}
	if _, err := database.CompleteScanJob(ctx, job.ID, library.ID, []string{source.ID},
		storage.ScanCounters{}); err != nil {
		t.Fatal(err)
	}
	serveVRRequest(t, admin, http.MethodGet, path, "", http.StatusOK, &reset)
	var offline apiError
	serveVRRequest(t, admin, http.MethodDelete, path, `{"expectedRevision":"`+reset.Revision+`"}`,
		http.StatusConflict, &offline)
	if offline.Error.Code != "presentation_offline" {
		t.Fatalf("offline reset = %#v", offline)
	}
	serveVRRequest(t, admin, http.MethodGet, "/api/v1/libraries/"+library.ID+
		"/presentations/00000000-0000-4000-8000-000000000000/projection", "", http.StatusNotFound, nil)
}
