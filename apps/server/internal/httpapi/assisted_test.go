package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/assisted"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type assistedServiceStub struct {
	filenameParams assisted.FilenamePreviewParams
	autoTagParams  assisted.AutoTagPreviewParams
	preview        assisted.Preview
}

func (service *assistedServiceStub) PreviewFilename(
	_ context.Context,
	_ string,
	params assisted.FilenamePreviewParams,
) (assisted.Preview, error) {
	service.filenameParams = params
	return service.preview, nil
}

func (service *assistedServiceStub) PreviewAutoTag(
	_ context.Context,
	_ string,
	params assisted.AutoTagPreviewParams,
) (assisted.Preview, error) {
	service.autoTagParams = params
	return service.preview, nil
}

func (service *assistedServiceStub) GetPreview(context.Context, string, string) (assisted.Preview, error) {
	return service.preview, nil
}

func TestAssistedPreviewPublicSeamReturnsEvidenceConflictsAndConsequences(t *testing.T) {
	now := time.Date(2026, 8, 11, 12, 0, 0, 0, time.UTC)
	service := &assistedServiceStub{preview: assisted.Preview{
		ID: "preview-1", LibraryID: "library-1", Type: assisted.PreviewFilename,
		Parser: "velvet-delimited", ParserVersion: "1.0.0",
		ScopeJSON:      json.RawMessage(`{"sceneIds":["scene-1"]}`),
		EvidenceDigest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Counts:         assisted.PreviewCounts{Scenes: 1, Proposals: 1, Conflicts: 1, Fields: 1},
		Proposals: []assisted.Proposal{{
			ID: "proposal-1", SceneID: "scene-1", Kind: assisted.ProposalField, Field: "title",
			ValueJSON: json.RawMessage(`"Parsed title"`), Confidence: 0.95, Conflict: true,
			ConflictReason: "scene title has an authoritative edit",
			Evidence: assisted.ProposalEvidence{Origin: "filename", Version: "1.0.0",
				InputDigest: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				Filename:    "Studio - 2026-08-11 - Parsed title.mp4"},
		}}, CreatedAt: now,
	}}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "assisted-admin", Roles: []string{"admin"},
		}},
		Audit:    acceptingAuditStore{},
		Assisted: service,
	})

	filename := performJSONRequest(t, handler.Routes(), http.MethodPost,
		"/api/v1/libraries/library-1/assisted/filename-previews",
		map[string]any{"sceneIds": []string{"scene-1"}}, http.StatusCreated)
	if filename["parser"] != "velvet-delimited" ||
		filename["counts"].(map[string]any)["conflicts"] != float64(1) ||
		filename["consequences"].(map[string]any)["physicalChanges"] != float64(0) ||
		len(service.filenameParams.SceneIDs) != 1 {
		t.Fatalf("filename preview lost evidence, conflicts, or consequences: %#v", filename)
	}

	service.preview.Type = assisted.PreviewAutoTag
	autoTag := performJSONRequest(t, handler.Routes(), http.MethodPost,
		"/api/v1/libraries/library-1/assisted/auto-tag-previews",
		map[string]any{"sceneIds": []string{"scene-1"}, "sourceIds": []string{"source-1"},
			"targetKinds": []string{"tag"}, "excludedEntityIds": []string{"tag-2"},
			"includeAncestors": true, "dryRun": true}, http.StatusCreated)
	if autoTag["type"] != "auto_tag" || !service.autoTagParams.DryRun ||
		!service.autoTagParams.IncludeAncestors || len(service.autoTagParams.ExcludedEntityIDs) != 1 {
		t.Fatalf("Auto Tag scope did not round-trip: %#v, %#v", autoTag, service.autoTagParams)
	}
}

