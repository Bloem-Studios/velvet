package httpapi_test

import (
	"context"
	"database/sql"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestSceneCardsUseOneRenditionForQualityAndProjection(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("fixture locations: %v, %v", locations, err)
	}
	presentations := []storage.CreatePresentationParams{}
	for _, projection := range []string{"equirectangular_360", "equirectangular_180"} {
		presentations = append(presentations, storage.CreatePresentationParams{
			Kind: "vr" + projection[len(projection)-3:], Projection: projection, FlatViewMode: "viewport", StereoLayout: "side_by_side", EyeOrder: "left_first",
			Renditions: []storage.CreateRenditionParams{{
				BlobID: locations[0].BlobID, Label: projection, Width: 3840, Height: 1920,
			}},
		})
	}
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "Exact resolution and pixel tie",
		Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: presentations}},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, second := graph.Editions[0].Presentations[0], graph.Editions[0].Presentations[1]
	winner := first
	if second.Renditions[0].Rendition.ID < first.Renditions[0].Rendition.ID {
		winner = second
	}
	want := map[string]any{"id": winner.Renditions[0].Rendition.ID, "qualityClass": "4K", "projection": winner.Presentation.Projection}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "scene-card", Roles: []string{"admin"},
		}},
		Libraries: database, Scenes: database, Catalog: catalogread.New(database),
	}).Routes()
	browse := performJSONRequest(t, handler, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/scenes?ids="+graph.Scene.ID, nil, http.StatusOK)
	lookup := performJSONRequest(t, handler, http.MethodGet,
		"/api/v1/scenes/summaries?ids="+graph.Scene.ID, nil, http.StatusOK)
	browseItem := browse["items"].([]any)[0].(map[string]any)
	lookupItem := lookup["items"].([]any)[0].(map[string]any)["scene"].(map[string]any)
	for name, item := range map[string]map[string]any{"browse": browseItem, "lookup": lookupItem} {
		if item["id"] != graph.Scene.ID || !reflect.DeepEqual(item["cardRendition"], want) {
			t.Errorf("%s card rendition = %v, want %v", name, item["cardRendition"], want)
		}
	}
}

