package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestRelationalCatalogPublicSeamCoversCRUDRelationshipsMarkersAndOwnership(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "catalog-admin", Roles: []string{"admin"},
		}},
		Audit:    database,
		Entities: database,
		Catalog:  catalogread.New(database),
	})
	routes := handler.Routes()

	tag := performJSONRequest(t, routes, http.MethodPost, "/api/v1/libraries/"+library.ID+"/entities", map[string]any{
		"kind": "tag", "name": "Feature", "description": "A navigable tag",
	}, http.StatusCreated)
	performer := performJSONRequest(t, routes, http.MethodPost, "/api/v1/libraries/"+library.ID+"/entities", map[string]any{
		"kind": "performer", "name": "Featured performer",
	}, http.StatusCreated)
	group := performJSONRequest(t, routes, http.MethodPost, "/api/v1/libraries/"+library.ID+"/entities", map[string]any{
		"kind": "group", "name": "Featured group",
	}, http.StatusCreated)
	tagID, performerID, groupID := tag["id"].(string), performer["id"].(string), group["id"].(string)

	performJSONRequest(t, routes, http.MethodPut, "/api/v1/scenes/"+scene.ID+"/relationships/tag",
		map[string]any{"ids": []string{tagID}}, http.StatusNoContent)
	performJSONRequest(t, routes, http.MethodPut, "/api/v1/scenes/"+scene.ID+"/relationships/performer",
		map[string]any{"ids": []string{performerID}}, http.StatusNoContent)
	performerRelationships := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/scenes/"+scene.ID+"/relationships/performer", nil, http.StatusOK)
	if len(performerRelationships["items"].([]any)) != 1 {
		t.Fatalf("scene-to-performer navigation did not round-trip: %#v", performerRelationships)
	}
	performJSONRequest(t, routes, http.MethodPut, "/api/v1/groups/"+groupID+"/scenes",
		map[string]any{"ids": []string{scene.ID}}, http.StatusNoContent)
	groupRelationships := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/scenes/"+scene.ID+"/relationships/group", nil, http.StatusOK)
	if len(groupRelationships["items"].([]any)) != 1 {
		t.Fatalf("scene-to-group navigation did not round-trip: %#v", groupRelationships)
	}
	sceneGraph, err := database.GetCanonicalSceneGraph(context.Background(), scene.ID)
	if err != nil {
		t.Fatalf("read marker edition fixture: %v", err)
	}
	editionID := sceneGraph.Editions[0].Edition.ID
	marker := performJSONRequest(t, routes, http.MethodPost, "/api/v1/scenes/"+scene.ID+"/markers", map[string]any{
		"title": "Highlight", "startMs": 1000, "endMs": 2500, "tagIds": []string{tagID},
		"editionTimings": []map[string]any{{"editionId": editionID, "startMs": 750, "endMs": 2250}},
	}, http.StatusCreated)
	if marker["sceneId"] != scene.ID || len(marker["tags"].([]any)) != 1 ||
		len(marker["editionTimings"].([]any)) != 1 {
		t.Fatalf("marker response lost scene/tag navigation: %#v", marker)
	}
	markerID := marker["id"].(string)
	performJSONRequest(t, routes, http.MethodPost, "/api/v1/scenes/"+scene.ID+"/markers", map[string]any{
		"title": "Duplicate tags", "startMs": 3000, "tagIds": []string{tagID, tagID},
	}, http.StatusBadRequest)
	updatedMarker := performJSONRequest(t, routes, http.MethodPatch,
		"/api/v1/scenes/"+scene.ID+"/markers/"+markerID,
		map[string]any{"title": "Open-ended highlight", "endMs": nil}, http.StatusOK)
	if updatedMarker["title"] != "Open-ended highlight" || updatedMarker["endMs"] != nil {
		t.Fatalf("marker nullable range update did not round-trip: %#v", updatedMarker)
	}

	graph := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/entities/"+tagID, nil, http.StatusOK)
	if graph["sceneCount"] != float64(1) || graph["markerCount"] != float64(1) || len(graph["scenes"].([]any)) != 1 ||
		len(graph["markers"].([]any)) != 1 || graph["externalAliasCount"] != float64(0) {
		t.Fatalf("entity graph lost reverse scene navigation: %#v", graph)
	}
	updated := performJSONRequest(t, routes, http.MethodPatch,
		"/api/v1/libraries/"+library.ID+"/entities/"+performerID,
		map[string]any{"name": "Updated performer"}, http.StatusOK)
	if updated["name"] != "Updated performer" {
		t.Fatalf("entity update did not round-trip: %#v", updated)
	}
	list := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/entities?kind=performer", nil, http.StatusOK)
	if len(list["items"].([]any)) != 1 {
		t.Fatalf("entity browse omitted performer: %#v", list)
	}
	bulkCreated := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/entities/bulk", map[string]any{"items": []any{
			map[string]any{"kind": "studio", "name": "Bulk studio one"},
			map[string]any{"kind": "studio", "name": "Bulk studio two"},
		}}, http.StatusCreated)
	bulkItems := bulkCreated["items"].([]any)
	bulkOneID, bulkTwoID := bulkItems[0].(map[string]any)["id"].(string), bulkItems[1].(map[string]any)["id"].(string)
	firstPage := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/entities?kind=studio&limit=1", nil, http.StatusOK)
	nextCursor, ok := firstPage["nextCursor"].(string)
	if !ok || nextCursor == "" {
		t.Fatalf("bounded entity list did not return a cursor: %#v", firstPage)
	}
	secondPage := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/entities?kind=studio&limit=1&cursor="+url.QueryEscape(nextCursor), nil, http.StatusOK)
	if len(secondPage["items"].([]any)) != 1 {
		t.Fatalf("entity cursor did not advance: %#v", secondPage)
	}
	performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/entities?kind=studio&cursor=invalid", nil, http.StatusBadRequest)
	performJSONRequest(t, routes, http.MethodPatch,
		"/api/v1/libraries/"+library.ID+"/entities/bulk", map[string]any{"items": []any{
			map[string]any{"id": bulkOneID, "name": "Updated bulk studio one"},
			map[string]any{"id": bulkTwoID, "name": "Updated bulk studio two"},
		}}, http.StatusOK)
	performJSONRequest(t, routes, http.MethodDelete,
		"/api/v1/libraries/"+library.ID+"/entities/bulk", map[string]any{"ids": []string{bulkOneID, bulkTwoID}},
		http.StatusNoContent)

	bulkMarkers := performJSONRequest(t, routes, http.MethodPost, "/api/v1/scenes/"+scene.ID+"/markers/bulk",
		map[string]any{"items": []any{
			map[string]any{"title": "Bulk marker one", "startMs": 5000, "tagIds": []string{}},
			map[string]any{"title": "Bulk marker two", "startMs": 6000, "tagIds": []string{}},
		}}, http.StatusCreated)
	markerItems := bulkMarkers["items"].([]any)
	markerOneID, markerTwoID := markerItems[0].(map[string]any)["id"].(string), markerItems[1].(map[string]any)["id"].(string)
	performJSONRequest(t, routes, http.MethodPatch, "/api/v1/scenes/"+scene.ID+"/markers/bulk",
		map[string]any{"items": []any{
			map[string]any{"id": markerOneID, "title": "Updated bulk marker one"},
			map[string]any{"id": markerTwoID, "title": "Updated bulk marker two"},
		}}, http.StatusOK)
	performJSONRequest(t, routes, http.MethodDelete, "/api/v1/scenes/"+scene.ID+"/markers/bulk",
		map[string]any{"ids": []string{markerOneID, markerTwoID}}, http.StatusNoContent)
	performJSONRequest(t, routes, http.MethodDelete,
		"/api/v1/libraries/"+library.ID+"/entities/"+tagID, nil, http.StatusConflict)
	performJSONRequest(t, routes, http.MethodDelete,
		"/api/v1/scenes/"+scene.ID+"/markers/"+markerID, nil, http.StatusNoContent)
	performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/00000000-0000-4000-8000-000000000001/entities/"+tagID, nil, http.StatusNotFound)

	readOnly := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Entities: database,
		Catalog:  catalogread.New(database),
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalDeviceToken, Subject: "read-only", Scopes: []string{"catalog:read"},
		}},
	})
	performJSONRequest(t, readOnly.Routes(), http.MethodPost, "/api/v1/libraries/"+library.ID+"/entities",
		map[string]any{"kind": "tag", "name": "Forbidden"}, http.StatusForbidden)

	if err := database.Close(); err != nil {
		t.Fatalf("close catalog storage for failure mapping: %v", err)
	}
	closedStorage := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "catalog-admin", Roles: []string{"admin"},
		}},
		Audit:    acceptingAuditStore{},
		Entities: database,
		Catalog:  catalogread.New(database),
	})
	performJSONRequest(t, closedStorage.Routes(), http.MethodPatch,
		"/api/v1/libraries/"+library.ID+"/entities/"+performerID,
		map[string]any{"name": "Must not look missing"}, http.StatusInternalServerError)
}

