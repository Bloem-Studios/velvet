package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestPublicSceneResolvesSavedProviderMetadataWithoutLegacyClaims(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	for _, key := range []string{"stashdb", "theporndb"} {
		provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
			LibraryID: library.ID, Key: key, Name: key, Version: "1",
			AllowedFields: []string{"details", "release_date", "code", "director", "urls", "tags"},
		})
		if err != nil {
			t.Fatal(err)
		}
		code := ""
		tags := `[ {"id":"shared","name":"Long Hair"}, {"id":"specific","name":"Solo Female"} ]`
		if key == "theporndb" {
			code = "153544"
			tags = `[ {"id":"shared","name":"Long Hair"}, {"id":"specific","name":"Solo"} ]`
		}
		values := map[string]any{"details": "Saved provider description", "release_date": "2022-09-05",
			"code": code, "director": "Director", "urls": []map[string]string{{"url": "https://studio.example/scene/153544"}},
			"tags": json.RawMessage(tags)}
		claims := []storage.ProviderMetadataClaim{}
		for field, value := range values {
			encoded, _ := json.Marshal(value)
			claims = append(claims, storage.ProviderMetadataClaim{Field: field, ValueJSON: encoded,
				EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 50, ObservedAt: time.Now().UTC()})
		}
		for range 2 {
			if err := database.AccumulateSceneMetadataClaims(ctx, provider.ID, scene.ID, claims); err != nil {
				t.Fatal(err)
			}
		}
	}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Scenes:   database,
		Catalog:  catalogread.New(database),
		Audit:    database,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"}}},
	})
	result := performJSONRequest(t, handler.Routes(), http.MethodGet, "/api/v1/scenes/"+scene.ID, nil, http.StatusOK)
	for field, expected := range map[string]string{"description": "Saved provider description", "releaseDate": "2022-09-05", "studioCode": "153544", "director": "Director"} {
		if result[field] != expected {
			t.Errorf("%s = %#v; want %q", field, result[field], expected)
		}
	}
	if urls, _ := result["urls"].([]any); len(urls) != 1 || urls[0] != "https://studio.example/scene/153544" {
		t.Errorf("urls = %#v", result["urls"])
	}
	page := performJSONRequest(t, handler.Routes(), http.MethodGet, "/api/v1/libraries/"+library.ID+"/scenes", nil, http.StatusOK)
	item := page["items"].([]any)[0].(map[string]any)
	if item["description"] != result["description"] || item["releaseDate"] != result["releaseDate"] {
		t.Errorf("browse and detail diverge: %#v", item)
	}
	tags, err := database.ListSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityTag)
	if err != nil || len(tags) != 3 {
		t.Fatalf("all provider tags, including semantic overlaps, must survive repeated imports: %#v, %v", tags, err)
	}
}

func TestSceneMetadataOverridesSurviveProviderRefreshAndResetExplicitly(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "stashdb", Name: "StashDB", Version: "1", AllowedFields: []string{"details", "release_date"},
	})
	if err != nil {
		t.Fatal(err)
	}
	refresh := func(description string, observed time.Time) {
		t.Helper()
		encoded, _ := json.Marshal(description)
		if err := database.AccumulateSceneMetadataClaims(ctx, provider.ID, scene.ID, []storage.ProviderMetadataClaim{
			{Field: "details", ValueJSON: encoded, EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 50, ObservedAt: observed},
			{Field: "release_date", ValueJSON: json.RawMessage(`"2022-09-05"`), EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 50, ObservedAt: observed},
		}); err != nil {
			t.Fatal(err)
		}
	}
	refresh("Original provider description", time.Now().UTC())
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Scenes:   database,
		Catalog:  catalogread.New(database),
		Audit:    database,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"}}},
	})
	path := "/api/v1/scenes/" + scene.ID
	patch := map[string]any{"title": "Manual title", "description": "", "releaseDate": "2020-01-02", "studioCode": "user-code", "director": "user-director", "urls": []string{"https://studio.example/manual"}, "customFields": map[string]string{"note": "Operator note"}}
	performJSONRequest(t, handler.Routes(), http.MethodPatch, path, patch, http.StatusOK)
	refresh("New provider description", time.Now().UTC().Add(time.Hour))
	refresh("Original provider description", time.Now().UTC().Add(2*time.Hour))
	result := performJSONRequest(t, handler.Routes(), http.MethodGet, path, nil, http.StatusOK)
	for field, expected := range map[string]string{"description": "", "releaseDate": "2020-01-02", "studioCode": "user-code", "director": "user-director"} {
		if result[field] != expected {
			t.Errorf("manual %s lost: %#v", field, result[field])
		}
	}
	if fields, _ := result["metadataOverrides"].([]any); len(fields) != 6 {
		t.Errorf("override visibility missing: %#v", result["metadataOverrides"])
	}
	reset := map[string]any{"title": "Manual title", "resetFields": []string{"description", "releaseDate"}}
	result = performJSONRequest(t, handler.Routes(), http.MethodPatch, path, reset, http.StatusOK)
	if result["description"] != "Original provider description" || result["releaseDate"] != "2022-09-05" || result["studioCode"] != "user-code" {
		t.Fatalf("reset changed unrelated fields or lost evidence: %#v", result)
	}
	for _, invalid := range []map[string]any{
		{"title": "Invalid date", "releaseDate": "2022-02-30"},
		{"title": "Unsafe URL", "urls": []string{"javascript:alert(1)"}},
		{"title": "Conflicting reset", "description": "bad", "resetFields": []string{"description"}},
		{"title": "Unknown reset", "resetFields": []string{"tags"}},
	} {
		performJSONRequest(t, handler.Routes(), http.MethodPatch, path, invalid, http.StatusBadRequest)
	}
	result = performJSONRequest(t, handler.Routes(), http.MethodGet, path, nil, http.StatusOK)
	if result["title"] != "Manual title" {
		t.Fatal("invalid patch partially mutated the scene")
	}
	performJSONRequest(t, handler.Routes(), http.MethodPatch, path, map[string]any{"title": "Manual title", "description": "Replacement"}, http.StatusOK)
	performJSONRequest(t, handler.Routes(), http.MethodPatch, path, map[string]any{"title": "Manual title", "description": "Replacement"}, http.StatusOK)
	history, err := database.ListSceneMetadataOverrideHistory(ctx, scene.ID, "description")
	if err != nil || len(history) != 3 || history[0].Action != "set" || string(history[0].ValueJSON) != `""` || history[1].Action != "reset" || string(history[2].ValueJSON) != `"Replacement"` {
		t.Fatalf("reset/replacement lost manual history or duplicate save multiplied it: %#v, %v", history, err)
	}
}