func TestFilenamePreviewReconnectsFromDurableStorageThroughPublicSeam(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	newHandler := func() *httpapi.Handler {
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: httpapi.Principal{
				Kind: httpapi.PrincipalOIDCUser, Subject: "assisted-admin", Roles: []string{"admin"},
			}},
			Audit:    database,
			Assisted: assisted.NewStorageService(database),
		})
		return handler
	}
	performJSONRequest(t, newHandler().Routes(), http.MethodPost,
		"/api/v1/libraries/00000000-0000-4000-8000-000000000000/assisted/filename-previews",
		map[string]any{"sceneIds": []string{scene.ID}}, http.StatusNotFound)
	created := performJSONRequest(t, newHandler().Routes(), http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/assisted/filename-previews",
		map[string]any{"sceneIds": []string{scene.ID}}, http.StatusCreated)
	previewID := created["id"].(string)
	if created["parser"] != "velvet-filename" || created["parserVersion"] != "2.1.0" ||
		created["evidenceDigest"] == "" ||
		len(created["proposals"].([]any)) == 0 {
		t.Fatalf("durable filename preview lost normalized evidence: %#v", created)
	}

	reconnected := performJSONRequest(t, newHandler().Routes(), http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/assisted/previews/"+previewID, nil, http.StatusOK)
	if reconnected["id"] != previewID || reconnected["evidenceDigest"] != created["evidenceDigest"] ||
		len(reconnected["proposals"].([]any)) != len(created["proposals"].([]any)) {
		t.Fatalf("restarted preview seam drifted from original result: %#v %#v", created, reconnected)
	}
}

func TestReviewedAutoTagPreviewAppliesThroughIdempotentDurableJob(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	tag, err := database.CreateCatalogEntity(context.Background(), storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityTag, Name: "scene",
	})
	if err != nil {
		t.Fatalf("create Auto Tag target: %v", err)
	}
	jobs, err := jobservice.New(database)
	if err != nil {
		t.Fatalf("create assisted job service: %v", err)
	}
	t.Cleanup(func() { _ = jobs.Close() })
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "assisted-admin", Roles: []string{"admin"},
		}},
		Audit:      database,
		Assisted:   assisted.NewStorageService(database),
		Jobs:       jobs,
		JobRecords: database,
	})
	routes := handler.Routes()
	preview := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/assisted/auto-tag-previews",
		map[string]any{"sceneIds": []string{scene.ID}, "targetKinds": []string{"tag"},
			"includeAncestors": true, "dryRun": true}, http.StatusCreated)
	if preview["counts"].(map[string]any)["relations"] != float64(1) {
		t.Fatalf("Auto Tag dry-run did not find the canonical tag: %#v", preview)
	}
	previewID := preview["id"].(string)
	started := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/assisted/previews/"+previewID+"/apply",
		map[string]any{"idempotencyKey": "apply-preview-1"}, http.StatusAccepted)
	jobID := started["id"].(string)
	replayed := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/assisted/previews/"+previewID+"/apply",
		map[string]any{"idempotencyKey": "apply-preview-1"}, http.StatusOK)
	if replayed["id"] != jobID {
		t.Fatalf("assisted apply idempotency created a second job: %#v %#v", started, replayed)
	}
	var terminal map[string]any
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		terminal = performJSONRequest(t, routes, http.MethodGet,
			"/api/v1/libraries/"+library.ID+"/jobs/"+jobID, nil, http.StatusOK)
		if terminal["status"] == "succeeded" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	result := terminal["result"].(map[string]any)
	if terminal["status"] != "succeeded" || result["appliedRelationships"] != float64(1) ||
		result["physicalChanges"] != float64(0) || result["outboundSubmissions"] != float64(0) {
		t.Fatalf("assisted apply terminal result is unsafe or incomplete: %#v", terminal)
	}
	entities, err := database.ListSceneCatalogEntities(context.Background(), scene.ID, storage.CatalogEntityTag)
	if err != nil || len(entities) != 1 || entities[0].ID != tag.ID {
		t.Fatalf("reviewed Auto Tag relationship was not applied: %#v, %v", entities, err)
	}
	noOpPreview := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/assisted/auto-tag-previews",
		map[string]any{"sceneIds": []string{scene.ID}, "targetKinds": []string{"tag"},
			"includeAncestors": true, "dryRun": true}, http.StatusCreated)
	if noOpPreview["counts"].(map[string]any)["proposals"] != float64(0) ||
		noOpPreview["consequences"].(map[string]any)["metadataChanges"] != float64(0) {
		t.Fatalf("repeated Auto Tag preview promised changes for a true no-op: %#v", noOpPreview)
	}
	performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/assisted/previews/"+noOpPreview["id"].(string)+"/apply",
		map[string]any{"idempotencyKey": "apply-preview-1"}, http.StatusConflict)
	events := performJSONRequest(t, routes, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/jobs/"+jobID+"/events?after=0&limit=50", nil, http.StatusOK)
	items := events["items"].([]any)
	if len(items) == 0 || items[len(items)-1].(map[string]any)["status"] != "succeeded" {
		t.Fatalf("assisted apply terminal event is not reconnectable: %#v", events)
	}
}