func TestEntityDirectoryReflectsCatalogMutationsMadeOutsideHTTPHandlers(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "catalog-admin", Roles: []string{"admin"},
		}},
		Audit:    database,
		Entities: database,
		Catalog:  catalogread.New(database),
	})
	routes := handler.Routes()
	directoryPath := "/api/v1/libraries/" + library.ID + "/entity-directory?kind=tag"
	tag, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityTag, Name: "Assisted tag"})
	if err != nil {
		t.Fatalf("create directory tag: %v", err)
	}
	before := performJSONRequest(t, routes, http.MethodGet, directoryPath, nil, http.StatusOK)
	if items := before["items"].([]any); len(items) != 1 || items[0].(map[string]any)["sceneCount"] != float64(0) {
		t.Fatalf("directory fixture drifted: %#v", before)
	}

	preview, err := database.CreateAssistedPreview(ctx, storage.CreateAssistedPreviewParams{
		LibraryID: library.ID, Type: "auto_tag", Parser: "velvet-path-match",
		ParserVersion: "1.0.0", ScopeJSON: json.RawMessage(`{"dryRun":true}`),
		EvidenceDigest: strings.Repeat("c", 64),
		Counts:         storage.AssistedPreviewCounts{Scenes: 1, Proposals: 1, Relations: 1},
		Proposals: []storage.AssistedProposal{{SceneID: scene.ID, Kind: "relationship",
			TargetEntityID: tag.ID, TargetKind: "tag", TargetName: tag.Name,
			ValueJSON: json.RawMessage("null"), Confidence: 0.9,
			Evidence: storage.AssistedProposalEvidence{Origin: "auto_tag", Version: "1.0.0",
				InputDigest: strings.Repeat("d", 64), Filename: "scene.mp4", MatchedValue: tag.Name}}},
	})
	if err != nil {
		t.Fatalf("create assisted preview: %v", err)
	}
	job, _, err := database.CreateJob(ctx, storage.CreateJobParams{LibraryID: library.ID,
		Type: storage.JobTypeAssistedApply, IdempotencyKey: "directory-staleness",
		MaxAttempts: 2, ProgressTotal: 1, ProgressUnit: "preview",
		RequestJSON: json.RawMessage(`{"previewId":"fixture","actor":"operator"}`)})
	if err != nil {
		t.Fatalf("create assisted apply job: %v", err)
	}
	if _, err := database.ClaimJob(ctx, job.ID, "directory-test", time.Minute); err != nil {
		t.Fatalf("claim assisted apply job: %v", err)
	}
	if _, err := database.ApplyAssistedPreview(ctx, job.ID, preview.ID, "operator"); err != nil {
		t.Fatalf("apply assisted preview: %v", err)
	}
	afterApply := performJSONRequest(t, routes, http.MethodGet, directoryPath, nil, http.StatusOK)
	if items := afterApply["items"].([]any); len(items) != 1 || items[0].(map[string]any)["sceneCount"] != float64(1) {
		t.Fatalf("directory served a stale entry after assisted apply: %#v", afterApply)
	}

	renamed := "Renamed outside HTTP"
	if _, err := database.UpdateCatalogEntity(ctx, tag.ID, storage.UpdateCatalogEntityParams{Name: &renamed}); err != nil {
		t.Fatalf("rename directory tag: %v", err)
	}
	afterRename := performJSONRequest(t, routes, http.MethodGet, directoryPath, nil, http.StatusOK)
	if items := afterRename["items"].([]any); len(items) != 1 || items[0].(map[string]any)["name"] != renamed {
		t.Fatalf("directory served a stale entry after a storage rename: %#v", afterRename)
	}
}

