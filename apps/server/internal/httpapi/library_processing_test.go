package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// inspectedVideoLibrary opens a catalog whose library holds count
// observed videos, each with a completed 320x180 MP4 inspection.
func inspectedVideoLibrary(t *testing.T, name string, count int) (*storage.Database, storage.Library) {
	t.Helper()
	ctx := context.Background()
	db, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	library, err := db.CreateLibrary(ctx, storage.CreateLibraryParams{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	source, err := db.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Videos", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for index := range count {
		if err := db.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
			RelativePath: fmt.Sprintf("video-%d.mp4", index), SHA256: fmt.Sprintf("%064x", index+1),
			Size: 10, ModifiedAt: time.Now().UTC(), ObservedAt: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
		work, err := db.ClaimPendingInspection(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.CompleteInspection(ctx, storage.InspectionResult{BlobID: work.BlobID, Container: "mp4",
			VideoCodec: "h264", Width: 320, Height: 180, DurationMS: 2000}); err != nil {
			t.Fatal(err)
		}
	}
	return db, library
}

// bindRecipeCover requests the target's scene cover at its recipe and binds it
// as automatic artwork.
func bindRecipeCover(t *testing.T, db *storage.Database, libraryID string, target storage.PresentationAssetRepairTarget, key string) {
	t.Helper()
	ctx := context.Background()
	recipe, err := db.ResolveArtworkRecipe(ctx, libraryID, storage.ArtworkTargetScene, target.SceneID, "cover")
	if err != nil {
		t.Fatal(err)
	}
	cover, _, _, err := db.RequestThumbnail(ctx, libraryID, target.BlobID, key,
		storage.ThumbnailParameters{Width: recipe.Width, Height: recipe.Height, TimestampMS: recipe.TimestampMS, RecipeVersion: recipe.Version})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.BindArtwork(ctx, recipe, cover.ID, "automatic"); err != nil {
		t.Fatal(err)
	}
}

func TestMissingCoversAreListedBeforeOlderScrubberSprites(t *testing.T) {
	ctx := context.Background()
	db, library := inspectedVideoLibrary(t, "Cover order", 2)
	targets, err := db.ListMissingPresentationAssetTargets(ctx, 10)
	if err != nil || len(targets) != 2 {
		t.Fatalf("targets before a cover exists: %#v %v", targets, err)
	}
	older := targets[0]
	bindRecipeCover(t, db, library.ID, older, "older-cover")
	next, err := db.ListMissingPresentationAssetTargets(ctx, 1)
	if err != nil || len(next) != 1 || !next[0].NeedsArtwork || next[0].SceneID == older.SceneID {
		t.Fatalf("missing cover was not listed ahead of the older sprite: %#v %v", next, err)
	}
}

func TestLibraryProcessingCountsCoversBeforeAdmissionThroughFailureAndReady(t *testing.T) {
	ctx := context.Background()
	db, library := inspectedVideoLibrary(t, "Covers", 21)
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Libraries: db,
		Audit:     db,
		Identity:  identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin", Roles: []string{"admin"}}},
	})
	routes := handler.Routes()
	read := func() storage.LibraryProcessingSummary {
		t.Helper()
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/libraries/"+library.ID+"/processing", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("processing: %d %s", response.Code, response.Body.String())
		}
		var result storage.LibraryProcessingSummary
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := read(); result.Thumbnails.Pending != 21 || result.Inspections.Ready != 21 {
		t.Fatalf("unadmitted covers omitted: %#v", result)
	}
	targets, err := db.ListMissingPresentationAssetTargets(ctx, 100)
	if err != nil || len(targets) != 21 {
		t.Fatalf("cover targets: %d %v", len(targets), err)
	}
	for index, target := range targets {
		recipe, err := db.ResolveArtworkRecipe(ctx, library.ID, storage.ArtworkTargetScene, target.SceneID, "cover")
		if err != nil {
			t.Fatal(err)
		}
		asset, job, _, err := db.RequestThumbnail(ctx, library.ID, target.BlobID, fmt.Sprintf("cover-%d", index), storage.ThumbnailParameters{Width: 320, Height: 180})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.BindArtwork(ctx, recipe, asset.ID, "automatic"); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			if result := read(); result.Thumbnails.Pending != 21 {
				t.Fatalf("queued cover: %#v", result)
			}
		}
		if _, err := db.ClaimGeneratedAsset(ctx, asset.ID, job.ID); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			if result := read(); result.Thumbnails.Running != 1 || result.Thumbnails.Pending != 20 {
				t.Fatalf("running cover: %#v", result)
			}
			if _, err := db.CompleteGeneratedAsset(ctx, asset.ID, job.ID, asset.ID+".jpg", strings.Repeat("e", 64), 10); err != nil {
				t.Fatal(err)
			}
			if result := read(); result.Thumbnails.Ready != 1 || result.Thumbnails.Pending != 20 {
				t.Fatalf("ready cover: %#v", result)
			}
			_, job, _, err = db.RegenerateThumbnail(ctx, library.ID, asset.ID, "failure-fixture", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ClaimGeneratedAsset(ctx, asset.ID, job.ID); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.FailGeneratedAsset(ctx, asset.ID, job.ID, "generation_failed", "Thumbnail could not be generated."); err != nil {
			t.Fatal(err)
		}
	}
	result := read()
	if result.Thumbnails.Failed != 21 || result.Thumbnails.Pending != 0 || len(result.Failures) != 20 {
		t.Fatalf("failure totals/details not bounded: %#v", result)
	}
	for _, failure := range result.Failures {
		if failure.Kind != "thumbnail" || failure.Code != "generation_failed" {
			t.Fatalf("wrong failure: %#v", failure)
		}
	}
}

