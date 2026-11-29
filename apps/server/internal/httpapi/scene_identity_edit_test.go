package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestSceneIdentityAndGroupEditingRoundTripsThroughPublicAPI(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	group, err := database.CreateCatalogEntity(context.Background(), storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityGroup, Name: "Feature collection",
	})
	if err != nil {
		t.Fatalf("create scene group: %v", err)
	}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "catalog-admin", Roles: []string{"admin"}}},
		Audit:    database,
		Scenes:   database,
		Entities: database,
	})
	routes := handler.Routes()

	updated := performJSONRequest(t, routes, http.MethodPatch, "/api/v1/scenes/"+scene.ID, map[string]any{
		"title": scene.Title,
		"externalAliases": []map[string]string{
			{"namespace": "stash", "externalId": "285349"},
			{"namespace": "tpdb", "externalId": "tickle-my-keys"},
		},
	}, http.StatusOK)
	aliases := updated["externalAliases"].([]any)
	if len(aliases) != 2 || aliases[0].(map[string]any)["namespace"] != "stash" ||
		aliases[1].(map[string]any)["namespace"] != "tpdb" {
		t.Fatalf("external aliases did not round-trip: %#v", updated)
	}
	resolved, err := database.ResolveExternalAlias(context.Background(), "tpdb", "tickle-my-keys")
	if err != nil || resolved != scene.ID {
		t.Fatalf("edited alias did not resolve: %q, %v", resolved, err)
	}

	performJSONRequest(t, routes, http.MethodPut,
		"/api/v1/scenes/"+scene.ID+"/relationships/group", map[string]any{"ids": []string{group.ID}},
		http.StatusNoContent)
	groups := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/scenes/"+scene.ID+"/relationships/group", nil, http.StatusOK)["items"].([]any)
	if len(groups) != 1 || groups[0].(map[string]any)["id"] != group.ID {
		t.Fatalf("scene group membership did not round-trip: %#v", groups)
	}

	performJSONRequest(t, routes, http.MethodPatch, "/api/v1/scenes/"+scene.ID, map[string]any{
		"title": scene.Title, "externalAliases": []map[string]string{
			{"namespace": "stash", "externalId": "duplicate"},
			{"namespace": "stash", "externalId": "duplicate"},
		},
	}, http.StatusBadRequest)
	resolved, err = database.ResolveExternalAlias(context.Background(), "tpdb", "tickle-my-keys")
	if err != nil || resolved != scene.ID {
		t.Fatalf("invalid alias edit changed prior aliases: %q, %v", resolved, err)
	}
}

func TestAddingSceneToGroupPreservesExistingOrder(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	secondGraph, err := database.CreateCanonicalSceneGraph(context.Background(), storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "Second scene", Editions: []storage.CreateEditionParams{{
			Name: "Original", Presentations: []storage.CreatePresentationParams{{
				Kind: "flat", Projection: "rectilinear", FlatViewMode: "native", StereoLayout: "mono",
				EyeOrder: "not_applicable", Renditions: []storage.CreateRenditionParams{{
					BlobID: sceneBlobID(t, database, scene.ID), Label: "source", Container: "mp4",
					VideoCodec: "h264", Width: 1280, Height: 720,
				}},
			}},
		}},
	})
	if err != nil {
		t.Fatalf("create second grouped scene: %v", err)
	}
	group, err := database.CreateCatalogEntity(context.Background(), storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityGroup, Name: "Ordered group",
	})
	if err != nil {
		t.Fatalf("create ordered group: %v", err)
	}
	if err := database.ReplaceGroupScenes(context.Background(), group.ID, []string{secondGraph.Scene.ID}); err != nil {
		t.Fatalf("seed ordered group: %v", err)
	}
	if err := database.SetSceneCatalogEntities(context.Background(), scene.ID, storage.CatalogEntityGroup, []string{group.ID}); err != nil {
		t.Fatalf("add scene to existing group: %v", err)
	}
	graph, err := database.GetCatalogEntityGraph(context.Background(), group.ID)
	if err != nil || len(graph.Scenes) != 2 || graph.Scenes[0].ID != secondGraph.Scene.ID || graph.Scenes[1].ID != scene.ID {
		t.Fatalf("scene membership edit disturbed group order: %#v, %v", graph.Scenes, err)
	}
}

func sceneBlobID(t *testing.T, database *storage.Database, sceneID string) string {
	t.Helper()
	graph, err := database.GetCanonicalSceneGraph(context.Background(), sceneID)
	if err != nil {
		t.Fatalf("read scene blob: %v", err)
	}
	return graph.Editions[0].Presentations[0].Renditions[0].Rendition.BlobID
}