func TestStudioDirectoryFiltersAndCountsScenesByPresentation(t *testing.T) {
	ctx := context.Background()
	database, library, flatScene := createHTTPCatalogFixture(t)
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil {
		t.Fatal(err)
	}
	flat := storage.CreatePresentationParams{Kind: "flat", Projection: "rectilinear", StereoLayout: "mono",
		EyeOrder: "not_applicable", FlatViewMode: "native",
		Renditions: []storage.CreateRenditionParams{{BlobID: locations[0].BlobID, Label: "Flat"}}}
	vr := storage.CreatePresentationParams{Kind: "vr180", Projection: "equirectangular_180", StereoLayout: "side_by_side",
		EyeOrder: "left_first", FlatViewMode: "viewport", HorizontalFOV: 180, VerticalFOV: 180,
		Renditions: []storage.CreateRenditionParams{{BlobID: locations[0].BlobID, Label: "VR"}}}
	createScene := func(title string, presentations ...storage.CreatePresentationParams) storage.Scene {
		t.Helper()
		graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
			LibraryID: library.ID, Title: title,
			Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: presentations}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return graph.Scene
	}
	vrScene := createScene("VR only", vr)
	secondVRScene := createScene("Second VR", vr)
	secondFlatScene := createScene("Second flat", flat)
	thirdFlatScene := createScene("Third flat", flat)
	// Several VR presentations of one scene must still count as one scene.
	mixedScene := createScene("Mixed", flat, vr, vr)
	studios := map[string]string{}
	for _, name := range []string{"Flat studio", "Mixed studio", "VR studio", "Empty studio"} {
		entity, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
			LibraryID: library.ID, Kind: storage.CatalogEntityStudio, Name: name,
		})
		if err != nil {
			t.Fatal(err)
		}
		studios[name] = entity.ID
	}
	for sceneID, ids := range map[string][]string{
		flatScene.ID:       {studios["Flat studio"], studios["Mixed studio"]},
		vrScene.ID:         {studios["VR studio"]},
		secondVRScene.ID:   {studios["VR studio"]},
		secondFlatScene.ID: {studios["Mixed studio"]},
		thirdFlatScene.ID:  {studios["Mixed studio"]},
		mixedScene.ID:      {studios["Mixed studio"]},
	} {
		if err := database.SetSceneCatalogEntities(ctx, sceneID, storage.CatalogEntityStudio, ids); err != nil {
			t.Fatal(err)
		}
	}
	// A VR tag on a flat scene must not qualify its studio for the VR directory.
	tag, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityTag, Name: "Virtual Reality",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SetSceneCatalogEntities(ctx, flatScene.ID, storage.CatalogEntityTag, []string{tag.ID}); err != nil {
		t.Fatal(err)
	}
	// The stored video formats the directory reads follow the presentations once the content
	// category refresh drains.
	if err := database.RefreshContentCategoriesNow(ctx); err != nil {
		t.Fatal(err)
	}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "directory-reader", Roles: []string{"user"},
		}},
		Audit: database, Entities: database, Scenes: database, Catalog: catalogread.New(database),
	})
	routes := handler.Routes()
	path := "/api/v1/libraries/" + library.ID + "/entity-directory?kind=studio"
	for _, tc := range []struct {
		query  string
		counts map[string]float64
	}{
		{"", map[string]float64{"Empty studio": 0, "Flat studio": 1, "Mixed studio": 4, "VR studio": 2}},
		{"&video=vr", map[string]float64{"Mixed studio": 1, "VR studio": 2}},
		{"&video=flat", map[string]float64{"Flat studio": 1, "Mixed studio": 4}},
		{"&video=vr", map[string]float64{"Mixed studio": 1, "VR studio": 2}},
		{"", map[string]float64{"Empty studio": 0, "Flat studio": 1, "Mixed studio": 4, "VR studio": 2}},
	} {
		response := performJSONRequest(t, routes, http.MethodGet, path+tc.query, nil, http.StatusOK)
		items := response["items"].([]any)
		if len(items) != len(tc.counts) || response["total"] != float64(len(tc.counts)) {
			t.Fatalf("directory %q = %#v, want counts %#v", tc.query, response, tc.counts)
		}
		for _, item := range items {
			entity := item.(map[string]any)
			want, ok := tc.counts[entity["name"].(string)]
			if !ok || entity["sceneCount"] != want {
				t.Fatalf("directory %q entity = %#v, want counts %#v", tc.query, entity, tc.counts)
			}
		}
	}
	response := performJSONRequest(t, routes, http.MethodGet, path+"&video=vr&sort=sceneCount&direction=desc", nil, http.StatusOK)
	if first := response["items"].([]any)[0].(map[string]any); first["name"] != "VR studio" {
		t.Fatalf("scene-count sort = %#v", response)
	}
	performJSONRequest(t, routes, http.MethodGet, path+"&video=unknown", nil, http.StatusBadRequest)
}

