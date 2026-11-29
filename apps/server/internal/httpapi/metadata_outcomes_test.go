package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type metadataOutcomeTransport func(*http.Request) (*http.Response, error)

func (transport metadataOutcomeTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := transport(request)
	// A real transport records the request a response answers; Core checks
	// the host that finally served an image.
	if response != nil && response.Request == nil {
		response.Request = request
	}
	return response, err
}

func TestRejectedClaimsExposeSafeBusinessDiagnosticThroughJobAPI(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	provider, err := database.CreateMetadataProvider(context.Background(), storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "outcome-test", Name: "Outcome provider", Version: "1",
		Adapter: storage.MetadataProviderAdapterCustomJSON, Endpoint: "https://metadata.example/claims",
		AllowedFields: []string{"external_alias"}, OutboundEnabled: true, Timeout: time.Second,
		MaxResultBytes: 65536, RequestBudget: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.UpdateMetadataProviderPolicy(context.Background(), provider.ID,
		storage.UpdateMetadataProviderPolicyParams{OutboundEnabled: true, RefreshIntervalHours: 24}, "metadata-admin"); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: metadataOutcomeTransport(func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(`{"claims":[{"field":"external_alias","value":{"namespace":"wrong-provider","externalId":"remote-1"},"evidence":{},"confidence":0.9,"authority":10,"observedAt":"2026-09-08T12:00:00Z"}]}`))}, nil
	})}
	metadata := metadataservice.New(database, metadataservice.Config{HTTPClient: client})
	jobs, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jobs.Close() })
	jobs.SetMetadataProviderRunner(metadata)
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
		}},
		Audit:      database,
		Scenes:     database,
		Metadata:   database,
		Jobs:       jobs,
		JobRecords: database,
		Entities:   database,
	})
	routes := handler.Routes()
	started := performJSONRequest(t, routes, http.MethodPost,
		"/api/v1/libraries/"+library.ID+"/metadata/providers/"+provider.ID+"/runs",
		map[string]any{"entityId": scene.ID, "idempotencyKey": "rejected-claims"}, http.StatusAccepted)
	jobPath := "/api/v1/libraries/" + library.ID + "/jobs/" + started["id"].(string)
	var terminal map[string]any
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		terminal = performJSONRequest(t, routes, http.MethodGet, jobPath, nil, http.StatusOK)
		if terminal["status"] == "succeeded" || terminal["status"] == "failed" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	result, ok := terminal["result"].(map[string]any)
	if !ok || terminal["status"] != "succeeded" || result["outcome"] != "claims_rejected" {
		t.Fatalf("expected rejected-claims business outcome, got %#v", terminal)
	}
	diagnostic, ok := result["diagnostic"].(map[string]any)
	if !ok || diagnostic["code"] != "claim_rejected" || diagnostic["retryable"] != false {
		t.Fatalf("missing safe diagnostic: %#v", result)
	}
	if _, exists := diagnostic["cause"]; exists {
		t.Fatal("raw storage cause exposed")
	}
	if _, exists := diagnostic["fields"]; exists {
		t.Fatal("unrecorded affected fields invented")
	}
}

