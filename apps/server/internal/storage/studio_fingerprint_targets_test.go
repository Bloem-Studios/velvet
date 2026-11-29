package storage_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// studioFingerprintLibrary is one studio whose scenes each hold one video
// without a pHash, named by the state its fingerprint work is in.
type studioFingerprintLibrary struct {
	database *storage.Database
	library  storage.Library
	studio   storage.CatalogEntity
	source   storage.LibrarySource
	videos   map[string]*phashTransitionVideo
}

func newStudioFingerprintLibrary(t *testing.T, names ...string) studioFingerprintLibrary {
	t.Helper()
	ctx := context.Background()
	storage.OverridePHashRecipesForTest(t, currentPHashRecipe)
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library := createReconciliationLibrary(t, database, "Studio fingerprints")
	source := createReconciliationSource(t, database, library.ID, "Media", t.TempDir())
	// A video named unavailable is the only file on a source disabled below.
	offline := createReconciliationSource(t, database, library.ID, "Offline", t.TempDir())
	videos := map[string]*phashTransitionVideo{}
	for index, name := range names {
		now := time.Now().UTC()
		sourceID := source.ID
		if name == "unavailable" {
			sourceID = offline.ID
		}
		if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: sourceID,
			RelativePath: name + ".mp4", SHA256: strings.Repeat(string(rune('a'+index)), 64), Size: 100,
			ModifiedAt: now, ObservedAt: now}}); err != nil {
			t.Fatalf("observe %s: %v", name, err)
		}
		work, err := database.ClaimPendingInspection(ctx)
		if err != nil {
			t.Fatalf("claim inspection: %v", err)
		}
		if err := database.CompleteInspection(ctx, storage.InspectionResult{BlobID: work.BlobID, Container: "mp4",
			VideoCodec: "h264", Width: 1280, Height: 720, DurationMS: 60_000}); err != nil {
			t.Fatalf("complete inspection: %v", err)
		}
		videos[name] = &phashTransitionVideo{name: name, blobID: work.BlobID}
	}
	signatures, err := database.ListDedupeSceneSignatures(ctx, library.ID, 20)
	if err != nil || len(signatures) != len(names) {
		t.Fatalf("scene signatures = %#v, %v", signatures, err)
	}
	for _, signature := range signatures {
		for _, video := range videos {
			if signature.Renditions[0].BlobID == video.blobID {
				video.sceneID = signature.SceneID
			}
		}
	}
	renditions := phashTargets(t, database, library.ID)
	for _, video := range videos {
		video.renditionID = renditions[video.blobID]
	}
	studio, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityStudio, Name: "Studio"})
	if err != nil {
		t.Fatalf("create studio: %v", err)
	}
	for _, video := range videos {
		if video.sceneID == "" || video.renditionID == "" {
			t.Fatalf("video %s has no scene or rendition", video.name)
		}
		if err := database.SetSceneCatalogEntities(ctx, video.sceneID, storage.CatalogEntityStudio,
			[]string{studio.ID}); err != nil {
			t.Fatalf("link studio: %v", err)
		}
	}
	if _, unavailable := videos["unavailable"]; unavailable {
		if _, err := database.UpdateLibrarySource(ctx, offline.ID, storage.CreateLibrarySourceParams{
			LibraryID: library.ID, Name: offline.Name, Kind: storage.LibrarySourceKindFilesystem,
			Locator: offline.Locator, Enabled: false}); err != nil {
			t.Fatalf("disable offline source: %v", err)
		}
	}
	return studioFingerprintLibrary{database: database, library: library, studio: studio, source: source, videos: videos}
}