func TestSceneSummaryLookupFollowsMergesAcrossListableLibraries(t *testing.T) {
	fixture := newAccountScopeFixture(t)
	ctx := context.Background()
	archive, err := fixture.database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Archive"})
	if err != nil {
		t.Fatal(err)
	}
	archived := createHTTPCatalogScene(t, fixture.database, archive, "Archived scene")
	aliases := []storage.CreateExternalAliasParams{{Namespace: "stashdb", ExternalID: "history-merge"}}
	for _, sceneID := range []string{fixture.sceneIn.ID, fixture.sceneOther.ID} {
		if _, err := fixture.database.UpdateScene(ctx, sceneID, storage.UpdateSceneParams{
			Title: "Current scene", Actor: "operator", Aliases: &aliases,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := fixture.database.SetSceneCatalogEntities(ctx, fixture.sceneIn.ID, storage.CatalogEntityPerformer,
		[]string{fixture.performerIn.ID}); err != nil {
		t.Fatal(err)
	}

	stash := []storage.CreateExternalAliasParams{{Namespace: "stash", ExternalID: "42"}}
	if _, err := fixture.database.UpdateScene(ctx, fixture.sceneIn.ID, storage.UpdateSceneParams{
		Title: "Current scene", Actor: "operator", Aliases: &stash,
	}); err != nil {
		t.Fatal(err)
	}

	routes := fixture.routes()
	path := "/api/v1/scenes/summaries?ids="
	missing := "00000000-0000-4000-8000-000000000000"
	ids := []string{fixture.sceneOther.ID, archived.ID, "42", fixture.sceneOut.ID, missing, fixture.sceneOther.ID}
	page := performJSONRequest(t, routes, http.MethodGet, path+strings.Join(ids, ","), nil, http.StatusOK)
	if got := listedIDs(t, page, "requestedId"); !reflect.DeepEqual(got, ids[:3]) {
		t.Fatalf("summaries must keep each resolved, listable request once: %v", got)
	}
	items := page["items"].([]any)
	survivor := items[0].(map[string]any)["scene"].(map[string]any)
	if survivor["id"] != fixture.sceneIn.ID || survivor["libraryId"] != fixture.listed.ID ||
		survivor["title"] != "Current scene" {
		t.Fatalf("merged request did not return its survivor: %v", survivor)
	}
	if got := survivor["performers"].([]any); len(got) != 1 || got[0].(map[string]any)["name"] != fixture.performerIn.Name {
		t.Fatalf("survivor returned stale performer data: %v", got)
	}
	if other := items[1].(map[string]any)["scene"].(map[string]any); other["libraryId"] != archive.ID {
		t.Fatalf("scene from a second listable library had the wrong scope: %v", other)
	}
	if legacy := items[2].(map[string]any)["scene"].(map[string]any); legacy["id"] != fixture.sceneIn.ID {
		t.Fatalf("legacy Stash history returned the wrong scene: %v", legacy)
	}
	for _, invalid := range []string{"", "bad.id", strings.Repeat("id,", 50) + "id"} {
		performJSONRequest(t, routes, http.MethodGet, path+invalid, nil, http.StatusBadRequest)
	}
}

func TestSceneSummaryLookupUsesLatestSceneAndPerformerIdentities(t *testing.T) {
	fixture := newAccountScopeFixture(t)
	ctx := context.Background()
	first, middle := fixture.sceneIn, fixture.sceneOther
	last := createHTTPCatalogScene(t, fixture.database, fixture.listed, "Final scene")
	link := func(scene storage.Scene, externalID string) {
		t.Helper()
		aliases := []storage.CreateExternalAliasParams{{Namespace: "stashdb", ExternalID: externalID}}
		if _, err := fixture.database.UpdateScene(ctx, scene.ID, storage.UpdateSceneParams{
			Title: scene.Title, Actor: "operator", Aliases: &aliases,
		}); err != nil {
			t.Fatal(err)
		}
	}

	routes := fixture.routes()
	path := "/api/v1/scenes/summaries?ids=" + strings.Join([]string{first.ID, middle.ID, last.ID}, ",")
	expectCurrent := func(sceneIDs []string, performerID string) {
		t.Helper()
		page := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)
		items := page["items"].([]any)
		if len(items) != len(sceneIDs) {
			t.Fatalf("expected one summary per requested ID: %v", items)
		}
		for i, raw := range items {
			scene := raw.(map[string]any)["scene"].(map[string]any)
			if scene["id"] != sceneIDs[i] {
				t.Fatalf("summary %d returned scene %v, want %s", i, scene["id"], sceneIDs[i])
			}
			performers := scene["performers"].([]any)
			if i == 0 && (len(performers) != 1 || performers[0].(map[string]any)["id"] != performerID) {
				t.Fatalf("summary returned stale performer identity: %v, want %s", performers, performerID)
			}
		}
	}

	source := fixture.performerIn
	destination := fixture.entity(fixture.listed, storage.CatalogEntityPerformer, "Surviving performer")
	if err := fixture.database.SetSceneCatalogEntities(ctx, first.ID, storage.CatalogEntityPerformer,
		[]string{source.ID}); err != nil {
		t.Fatal(err)
	}
	link(middle, "first-combine")
	link(first, "first-combine")
	expectCurrent([]string{middle.ID, middle.ID, last.ID}, source.ID)

	link(last, "second-combine")
	link(middle, "second-combine")
	combined := []string{last.ID, last.ID, last.ID}
	expectCurrent(combined, source.ID)

	if _, err := fixture.database.MergeCatalogEntities(ctx, destination.ID, source.ID, "duplicates"); err != nil {
		t.Fatal(err)
	}
	expectCurrent(combined, destination.ID)
	if _, err := fixture.database.UnmergeCatalogEntity(ctx, destination.ID); err != nil {
		t.Fatal(err)
	}
	expectCurrent(combined, source.ID)
}

func TestSceneSummaryLookupFollowsAndReReadsSceneRedirects(t *testing.T) {
	ctx := context.Background()
	database, dsn := storagetest.OpenDSN(t)
	library, first := seedHTTPCatalogFixture(t, database)
	middle := createHTTPCatalogScene(t, database, library, "Middle scene")
	last := createHTTPCatalogScene(t, database, library, "Final scene")
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()

	// The combine writer flattens redirects. Seed a stored chain to exercise
	// both hops in the reader, then restore the middle scene's original identity.
	if _, err := raw.ExecContext(ctx, `INSERT INTO scene_identity_merges
		(source_scene_id,canonical_scene_id,namespace,external_id,merged_at)
		VALUES ($1,$2,'stashdb','first','2026-11-21T00:00:00Z'),
		       ($2,$3,'stashdb','second','2026-11-21T00:00:00Z')`, first.ID, middle.ID, last.ID); err != nil {
		t.Fatal(err)
	}

	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Catalog: catalogread.New(database), Libraries: database, AccountScope: database,
		Identity: identityResolverStub{principal: alicePrincipal},
	}).Routes()
	expectSurvivor := func(wantID string) {
		t.Helper()
		page := performJSONRequest(t, routes, http.MethodGet,
			"/api/v1/scenes/summaries?ids="+first.ID, nil, http.StatusOK)
		items := page["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["scene"].(map[string]any)["id"] != wantID {
			t.Fatalf("scene %s resolved to %v, want %s", first.ID, items, wantID)
		}
	}
	expectSurvivor(last.ID)

	if _, err := raw.ExecContext(ctx, `DELETE FROM scene_identity_merges WHERE source_scene_id=$1`, middle.ID); err != nil {
		t.Fatal(err)
	}
	expectSurvivor(middle.ID)
}
