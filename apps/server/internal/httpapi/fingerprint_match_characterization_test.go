package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Forcing a scene fingerprint asks for a stash-box match once the
// fingerprint is ready: one interactive run per enabled, outbound stash-box
// provider, skipping a held provider, keyed fp-match:<fingerprint job>:
// <scene>:<provider> and acting as fingerprint-match. A force that finds the
// fingerprint already running attaches to that job.
func TestForcedSceneFingerprintMatchesEachStashBoxProviderThroughTheFingerprintJob(t *testing.T) {
	for _, initial := range []string{"new", "running"} {
		t.Run(initial, func(t *testing.T) {
			database, library, scene := createHTTPCatalogFixture(t)
			ctx := context.Background()
			create := func(key, adapter string, outbound bool) storage.MetadataProvider {
				provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
					LibraryID: library.ID, Key: key, Name: key, Version: "1", Adapter: adapter,
					ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://metadata.example/graphql",
					AllowedFields: []string{"external_alias"}})
				if err != nil {
					t.Fatalf("create provider %s: %v", key, err)
				}
				if outbound {
					if _, err := database.UpdateMetadataProviderPolicy(ctx, provider.ID, storage.UpdateMetadataProviderPolicyParams{
						OutboundEnabled: true, ContentProfile: storage.MetadataContentProfileAdult}, "operator"); err != nil {
						t.Fatal(err)
					}
				}
				return provider
			}
			selected := []string{create("stashdb", storage.MetadataProviderAdapterStashBox, true).ID,
				create("theporndb", storage.MetadataProviderAdapterStashBox, true).ID}
			sort.Strings(selected)
			create("javstash", storage.MetadataProviderAdapterStashBox, false)
			create("custom", storage.MetadataProviderAdapterCustomJSON, true)
			held := create("fansdb", storage.MetadataProviderAdapterStashBox, true)
			if _, err := database.ExtendMetadataProviderHold(ctx, held.ID, time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}

			runner := fingerprintRefreshRunner{instantGeneratedAssetRunner: instantGeneratedAssetRunner{database: database},
				started: make(chan string, 20), release: make(chan struct{})}
			service, err := jobservice.New(database)
			if err != nil {
				t.Fatal(err)
			}
			service.SetGeneratedAssetRunner(runner)
			service.SetMetadataProviderRunner(&metadataRunServiceStub{})
			t.Cleanup(func() {
				select {
				case <-runner.release:
				default:
					close(runner.release)
				}
				_ = service.Close()
			})
			if initial == "running" {
				graph, err := database.GetCanonicalSceneGraph(ctx, scene.ID)
				if err != nil {
					t.Fatal(err)
				}
				rendition := graph.Editions[0].Presentations[0].Renditions[0].Rendition
				if _, _, _, err := service.StartSeekAsset(ctx, library.ID, jobservice.StartSeekAssetParams{
					BlobID: rendition.BlobID, RenditionID: rendition.ID, Kind: storage.SeekAssetFingerprint,
					IntervalMS: 10_000, IdempotencyKey: "background-fingerprint"}); err != nil {
					t.Fatal(err)
				}
				select {
				case <-runner.started:
				case <-time.After(2 * time.Second):
					t.Fatal("background fingerprint did not start")
				}
			}
			handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
				Identity: identityResolverStub{principal: httpapi.Principal{
					Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
				}},
				Audit: database, Scenes: database, Metadata: database, Jobs: service, JobRecords: database,
			})
			want := map[string]int{"new": http.StatusAccepted, "running": http.StatusOK}[initial]
			result := performJSONRequest(t, handler.Routes(), http.MethodPost,
				"/api/v1/libraries/"+library.ID+"/metadata/scenes/"+scene.ID+"/fingerprint", nil, want)
			jobID := result["job"].(map[string]any)["id"].(string)
			close(runner.release)
			deadline := time.Now().Add(5 * time.Second)
			for {
				job, err := database.GetJob(ctx, library.ID, jobID)
				runs, listErr := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: library.ID,
					Type: storage.JobTypeMetadataProvider, Limit: 50})
				matched := 0
				for _, run := range runs {
					if strings.HasPrefix(run.IdempotencyKey, "fp-match:") {
						matched++
					}
				}
				if err == nil && listErr == nil && job.Status == storage.JobSucceeded && matched >= len(selected) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("fingerprint job did not succeed with its match runs: %#v, %v, %v", job, err, listErr)
				}
				time.Sleep(5 * time.Millisecond)
			}
			// Closing refuses new runs, so it waits for the expected ones above.
			if err := service.Close(); err != nil {
				t.Fatal(err)
			}

			type run struct{ Key, ProviderID, EntityID, Actor string }
			queued, err := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: library.ID,
				Type: storage.JobTypeMetadataProvider, Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			var got []run
			for _, job := range queued {
				var request struct {
					ProviderID string `json:"providerId"`
					EntityID   string `json:"entityId"`
					Actor      string `json:"actor"`
				}
				if err := json.Unmarshal(job.RequestJSON, &request); err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(request.Actor, "system:") {
					continue
				}
				got = append(got, run{job.IdempotencyKey, request.ProviderID, request.EntityID, request.Actor})
			}
			sort.Slice(got, func(left, right int) bool { return got[left].ProviderID < got[right].ProviderID })
			var wantRuns []run
			for _, providerID := range selected {
				wantRuns = append(wantRuns, run{"fp-match:" + jobID + ":" + scene.ID + ":" + providerID,
					providerID, scene.ID, "fingerprint-match"})
			}
			if !reflect.DeepEqual(got, wantRuns) {
				t.Fatalf("match runs = %#v, want %#v", got, wantRuns)
			}
		})
	}
}
