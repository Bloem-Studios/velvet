package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestSceneFingerprintFilterIsAdministratorOnlyAndPaginates(t *testing.T) {
	database, library, fingerprinted := createHTTPCatalogFixture(t)
	ctx := context.Background()
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("load fixture blob: %#v %v", locations, err)
	}
	if err := database.UpsertMediaFingerprints(ctx, locations[0].BlobID, []storage.MediaFingerprintInput{{
		Algorithm: storage.FingerprintStashVideoPHash, AlgorithmVersion: storage.FingerprintPHashVersion,
		Value: "0123456789abcdef", DurationMS: 60_000,
	}}); err != nil {
		t.Fatalf("fingerprint fixture scene: %v", err)
	}
	unfingerprinted := map[string]bool{}
	for index, title := range []string{"Byte hashes only", "Not hashed"} {
		path := strings.ReplaceAll(title, " ", "-") + ".mp4"
		now := time.Now().UTC()
		if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{
			LibraryID: library.ID, SourceID: locations[0].SourceID, RelativePath: path,
			SHA256: strings.Repeat(string(rune('a'+index)), 64), Size: 42, ModifiedAt: now, ObservedAt: now,
		}}); err != nil {
			t.Fatalf("observe %s: %v", path, err)
		}
		observed, _ := database.ListFileLocations(ctx, library.ID)
		var blobID string
		for _, location := range observed {
			if location.RelativePath == path {
				blobID = location.BlobID
			}
		}
		if index == 0 {
			if err := database.UpsertMediaFingerprints(ctx, blobID, []storage.MediaFingerprintInput{{
				Algorithm: storage.FingerprintOSHash, AlgorithmVersion: storage.FingerprintOSHashVersion,
				Value: "0000000000020000"}}); err != nil {
				t.Fatalf("record byte hash: %v", err)
			}
		}
		graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
			LibraryID: library.ID, Title: title, Editions: []storage.CreateEditionParams{{Name: "Original",
				Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
					StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
					Renditions: []storage.CreateRenditionParams{{BlobID: blobID, Label: "Original"}}}}}}})
		if err != nil {
			t.Fatalf("create unfingerprinted scene: %v", err)
		}
		unfingerprinted[graph.Scene.ID] = true
	}
	identity := identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "scene-admin", Roles: []string{"admin"},
	}}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Scenes: database, Audit: database, Identity: &identity}).Routes()
	base := "/api/v1/libraries/" + library.ID + "/scenes?fingerprint=missing&limit=1"

	seen := map[string]bool{}
	page := performJSONRequest(t, routes, http.MethodGet, base, nil, http.StatusOK)
	for page != nil {
		if page["total"] != float64(2) {
			t.Fatalf("fingerprint filter total = %#v", page)
		}
		for _, item := range page["items"].([]any) {
			seen[item.(map[string]any)["id"].(string)] = true
		}
		cursor, _ := page["nextCursor"].(string)
		if cursor == "" {
			break
		}
		page = performJSONRequest(t, routes, http.MethodGet, base+"&cursor="+cursor, nil, http.StatusOK)
	}
	if len(seen) != 2 || seen[fingerprinted.ID] || !sameKeys(seen, unfingerprinted) {
		t.Fatalf("fingerprint filter pages = %v, want %v", seen, unfingerprinted)
	}
	performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/scenes?fingerprint=present", nil, http.StatusBadRequest)

	identity = identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "scene-user", Roles: []string{"user"},
	}}
	forbidden := performJSONRequest(t, routes, http.MethodGet, base, nil, http.StatusForbidden)
	if apiError, _ := forbidden["error"].(map[string]any); apiError["code"] != "command_forbidden" ||
		!strings.Contains(apiError["message"].(string), "fingerprint filter") {
		t.Fatalf("non-administrator fingerprint filter error = %#v", forbidden)
	}
	if all := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/scenes", nil, http.StatusOK); all["total"] != float64(3) {
		t.Fatalf("ordinary browse changed: %#v", all)
	}
}

func TestEntityOrganizationFilterIsAdministratorOnly(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "entity-fixture", Name: "Entity fixture provider", Version: "1",
		AllowedFields: []string{"name"},
	})
	if err != nil {
		t.Fatalf("create metadata provider: %v", err)
	}
	performers := map[string]string{}
	for _, name := range []string{"Matched performer", "Unmatched performer"} {
		entity, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
			LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: name})
		if err != nil {
			t.Fatalf("create performer: %v", err)
		}
		performers[name] = entity.ID
	}
	if _, err := database.AccumulateMetadataClaims(ctx, provider.ID, performers["Matched performer"],
		[]storage.ProviderMetadataClaim{{Field: "name", ValueJSON: json.RawMessage(`"Matched performer"`),
			EvidenceJSON: json.RawMessage(`{"externalId":"7"}`), Confidence: 1, Authority: 50,
			ObservedAt: time.Now().UTC()}}); err != nil {
		t.Fatalf("match performer: %v", err)
	}
	identity := identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "catalog-admin", Roles: []string{"admin"},
	}}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Entities: database, Audit: database, Identity: &identity}).Routes()
	list := "/api/v1/libraries/" + library.ID + "/entities?kind=performer"

	for value, want := range map[string]string{"unorganized": "Unmatched performer", "organized": "Matched performer"} {
		page := performJSONRequest(t, routes, http.MethodGet, list+"&organization="+value, nil, http.StatusOK)
		items := page["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["id"] != performers[want] || page["total"] != float64(1) {
			t.Fatalf("organization=%s = %#v, want %s", value, page, want)
		}
	}
	performJSONRequest(t, routes, http.MethodGet, list+"&organization=matched", nil, http.StatusBadRequest)

	identity = identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "catalog-user", Roles: []string{"user"},
	}}
	performJSONRequest(t, routes, http.MethodGet, list+"&organization=unorganized", nil, http.StatusForbidden)
	if all := performJSONRequest(t, routes, http.MethodGet, list, nil, http.StatusOK); all["total"] != float64(2) {
		t.Fatalf("ordinary entity browse changed: %#v", all)
	}
}

func sameKeys(left, right map[string]bool) bool {
	if len(left) != len(right) {
		return false
	}
	for key := range left {
		if !right[key] {
			return false
		}
	}
	return true
}