// A forced studio fingerprint requests every video without a pHash whose work
// a person can still move: missing work, background work queued behind the
// backlog, and a retryable failure. Running, finished and
// permanently failed work, and a video with no file to read, are counted and
// left alone.
func TestStudioFingerprintTargetsIncludeQueuedWorkAndCountTheRest(t *testing.T) {
	ctx := context.Background()
	fixture := newStudioFingerprintLibrary(t, "missing", "queued", "running", "ready", "damaged", "exhausted",
		"retryable", "unavailable")
	database, library, videos := fixture.database, fixture.library, fixture.videos

	queued := requestPHash(t, database, library.ID, videos["queued"], currentPHashRecipe)
	running := requestPHash(t, database, library.ID, videos["running"], currentPHashRecipe)
	if _, err := database.ClaimGeneratedAsset(ctx, running.ID, running.JobID); err != nil {
		t.Fatalf("claim running pHash: %v", err)
	}
	// A finished asset whose pHash is not usable still counts as finished.
	ready := requestPHash(t, database, library.ID, videos["ready"], currentPHashRecipe)
	if _, err := database.ClaimGeneratedAsset(ctx, ready.ID, ready.JobID); err != nil {
		t.Fatalf("claim ready pHash: %v", err)
	}
	if _, err := database.CompleteGeneratedAsset(ctx, ready.ID, ready.JobID, ready.ID+".json",
		strings.Repeat("f", 64), 10); err != nil {
		t.Fatalf("complete ready pHash: %v", err)
	}
	failPHash(t, database, requestPHash(t, database, library.ID, videos["damaged"], currentPHashRecipe), "media_damaged")
	failPHash(t, database, requestPHash(t, database, library.ID, videos["exhausted"], currentPHashRecipe),
		"invalid_parameters")
	retryable := requestPHash(t, database, library.ID, videos["retryable"], currentPHashRecipe)
	failPHash(t, database, retryable, "software_generation_failed")
	listed, err := database.ListStudioMissingFingerprintTargets(ctx, library.ID, fixture.studio.ID)
	if err != nil {
		t.Fatalf("list studio targets: %v", err)
	}
	got := map[string]storage.StudioFingerprintTarget{}
	names := []string{}
	for _, target := range listed.Targets {
		name := videoName(videos, target.BlobID)
		got[name] = target
		names = append(names, name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"missing", "queued", "retryable"}) {
		t.Fatalf("studio targets = %v, want missing, queued and retryable", names)
	}
	if target := got["missing"]; target.AssetID != "" || target.State != storage.StudioFingerprintMissing {
		t.Fatalf("missing target = %#v", target)
	}
	if target := got["queued"]; target.AssetID != queued.ID || target.State != storage.StudioFingerprintQueued {
		t.Fatalf("queued target = %#v, want asset %s queued", target, queued.ID)
	}
	if target := got["retryable"]; target.AssetID != retryable.ID || target.State != storage.StudioFingerprintRetryable {
		t.Fatalf("retryable target = %#v, want asset %s retryable", target, retryable.ID)
	}
	if listed.Running != 1 || listed.Ready != 1 || listed.Failed != 2 || listed.Damaged != 1 || listed.Unavailable != 1 {
		t.Fatalf("studio counts = running %d, ready %d, failed %d, damaged %d, unavailable %d; want 1, 1, 2, 1, 1",
			listed.Running, listed.Ready, listed.Failed, listed.Damaged, listed.Unavailable)
	}
}

// A performer's forced fingerprints read the scenes the performer
// is in, each once, however many performers share it; another performer's
// scenes are not theirs.
func TestPerformerFingerprintTargetsReadEachOfTheirScenesOnce(t *testing.T) {
	ctx := context.Background()
	fixture := newStudioFingerprintLibrary(t, "missing", "queued", "shared", "other")
	database, library, videos := fixture.database, fixture.library, fixture.videos
	queued := requestPHash(t, database, library.ID, videos["queued"], currentPHashRecipe)
	performer := func(name string) storage.CatalogEntity {
		entity, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
			Kind: storage.CatalogEntityPerformer, Name: name})
		if err != nil {
			t.Fatalf("create performer: %v", err)
		}
		return entity
	}
	first, second := performer("First"), performer("Second")
	link := func(scene string, performers ...storage.CatalogEntity) {
		ids := make([]string, len(performers))
		for index, entity := range performers {
			ids[index] = entity.ID
		}
		if err := database.SetSceneCatalogEntities(ctx, videos[scene].sceneID, storage.CatalogEntityPerformer,
			ids); err != nil {
			t.Fatalf("link performers to %s: %v", scene, err)
		}
	}
	link("missing", first)
	link("queued", first)
	link("shared", first, second)
	link("other", second)

	listed, err := database.ListEntityMissingFingerprintTargets(ctx, library.ID, first.ID, storage.CatalogEntityPerformer)
	if err != nil {
		t.Fatalf("list performer targets: %v", err)
	}
	names := []string{}
	for _, target := range listed.Targets {
		names = append(names, videoName(videos, target.BlobID))
		if videoName(videos, target.BlobID) == "queued" && (target.AssetID != queued.ID ||
			target.State != storage.StudioFingerprintQueued) {
			t.Fatalf("queued performer target = %#v", target)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"missing", "queued", "shared"}) {
		t.Fatalf("performer targets = %v, want missing, queued and shared once each", names)
	}
	if _, err := database.ListEntityMissingFingerprintTargets(ctx, library.ID, fixture.studio.ID,
		storage.CatalogEntityPerformer); !errors.Is(err, storage.ErrCatalogEntityNotFound) {
		t.Fatalf("a studio was read as a performer: %v", err)
	}

	ids, err := database.ListEntityRefreshEntityIDs(ctx, library.ID, first.ID, storage.CatalogEntityPerformer)
	if err != nil || len(ids) != 4 || ids[0] != first.ID {
		t.Fatalf("performer refresh covers %v, %v; want the performer and their three scenes", ids, err)
	}
	seen := map[string]bool{}
	for _, id := range ids[1:] {
		if seen[id] || id == videos["other"].sceneID {
			t.Fatalf("performer refresh scenes = %v", ids)
		}
		seen[id] = true
	}
}
