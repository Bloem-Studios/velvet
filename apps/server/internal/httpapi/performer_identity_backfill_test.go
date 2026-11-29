package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The performer identity backfill is a maintenance operation run with velvet-performer-identity
// while Core is stopped: its route refuses a dry run and an apply alike, pointing
// at the runbook, and still answers a user and a bad request as before.
func TestPerformerIdentityBackfillRoute(t *testing.T) {
	ctx := context.Background()
	database := openVRRouteDatabase(t)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Identity routes"})
	if err != nil {
		t.Fatal(err)
	}
	admin := vrRoutes(t, database, "admin")
	user := vrRoutes(t, database, "user")
	path := "/api/v1/libraries/" + library.ID + "/performer-identity-backfills"
	for _, mode := range []string{"dry_run", "apply"} {
		var refused struct {
			Error struct {
				Code, Message string
			} `json:"error"`
		}
		serveVRRequest(t, admin, http.MethodPost, path, `{"mode":"`+mode+`"}`, http.StatusConflict, &refused)
		if refused.Error.Code != "performer_identity_backfill_maintenance" ||
			!strings.Contains(refused.Error.Message, "docs/operations/performer-identity-backfill.md") {
			t.Fatalf("%s refused with %+v", mode, refused)
		}
	}
	jobs, err := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: library.ID, Type: storage.JobTypePerformerIdentityBackfill, Limit: 10})
	if err != nil || len(jobs) != 0 {
		t.Fatalf("jobs %+v %v; want none started", jobs, err)
	}
	serveVRRequest(t, admin, http.MethodPost, path, `{"mode":"everything"}`, http.StatusBadRequest, nil)
	serveVRRequest(t, user, http.MethodPost, path, `{"mode":"dry_run"}`, http.StatusForbidden, nil)
}

// An administrator reads a run's recorded actions in order, a page at a time; a user cannot, and
// another job is not found.
func TestPerformerIdentityBackfillActionsRoute(t *testing.T) {
	ctx := context.Background()
	database := openVRRouteDatabase(t)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Identity actions"})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ namespace, id, name string }{
		{"stashdb", "s-1", "Ola One"}, {"theporndb", "t-1", "Ola One"}, {"stashdb", "s-2", "Pia Two"}, {"theporndb", "t-2", "Pia Two"},
	} {
		if _, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
			Kind: storage.CatalogEntityPerformer, Name: item.name,
			Aliases: []storage.CreateCatalogEntityAliasParams{{Namespace: item.namespace, ExternalID: item.id}}}); err != nil {
			t.Fatal(err)
		}
	}
	job, _, err := database.CreateJob(ctx, storage.CreateJobParams{LibraryID: library.ID, Type: storage.JobTypePerformerIdentityBackfill,
		IdempotencyKey: "actions", MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.PerformerIdentityBackfillDryRun(ctx, job.ID, library.ID, 50, nil); err != nil {
		t.Fatal(err)
	}
	admin, user := vrRoutes(t, database, "admin"), vrRoutes(t, database, "user")
	path := "/api/v1/libraries/" + library.ID + "/performer-identity-backfills/" + job.ID + "/actions"
	var page struct {
		Items []struct {
			Seq    int64  `json:"seq"`
			Action string `json:"action"`
		} `json:"items"`
		HasMore   bool  `json:"hasMore"`
		NextAfter int64 `json:"nextAfter"`
	}
	serveVRRequest(t, admin, http.MethodGet, path+"?limit=1", "", http.StatusOK, &page)
	if len(page.Items) != 1 || !page.HasMore || page.Items[0].Seq != 1 || !strings.HasPrefix(page.Items[0].Action, "propose ") {
		t.Fatalf("first page %+v", page)
	}
	serveVRRequest(t, admin, http.MethodGet, path+"?after=1", "", http.StatusOK, &page)
	if len(page.Items) != 1 || page.HasMore || page.Items[0].Seq != 2 {
		t.Fatalf("second page %+v", page)
	}
	serveVRRequest(t, user, http.MethodGet, path, "", http.StatusForbidden, nil)
	serveVRRequest(t, admin, http.MethodGet, "/api/v1/libraries/"+library.ID+"/performer-identity-backfills/00000000-0000-4000-8000-0000000000ff/actions",
		"", http.StatusNotFound, nil)
}