func TestIncompleteImageImportIsPreservedInDurableMetadataResult(t *testing.T) {
	for _, test := range []struct {
		name                                 string
		imageStatus                          int
		invalidExtra, blockStorage, noImages bool
		wantCount                            int
		wantDiagnostic                       string
	}{
		{name: "download unavailable", imageStatus: http.StatusNotFound, wantDiagnostic: "image_download_failed"},
		{name: "one image skipped", imageStatus: http.StatusOK, invalidExtra: true, wantCount: 1, wantDiagnostic: "image_integrity_failed"},
		{name: "local storage unavailable", imageStatus: http.StatusOK, blockStorage: true, wantDiagnostic: "image_import_failed"},
		{name: "provider has no images", imageStatus: http.StatusOK, noImages: true},
		{name: "image imported", imageStatus: http.StatusOK, wantCount: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			database, library, scene := createHTTPCatalogFixture(t)
			provider, err := database.CreateMetadataProvider(context.Background(), storage.CreateMetadataProviderParams{
				LibraryID: library.ID, Key: "stashdb", Name: "StashDB", Version: "1",
				Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataStashBoxPluginID,
				Endpoint:      "https://stashdb.org/graphql",
				AllowedFields: []string{"external_alias", "title", "images", "scene_image_set"},
				ImageHosts:    []string{"images.example"}, Timeout: time.Second, MaxResultBytes: 65536, RequestBudget: 2,
				HostApprovals: []string{"stashdb.org", "images.example"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := database.UpdateMetadataProviderPolicy(context.Background(), provider.ID,
				storage.UpdateMetadataProviderPolicyParams{OutboundEnabled: true, AutoGalleryPull: true, RefreshIntervalHours: 24}, "metadata-admin"); err != nil {
				t.Fatal(err)
			}
			// The stash-box plugin's recorded linked-scene answer, with the
			// image set this case needs.
			plugin := recordedStashBoxPlugin(t, "scene-linked-find")
			images := []map[string]any{}
			if !test.noImages {
				images = append(images, map[string]any{"externalId": "cover-1", "url": "https://images.example/cover.jpg",
					"width": 1280, "height": 720, "rights": "provider terms apply", "attribution": "StashDB"})
			}
			if test.invalidExtra {
				images = append(images, map[string]any{"externalId": "cover-2", "url": "https://images.example/skip.jpg",
					"width": 1280, "height": 720, "rights": "provider terms apply", "attribution": "StashDB"})
			}
			plugin.replaceImageSetImages(t, "scene_image_set", images)
			client := &http.Client{Transport: metadataOutcomeTransport(func(request *http.Request) (*http.Response, error) {
				if request.URL.Host != "images.example" {
					t.Errorf("Core contacted a host other than the provider image host: %s", request.URL)
				}
				header := make(http.Header)
				header.Set("Content-Type", "image/jpeg")
				if request.URL.Path == "/skip.jpg" {
					header.Set("Content-Type", "text/plain")
				}
				return &http.Response{StatusCode: test.imageStatus, Header: header,
					Body: io.NopCloser(strings.NewReader("provider image bytes"))}, nil
			})}
			imageRoot := t.TempDir()
			if test.blockStorage {
				imageRoot = filepath.Join(imageRoot, "not-a-directory")
				if err := os.WriteFile(imageRoot, []byte("occupied"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			metadata := metadataservice.New(database, metadataservice.Config{HTTPClient: client, Plugins: plugin,
				ImageRoot: imageRoot, RuntimeRoot: t.TempDir(), MaxImageBytes: 1024, ImageImportsEnabled: true})
			jobs, err := jobservice.New(database)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = jobs.Close() })
			jobs.SetMetadataProviderRunner(metadata)
			handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
				Identity: identityResolverStub{principal: httpapi.Principal{
					Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
				}},
				Audit:      database,
				Scenes:     database,
				Metadata:   database,
				Jobs:       jobs,
				JobRecords: database,
				Entities:   database,
			})
			routes := handler.Routes()
			started := performJSONRequest(t, routes, http.MethodPost,
				"/api/v1/libraries/"+library.ID+"/metadata/providers/"+provider.ID+"/runs",
				map[string]any{"entityId": scene.ID, "idempotencyKey": "incomplete-images", "externalId": "remote-1"}, http.StatusAccepted)
			jobPath := "/api/v1/libraries/" + library.ID + "/jobs/" + started["id"].(string)
			var terminal map[string]any
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				terminal = performJSONRequest(t, routes, http.MethodGet, jobPath, nil, http.StatusOK)
				if terminal["status"] == "succeeded" || terminal["status"] == "failed" {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			result, ok := terminal["result"].(map[string]any)
			if !ok || terminal["status"] != "succeeded" || result["outcome"] != "matched" || result["importedImageCount"] != float64(test.wantCount) {
				t.Fatalf("metadata should remain imported despite unavailable image: %#v", terminal)
			}
			if test.wantDiagnostic == "" {
				if result["galleryImportFailed"] == true || result["diagnostic"] != nil {
					t.Fatalf("invented an image failure: %#v", result)
				}
				return
			}
			if result["galleryImportFailed"] != true {
				t.Fatalf("durable result hid incomplete image import: %#v", result)
			}
			diagnostic, ok := result["diagnostic"].(map[string]any)
			if !ok || diagnostic["code"] != test.wantDiagnostic || diagnostic["retryable"] != false {
				t.Fatalf("missing safe image diagnostic: %#v", result)
			}
		})
	}
}