func TestCatalogEntityShareLinksResolveLibraryAndMergedIdentity(t *testing.T) {
	database, first, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	second, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Second catalog"})
	if err != nil {
		t.Fatal(err)
	}
	reader := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "share-reader", Roles: []string{"user"}}},
		Audit:    database, Entities: database, Catalog: catalogread.New(database),
	}).Routes()
	for _, kind := range []storage.CatalogEntityKind{storage.CatalogEntityStudio, storage.CatalogEntityPerformer} {
		t.Run(string(kind), func(t *testing.T) {
			entity, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: second.ID, Kind: kind, Name: "Shared profile"})
			if err != nil {
				t.Fatal(err)
			}
			graph := performJSONRequest(t, reader, http.MethodGet, "/api/v1/entities/"+entity.ID, nil, http.StatusOK)
			identity := graph["entity"].(map[string]any)
			if identity["id"] != entity.ID || identity["libraryId"] != second.ID {
				t.Fatalf("share lookup lost owning library: %#v", identity)
			}
			performJSONRequest(t, reader, http.MethodGet, "/api/v1/libraries/"+first.ID+"/entities/"+entity.ID, nil, http.StatusNotFound)
			source, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: second.ID, Kind: kind, Name: "Old profile"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := database.MergeCatalogEntities(ctx, entity.ID, source.ID, "duplicate profile"); err != nil {
				t.Fatal(err)
			}
			merged := performJSONRequest(t, reader, http.MethodGet, "/api/v1/entities/"+source.ID, nil, http.StatusOK)
			if merged["entity"].(map[string]any)["id"] != entity.ID {
				t.Fatalf("old shared link did not follow merge: %#v", merged)
			}
		})
	}
	performJSONRequest(t, reader, http.MethodGet, "/api/v1/entities/00000000-0000-4000-8000-000000000000", nil, http.StatusNotFound)
	for _, denied := range []struct {
		name      string
		principal httpapi.Principal
		status    int
	}{
		{"anonymous", httpapi.Principal{}, http.StatusUnauthorized},
		{"without catalog role", httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "unprivileged"}, http.StatusForbidden},
	} {
		t.Run(denied.name, func(t *testing.T) {
			routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: denied.principal}, Audit: database, Entities: database, Catalog: catalogread.New(database)}).Routes()
			performJSONRequest(t, routes, http.MethodGet, "/api/v1/entities/00000000-0000-4000-8000-000000000000", nil, denied.status)
		})
	}
}

