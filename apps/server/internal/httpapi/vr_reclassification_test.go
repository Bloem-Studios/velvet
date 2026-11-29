package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// openVRRouteDatabase opens a database of the test's own.
func openVRRouteDatabase(t *testing.T) *storage.Database {
	t.Helper()
	return storagetest.Open(t)
}

func vrRoutes(t *testing.T, database *storage.Database, roles ...string) http.Handler {
	t.Helper()
	jobs, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jobs.Close() })
	return httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "vr-operator", Roles: roles}},
		Audit: database, Jobs: jobs, JobRecords: database, Libraries: database, LibrarySources: database,
	}).Routes()
}

func serveVRRequest(t *testing.T, routes http.Handler, method, target, body string, want int, into any) {
	t.Helper()
	var request *http.Request
	if body == "" {
		request = httptest.NewRequest(method, target, nil)
	} else {
		request = httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s %s = %d, want %d: %s", method, target, response.Code, want, response.Body.String())
	}
	if into != nil {
		if err := json.Unmarshal(response.Body.Bytes(), into); err != nil {
			t.Fatalf("decode %s: %v", target, err)
		}
	}
}

type vrOperationBody struct {
	Created bool
	Run     struct{ ID, Mode, Status string }
}

func awaitVRJob(t *testing.T, database *storage.Database, libraryID, jobID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		job, err := database.GetJob(context.Background(), libraryID, jobID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status == storage.JobSucceeded {
			return
		}
		if job.Status == storage.JobFailed || job.Status == storage.JobCancelled || time.Now().After(deadline) {
			t.Fatalf("vr reclassification = %s %#v", job.Status, job.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestVRLibrarySettingAndReclassificationRoutes(t *testing.T) {
	ctx := context.Background()
	database := openVRRouteDatabase(t)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "VR routes"})
	if err != nil {
		t.Fatal(err)
	}
	admin := vrRoutes(t, database, "admin")
	user := vrRoutes(t, database, "user")

	// The VR library setting is part of the source admin read and write.
	var source struct {
		ID        string
		VRLibrary *bool `json:"vrLibrary"`
	}
	serveVRRequest(t, admin, http.MethodPost, "/api/v1/libraries/"+library.ID+"/sources",
		`{"name":"scenes","kind":"filesystem","locator":"/media/vr/scenes","enabled":true}`, http.StatusCreated, &source)
	if source.VRLibrary == nil || *source.VRLibrary {
		t.Fatalf("a new source must report vrLibrary false: %#v", source)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "something-sweet-8K.mp4", SHA256: strings.Repeat("c", 64), Size: 10, ModifiedAt: now,
		ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	work, err := database.ClaimPendingInspection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteInspection(ctx, storage.InspectionResult{BlobID: work.BlobID, Container: "mp4",
		VideoCodec: "hevc", Width: 7680, Height: 3840, DurationMS: 60_000}); err != nil {
		t.Fatal(err)
	}
	serveVRRequest(t, admin, http.MethodPatch, "/api/v1/library-sources/"+source.ID, `{"vrLibrary":true}`,
		http.StatusOK, &source)
	if source.VRLibrary == nil || !*source.VRLibrary {
		t.Fatalf("PATCH did not turn the VR library on: %#v", source)
	}
	serveVRRequest(t, admin, http.MethodGet, "/api/v1/libraries/"+library.ID+"/sources/"+source.ID, "",
		http.StatusOK, &source)
	if source.VRLibrary == nil || !*source.VRLibrary {
		t.Fatalf("GET lost the VR library setting: %#v", source)
	}
	serveVRRequest(t, admin, http.MethodPatch, "/api/v1/library-sources/"+source.ID, `{"vrLibrary":"yes"}`,
		http.StatusBadRequest, nil)

	base := "/api/v1/libraries/" + library.ID + "/vr-reclassifications"
	// Administrators only.
	serveVRRequest(t, user, http.MethodGet, base, "", http.StatusForbidden, nil)
	serveVRRequest(t, user, http.MethodPost, base, `{"mode":"dry_run"}`, http.StatusForbidden, nil)
	serveVRRequest(t, user, http.MethodPatch, "/api/v1/library-sources/"+source.ID, `{"vrLibrary":false}`,
		http.StatusForbidden, nil)

	// Report first: an apply needs a succeeded dry run.
	serveVRRequest(t, admin, http.MethodPost, base, `{"mode":"apply"}`, http.StatusConflict, nil)
	serveVRRequest(t, admin, http.MethodPost, base, `{"mode":"everything"}`, http.StatusBadRequest, nil)
	var status struct {
		DryRun, Apply *struct{ ID string }
	}
	serveVRRequest(t, admin, http.MethodGet, base, "", http.StatusOK, &status)
	if status.DryRun != nil || status.Apply != nil {
		t.Fatalf("status before any run = %#v", status)
	}
	var dryRun vrOperationBody
	serveVRRequest(t, admin, http.MethodPost, base, `{"mode":"dry_run"}`, http.StatusAccepted, &dryRun)
	if !dryRun.Created || dryRun.Run.Mode != "dry_run" || dryRun.Run.ID == "" {
		t.Fatalf("dry run = %#v", dryRun)
	}
	awaitVRJob(t, database, library.ID, dryRun.Run.ID)
	var report struct {
		Run struct {
			Mode, Status string
			DryRunID     *string `json:"dryRunId"`
			Result       *struct {
				Changed int64
				ByRule  []struct {
					Name  string
					Count int64
				}
			}
		}
		Samples []struct {
			RelativePath, Rule string
			To                 struct{ Kind, Projection, StereoLayout string }
		}
	}
	serveVRRequest(t, admin, http.MethodGet, base+"/"+dryRun.Run.ID, "", http.StatusOK, &report)
	if report.Run.Mode != "dry_run" || report.Run.Status != "succeeded" || report.Run.DryRunID != nil ||
		report.Run.Result == nil || report.Run.Result.Changed != 1 || len(report.Run.Result.ByRule) != 1 ||
		report.Run.Result.ByRule[0].Name != "library" || len(report.Samples) != 1 ||
		report.Samples[0].RelativePath != "something-sweet-8K.mp4" || report.Samples[0].To.StereoLayout != "side_by_side" {
		t.Fatalf("dry run report = %#v", report)
	}
	serveVRRequest(t, user, http.MethodGet, base+"/"+dryRun.Run.ID, "", http.StatusForbidden, nil)

	// The full proposal list pages, and exports as CSV.
	var page struct {
		Items []struct {
			RelativePath, Rule string
			From               struct{ Origin string }
		}
		NextCursor *string
	}
	serveVRRequest(t, admin, http.MethodGet, base+"/"+dryRun.Run.ID+"/proposals?rule=library&limit=10", "",
		http.StatusOK, &page)
	if len(page.Items) != 1 || page.NextCursor != nil || page.Items[0].From.Origin != "technical_default" {
		t.Fatalf("proposal page = %#v", page)
	}
	serveVRRequest(t, admin, http.MethodGet, base+"/"+dryRun.Run.ID+"/proposals?limit=0", "", http.StatusBadRequest, nil)
	csvResponse := httptest.NewRecorder()
	admin.ServeHTTP(csvResponse, httptest.NewRequest(http.MethodGet, base+"/"+dryRun.Run.ID+"/proposals.csv", nil))
	if csvResponse.Code != http.StatusOK || !strings.HasPrefix(csvResponse.Header().Get("Content-Type"), "text/csv") ||
		strings.Count(csvResponse.Body.String(), "\n") != 2 ||
		!strings.Contains(csvResponse.Body.String(), "something-sweet-8K.mp4,library,flat") {
		t.Fatalf("proposal export = %d %q", csvResponse.Code, csvResponse.Body.String())
	}
	serveVRRequest(t, user, http.MethodGet, base+"/"+dryRun.Run.ID+"/proposals", "", http.StatusForbidden, nil)

	// A run is also an operational job: the jobs routes list and open it.
	var listed struct{ Items []struct{ ID, Type string } }
	serveVRRequest(t, admin, http.MethodGet, "/api/v1/libraries/"+library.ID+"/jobs?type=vr_reclassification", "",
		http.StatusOK, &listed)
	if len(listed.Items) != 1 || listed.Items[0].ID != dryRun.Run.ID || listed.Items[0].Type != "vr_reclassification" {
		t.Fatalf("the jobs list does not show the run: %#v", listed)
	}
	serveVRRequest(t, admin, http.MethodGet, "/api/v1/libraries/"+library.ID+"/jobs/"+dryRun.Run.ID, "",
		http.StatusOK, nil)

	var apply vrOperationBody
	serveVRRequest(t, admin, http.MethodPost, base, `{"mode":"apply","dryRunId":"`+dryRun.Run.ID+`"}`,
		http.StatusAccepted, &apply)
	awaitVRJob(t, database, library.ID, apply.Run.ID)
	serveVRRequest(t, admin, http.MethodGet, base, "", http.StatusOK, &status)
	if status.DryRun == nil || status.DryRun.ID != dryRun.Run.ID || status.Apply == nil || status.Apply.ID != apply.Run.ID {
		t.Fatalf("status after apply = %#v", status)
	}
	// Cancelling a finished run leaves it as it is.
	var cancelled struct{ Status string }
	serveVRRequest(t, admin, http.MethodDelete, base+"/"+apply.Run.ID, "", http.StatusAccepted, &cancelled)
	if cancelled.Status != "succeeded" {
		t.Fatalf("cancelling a finished run = %#v", cancelled)
	}
	serveVRRequest(t, admin, http.MethodGet, base+"/"+strings.Repeat("0", 8)+"-0000-4000-8000-000000000000", "",
		http.StatusNotFound, nil)
}
