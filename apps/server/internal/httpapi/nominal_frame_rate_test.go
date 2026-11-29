package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// recordingNominalFrameRates is the job service, recording on-open nominal
// frame rate requests.
type recordingNominalFrameRates struct {
	*jobservice.Service
	mutex    sync.Mutex
	accounts []string
	blobs    [][]string
}

func (jobs *recordingNominalFrameRates) RequestNominalFrameRates(account string, blobIDs []string) int {
	jobs.mutex.Lock()
	defer jobs.mutex.Unlock()
	jobs.accounts = append(jobs.accounts, account)
	jobs.blobs = append(jobs.blobs, append([]string(nil), blobIDs...))
	return len(blobIDs)
}

// openedScene is a scene with an H.264 and an HEVC rendition, neither with a
// recorded nominal frame rate, and the job service that records requests.
type openedScene struct {
	database *storage.Database
	jobs     *recordingNominalFrameRates
	sceneID  string
	h264Blob string
}

// read reads the scene as principal, with the given extra headers.
func (scene openedScene) read(t *testing.T, principal httpapi.Principal, headers map[string]string) {
	t.Helper()
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Jobs: scene.jobs, JobRecords: scene.database,
		Scenes: scene.database, Catalog: catalogread.New(scene.database),
		Identity: identityResolverStub{principal: principal}})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/scenes/"+scene.sceneID, nil)
	request.Header.Set("Velvet-API-Version", "v1")
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("scene read = %d %s", response.Code, response.Body.String())
	}
}

func (scene openedScene) accounts() []string {
	scene.jobs.mutex.Lock()
	defer scene.jobs.mutex.Unlock()
	return append([]string(nil), scene.jobs.accounts...)
}

// Serving a scene asks for a nominal frame rate
// probe of each H.264 rendition without one, and answers without waiting.
func TestServingASceneAsksForMissingNominalFrameRates(t *testing.T) {
	scene := newOpenedScene(t)
	scene.read(t, httpapi.Principal{Kind: httpapi.PrincipalUserDevice, Subject: "viewer", Roles: []string{"user"},
		CredentialID: "quest"}, nil)
	jobs := scene.jobs
	jobs.mutex.Lock()
	defer jobs.mutex.Unlock()
	// Only the H.264 rendition: HEVC is always encoded, so its rate does not decide a copy.
	if len(jobs.blobs) != 1 || len(jobs.blobs[0]) != 1 || jobs.blobs[0][0] != scene.h264Blob || jobs.accounts[0] == "" {
		t.Fatalf("nominal frame rate requests = %v for %v; want one for blob %s", jobs.blobs, jobs.accounts,
			scene.h264Blob)
	}
}

// DeoVR viewers, read through the gateway's one
// service token, each get their own share of the on-open probe.
func TestTheGatewaysViewersEachGetTheirOwnProbeShare(t *testing.T) {
	scene := newOpenedScene(t)
	ownerA := strings.Repeat("a", 64)
	ownerB := strings.Repeat("b", 64)
	for _, subject := range []string{httpapi.BootstrapDeviceSubject, httpapi.ProtocolServiceSubject} {
		gateway := httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: subject, Scopes: []string{"catalog:read"}}
		scene.read(t, gateway, map[string]string{httpapi.ActingAccountHeader: ownerA})
		scene.read(t, gateway, map[string]string{httpapi.ActingAccountHeader: ownerB})
		scene.read(t, gateway, nil)
	}
	accounts := scene.accounts()
	if len(accounts) != 6 {
		t.Fatalf("accounts %v", accounts)
	}
	for index := 0; index < 6; index += 3 {
		a, b, none := accounts[index], accounts[index+1], accounts[index+2]
		if a == b || a == none || b == none || a == "" || b == "" {
			t.Fatalf("gateway reads for two owners and none were keyed %q, %q, %q; want three shares", a, b, none)
		}
	}
	if accounts[0] != accounts[3] || accounts[1] != accounts[4] {
		t.Fatalf("one owner through either gateway token = %v; want one share", accounts)
	}
}

// Only the gateway's service tokens may name an
// acting account; anyone else keys their own share whatever the header says,
// and a malformed value is ignored.
func TestOnlyTheGatewayMayNameAnActingAccount(t *testing.T) {
	scene := newOpenedScene(t)
	owner := strings.Repeat("c", 64)
	callers := []httpapi.Principal{
		{Kind: httpapi.PrincipalOIDCUser, Issuer: "https://id.example", Subject: "mallory", Roles: []string{"user"}},
		{Kind: httpapi.PrincipalUserDevice, Issuer: "https://id.example", Subject: "mallory", Roles: []string{"user"},
			CredentialID: "quest"},
		{Kind: httpapi.PrincipalDeviceToken, Subject: "automation-service", Scopes: []string{"catalog:read"}},
	}
	for _, caller := range callers {
		scene.read(t, caller, map[string]string{httpapi.ActingAccountHeader: owner})
		scene.read(t, caller, nil)
	}
	gateway := httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: httpapi.ProtocolServiceSubject,
		Scopes: []string{"catalog:read"}}
	scene.read(t, gateway, map[string]string{httpapi.ActingAccountHeader: owner})
	scene.read(t, gateway, map[string]string{httpapi.ActingAccountHeader: "Owner-C"})
	scene.read(t, gateway, nil)
	accounts := scene.accounts()
	if len(accounts) != 9 {
		t.Fatalf("accounts %v", accounts)
	}
	for index := 0; index < 6; index += 2 {
		if accounts[index] != accounts[index+1] {
			t.Fatalf("caller %d named an acting account: %q, without the header %q", index/2, accounts[index],
				accounts[index+1])
		}
		if accounts[index] == accounts[6] {
			t.Fatalf("caller %d took the gateway owner's share", index/2)
		}
	}
	if accounts[7] != accounts[8] || accounts[6] == accounts[7] {
		t.Fatalf("a malformed acting account = %q, none %q, owner %q; want it ignored", accounts[7], accounts[8],
			accounts[6])
	}
}

func newOpenedScene(t *testing.T) openedScene {
	t.Helper()
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Open"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{
		{LibraryID: library.ID, SourceID: source.ID, RelativePath: "h264.mp4", SHA256: strings.Repeat("a", 64),
			Size: 42, ModifiedAt: now, ObservedAt: now},
		{LibraryID: library.ID, SourceID: source.ID, RelativePath: "hevc.mp4", SHA256: strings.Repeat("b", 64),
			Size: 42, ModifiedAt: now, ObservedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil {
		t.Fatal(err)
	}
	blob := map[string]string{}
	for _, location := range locations {
		blob[location.RelativePath] = location.BlobID
	}
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "Open", Editions: []storage.CreateEditionParams{{Name: "Original",
			Presentations: []storage.CreatePresentationParams{{Kind: "vr", Projection: "equirectangular_180",
				StereoLayout: "side_by_side", EyeOrder: "left_first", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{
					{BlobID: blob["h264.mp4"], Label: "H.264", Container: "mp4", VideoCodec: "h264", AudioCodec: "aac",
						Width: 4096, Height: 2048, Bitrate: 40_000_000, DurationMS: 60_000},
					{BlobID: blob["hevc.mp4"], Label: "HEVC", Container: "mp4", VideoCodec: "hevc", AudioCodec: "aac",
						Width: 8192, Height: 4096, Bitrate: 60_000_000, DurationMS: 60_000},
				}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return openedScene{database: database, jobs: &recordingNominalFrameRates{Service: service},
		sceneID: graph.Scene.ID, h264Blob: blob["h264.mp4"]}
}