func createHTTPCatalogFixture(t *testing.T) (*storage.Database, storage.Library, storage.Scene) {
	t.Helper()
	database := storagetest.Open(t)
	library, scene := seedHTTPCatalogFixture(t, database)
	return database, library, scene
}

func seedHTTPCatalogFixture(t *testing.T, database *storage.Database) (storage.Library, storage.Scene) {
	t.Helper()
	ctx := context.Background()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "HTTP entity catalog"})
	if err != nil {
		t.Fatalf("create HTTP entity library: %v", err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{
		LibraryID: library.ID, Name: "HTTP source", Kind: storage.LibrarySourceKindFilesystem,
		Locator: t.TempDir(), Enabled: true,
	})
	if err != nil {
		t.Fatalf("create HTTP entity source: %v", err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{
		LibraryID: library.ID, SourceID: source.ID, RelativePath: "scene.mp4", SHA256: strings.Repeat("f", 64),
		Size: 42, ModifiedAt: now, ObservedAt: now,
	}}); err != nil {
		t.Fatalf("create HTTP scene blob: %v", err)
	}
	locations, _ := database.ListFileLocations(ctx, library.ID)
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "HTTP scene", Editions: []storage.CreateEditionParams{{Name: "Original",
			Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
				StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{{BlobID: locations[0].BlobID, Label: "Original",
					Container: "mp4", VideoCodec: "hevc", AudioCodec: "ac3", Width: 1920, Height: 1080,
					Bitrate: 8_000_000, DurationMS: 60_000}},
			}}}},
	})
	if err != nil {
		t.Fatalf("create HTTP scene: %v", err)
	}
	return library, graph.Scene
}

func performJSONRequest(t *testing.T, handler http.Handler, method, target string, body any, want int) map[string]any {
	t.Helper()
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	request := httptest.NewRequest(method, target, bytes.NewReader(encoded))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%s %s: expected %d, got %d: %s", method, target, want, response.Code, response.Body.String())
	}
	result := map[string]any{}
	if response.Body.Len() > 0 && strings.Contains(response.Header().Get("Content-Type"), "json") {
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	}
	return result
}
