package jobs_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A fingerprint job that asks to match scenes fans out, once it succeeds,
// one interactive run per selected stash-box provider and scene. These
// characterize that fan-out at the job seam, independent of how the request
// was made: the job rows here are written as an older server wrote them.

type fingerprintMatchFixture struct {
	database  *storage.Database
	raw       *sql.DB
	libraryID string
	sceneID   string
	blobID    string
	rendition string
	// providers are the stash-box providers a match selects, by ID.
	providers []string
}

func newFingerprintMatchFixture(t *testing.T) fingerprintMatchFixture {
	t.Helper()
	ctx := context.Background()
	database, dsn := openClassificationDatabaseDSN(t)
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Fingerprint match"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("fingerprint match source"))
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "scene.mp4", SHA256: hex.EncodeToString(digest[:]), Size: 11,
		ModifiedAt: time.Now().UTC(), ObservedAt: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != 1 {
		t.Fatalf("list source: %#v, %v", locations, err)
	}
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{LibraryID: library.ID,
		Title: "Match fixture", Editions: []storage.CreateEditionParams{{Name: "Default",
			Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
				StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "viewport",
				Renditions: []storage.CreateRenditionParams{{BlobID: locations[0].BlobID, Label: "Main",
					Container: "mp4", VideoCodec: "h264", Width: 640, Height: 360, DurationMS: 60_000}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	fixture := fingerprintMatchFixture{database: database, raw: raw, libraryID: library.ID,
		sceneID: graph.Scene.ID, blobID: locations[0].BlobID,
		rendition: graph.Editions[0].Presentations[0].Renditions[0].Rendition.ID}
	create := func(key, adapter string, outbound bool) storage.MetadataProvider {
		provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
			LibraryID: library.ID, Key: key, Name: key, Version: "1", Adapter: adapter,
			ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://metadata.invalid/graphql",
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
	stashdb := create("stashdb", storage.MetadataProviderAdapterStashBox, true)
	theporndb := create("theporndb", storage.MetadataProviderAdapterStashBox, true)
	create("javstash", storage.MetadataProviderAdapterStashBox, false)
	create("custom", storage.MetadataProviderAdapterCustomJSON, true)
	held := create("fansdb", storage.MetadataProviderAdapterStashBox, true)
	if _, err := database.ExtendMetadataProviderHold(ctx, held.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	fixture.providers = []string{stashdb.ID, theporndb.ID}
	sort.Strings(fixture.providers)
	return fixture
}

// queueFingerprint queues a fingerprint job and returns its asset and job.
func (fixture fingerprintMatchFixture) queueFingerprint(t *testing.T, key string) (storage.GeneratedAsset, storage.Job) {
	t.Helper()
	asset, job, created, err := fixture.database.RequestSeekAsset(context.Background(), fixture.libraryID, fixture.blobID,
		key, storage.SeekAssetParameters{Kind: storage.SeekAssetFingerprint, RenditionID: fixture.rendition,
			IntervalMS: 10_000, Interactive: true})
	if err != nil || !created {
		t.Fatalf("queue fingerprint: %#v %#v %v %v", asset, job, created, err)
	}
	return asset, job
}

// writeLegacyMatchRequest rewrites a job's request as an older server wrote
// it for a forced fingerprint.
func (fixture fingerprintMatchFixture) writeLegacyMatchRequest(t *testing.T, ctx context.Context, assetID, jobID string) {
	t.Helper()
	if err := fixture.legacyMatchRequest(ctx, assetID, jobID); err != nil {
		t.Fatalf("write legacy match request: %v", err)
	}
}

func (fixture fingerprintMatchFixture) legacyMatchRequest(ctx context.Context, assetID, jobID string) error {
	request, _ := json.Marshal(map[string]any{"assetId": assetID, "interactive": true,
		"metadataRefreshSceneIds": []string{fixture.sceneID}})
	_, err := fixture.raw.ExecContext(ctx, `UPDATE operational_jobs SET request_json=$1 WHERE id=$2`,
		string(request), jobID)
	return err
}

// matchRun is one queued metadata provider run, as the job row holds it.
type matchRun struct {
	Key, ProviderID, EntityID, Actor string
}

// matchRuns lists the queued provider runs, leaving out the system's own
// scheduled runs, such as stash migration discovery.
func (fixture fingerprintMatchFixture) matchRuns(t *testing.T) []matchRun {
	t.Helper()
	queued, err := fixture.database.ListJobs(context.Background(), storage.ListJobsParams{LibraryID: fixture.libraryID,
		Type: storage.JobTypeMetadataProvider, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	runs := make([]matchRun, 0, len(queued))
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
		runs = append(runs, matchRun{Key: job.IdempotencyKey, ProviderID: request.ProviderID,
			EntityID: request.EntityID, Actor: request.Actor})
	}
	sort.Slice(runs, func(left, right int) bool { return runs[left].ProviderID < runs[right].ProviderID })
	return runs
}

// wantMatchRuns is one fingerprint-match run per selected provider for the
// scene, keyed by the fingerprint job.
func (fixture fingerprintMatchFixture) wantMatchRuns(jobID string) []matchRun {
	want := make([]matchRun, 0, len(fixture.providers))
	for _, providerID := range fixture.providers {
		want = append(want, matchRun{Key: "fp-match:" + jobID + ":" + fixture.sceneID + ":" + providerID,
			ProviderID: providerID, EntityID: fixture.sceneID, Actor: "fingerprint-match"})
	}
	return want
}

// runFingerprintToSuccess starts a job service over repository, waits for
// the fingerprint job to succeed and for at least wantRuns match runs, and
// stops the service. Closing refuses new runs, so it must wait for the
// fan-out that follows finishing.
func runFingerprintToSuccess(t *testing.T, fixture fingerprintMatchFixture, repository jobs.Repository, jobID string,
	wantRuns int) {
	t.Helper()
	ctx := context.Background()
	service, err := jobs.New(repository)
	if err != nil {
		t.Fatal(err)
	}
	service.SetGeneratedAssetRunner(promotionFingerprintRunner{database: fixture.database,
		started: make(chan string, 10), releaseFirst: make(chan struct{})})
	service.SetMetadataProviderRunner(&failingMetadataRunner{})
	if err := service.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		job, err := fixture.database.GetJob(ctx, fixture.libraryID, jobID)
		if err == nil && job.Status == storage.JobSucceeded && len(fixture.matchRuns(t)) >= wantRuns {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fingerprint job did not succeed with %d match runs: %#v, %v", wantRuns, job, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
}

// A job queued by an older server still fans out: one run per enabled,
// outbound stash-box provider, skipping a held provider, keyed by the
// fingerprint job and acting as fingerprint-match.
func TestQueuedForcedFingerprintJobMatchesEachStashBoxProvider(t *testing.T) {
	fixture := newFingerprintMatchFixture(t)
	asset, job := fixture.queueFingerprint(t, "force-scene-fingerprint:"+fixture.sceneID)
	fixture.writeLegacyMatchRequest(t, context.Background(), asset.ID, job.ID)
	runFingerprintToSuccess(t, fixture, fixture.database, job.ID, len(fixture.providers))
	if got, want := fixture.matchRuns(t), fixture.wantMatchRuns(job.ID); !reflect.DeepEqual(got, want) {
		t.Fatalf("match runs = %#v, want %#v", got, want)
	}
}

// A fingerprint job that asks for no match queues no runs.
func TestFingerprintJobWithoutMatchRequestQueuesNoRuns(t *testing.T) {
	fixture := newFingerprintMatchFixture(t)
	_, job := fixture.queueFingerprint(t, "background-fingerprint")
	runFingerprintToSuccess(t, fixture, fixture.database, job.ID, 0)
	if runs := fixture.matchRuns(t); len(runs) != 0 {
		t.Fatalf("an unrequested match queued runs: %#v", runs)
	}
}

// lateAttachRepository shows the fingerprint job as asking to match the
// scene only once the job has been finished, after the fan-out that precedes
// finishing has read it: a force request that attached while the job was
// finishing.
type lateAttachRepository struct {
	*storage.Database
	fixture  fingerprintMatchFixture
	assetID  string
	jobID    string
	mutex    sync.Mutex
	finished bool
}

func (repository *lateAttachRepository) FinishJob(ctx context.Context, jobID string,
	params storage.FinishJobParams) (storage.Job, error) {
	job, err := repository.Database.FinishJob(ctx, jobID, params)
	if jobID == repository.jobID {
		repository.mutex.Lock()
		repository.finished = true
		repository.mutex.Unlock()
	}
	return job, err
}

func (repository *lateAttachRepository) GetJob(ctx context.Context, libraryID, jobID string) (storage.Job, error) {
	job, err := repository.Database.GetJob(ctx, libraryID, jobID)
	repository.mutex.Lock()
	finished := repository.finished
	repository.mutex.Unlock()
	if err == nil && jobID == repository.jobID && finished {
		job.RequestJSON, _ = json.Marshal(map[string]any{"assetId": repository.assetID, "interactive": true,
			"metadataRefreshSceneIds": []string{repository.fixture.sceneID}})
	}
	return job, err
}

func TestMatchRequestAttachedWhileFingerprintFinishesStillFansOut(t *testing.T) {
	fixture := newFingerprintMatchFixture(t)
	asset, job := fixture.queueFingerprint(t, "background-fingerprint")
	repository := &lateAttachRepository{Database: fixture.database, fixture: fixture,
		assetID: asset.ID, jobID: job.ID}
	runFingerprintToSuccess(t, fixture, repository, job.ID, len(fixture.providers))
	if got, want := fixture.matchRuns(t), fixture.wantMatchRuns(job.ID); !reflect.DeepEqual(got, want) {
		t.Fatalf("match runs = %#v, want %#v", got, want)
	}
}