func TestInspectionRetryPreservesFailureWhenRuntimeIsUnavailable(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	library, err := db.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Media"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := db.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID, Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID, RelativePath: "video.mp4", SHA256: strings.Repeat("a", 64), Size: 10, ModifiedAt: time.Now().UTC(), ObservedAt: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	var blobID string
	for range storage.AutomaticInspectionAttemptLimit {
		work, err := db.ClaimPendingInspection(ctx)
		if err != nil {
			t.Fatal(err)
		}
		blobID = work.BlobID
		if err := db.FailInspection(ctx, blobID, "probe_failed", "Media could not be inspected."); err != nil {
			t.Fatal(err)
		}
	}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Libraries:          db,
		Audit:              db,
		Identity:           identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin", Roles: []string{"admin"}}},
		InspectionNotifier: func() { t.Error("unavailable inspector was notified") },
	})
	routes := handler.Routes()
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/libraries/"+library.ID+"/processing/inspections/"+blobID+"/retry", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled runtime retry: %d", response.Code)
	}
	response = httptest.NewRecorder()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/libraries/"+library.ID+"/processing", nil))
	var result storage.LibraryProcessingSummary
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Inspections.Failed != 1 || result.Inspections.Pending != 0 {
		t.Fatalf("disabled runtime erased failure: %#v", result)
	}
}

func TestLibraryProcessingIsAdministrativeForReadsAndRetries(t *testing.T) {
	for _, principal := range []httpapi.Principal{
		{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}},
		{Kind: httpapi.PrincipalDeviceToken, Subject: "device", Scopes: []string{"catalog:read", "catalog:write"}},
	} {
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: principal},
		})
		routes := handler.Routes()
		for _, operation := range []struct{ method, path string }{
			{http.MethodGet, "/api/v1/libraries/library/processing"},
			{http.MethodPost, "/api/v1/libraries/library/processing/inspections/blob/retry"},
		} {
			response := httptest.NewRecorder()
			routes.ServeHTTP(response, httptest.NewRequest(operation.method, operation.path, nil))
			if response.Code != http.StatusForbidden {
				t.Fatalf("%s %s authorized non-admin: %d", operation.method, operation.path, response.Code)
			}
		}
	}
}

func TestRenditionWaitingOnItsSpriteIsNotListedForASeekManifest(t *testing.T) {
	ctx := context.Background()
	db, library := inspectedVideoLibrary(t, "Seek manifest wait", 1)
	targets, err := db.ListMissingPresentationAssetTargets(ctx, 10)
	if err != nil || len(targets) != 1 {
		t.Fatalf("new rendition target: %#v %v", targets, err)
	}
	target := targets[0]
	bindRecipeCover(t, db, library.ID, target, "cover")
	for _, params := range []storage.SeekAssetParameters{
		{Kind: storage.SeekAssetPreview, RenditionID: target.RenditionID, Width: 320, Height: 180, DurationMS: 2000},
		{Kind: storage.SeekAssetSprite, RenditionID: target.RenditionID, Width: 160, Height: 90, IntervalMS: 10_000, Columns: 1, Rows: 1},
	} {
		if _, _, _, err := db.RequestSeekAsset(ctx, library.ID, target.BlobID, "seed-"+string(params.Kind), params); err != nil {
			t.Fatal(err)
		}
	}
	// The pending sprite leaves only the seek manifest missing, and that cannot
	// be requested until the sprite is ready.
	if remaining, err := db.ListMissingPresentationAssetTargets(ctx, 10); err != nil || len(remaining) != 0 {
		t.Fatalf("a rendition waiting on its sprite was listed: %#v %v", remaining, err)
	}
}
