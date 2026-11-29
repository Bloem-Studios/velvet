package metadata_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// storedFingerprintRepository answers scene fingerprints from real storage, so
// the provider request is built from what the scene query actually selects.
type storedFingerprintRepository struct {
	*providerRepositoryStub
	database *storage.Database
}

func (repository storedFingerprintRepository) ListSceneMediaFingerprints(ctx context.Context, sceneID string,
	limit int) ([]storage.MediaFingerprint, error) {
	return repository.database.ListSceneMediaFingerprints(ctx, sceneID, limit)
}

// seedStoredSceneFingerprints stores one scene over blobCount blobs, each with
// current OSHash, MD5 and pHash plus a superseded pHash, one blob referenced by
// two renditions, and one extra blob holding only a superseded pHash. It
// returns the scene and the provider groups every eligible blob should send,
// in blob order.
func seedStoredSceneFingerprints(t *testing.T, blobCount int) (*storage.Database, string, [][]extensions.MetadataFetchFingerprint) {
	t.Helper()
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Fingerprint groups"})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	now := time.Now().UTC()
	files := []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID, RelativePath: "legacy.mp4",
		SHA256: fmt.Sprintf("%064x", 0xffff), Size: 100, ModifiedAt: now, ObservedAt: now}}
	for index := range blobCount {
		files = append(files, storage.ObservedFile{LibraryID: library.ID, SourceID: source.ID,
			RelativePath: fmt.Sprintf("part-%03d.mp4", index), SHA256: fmt.Sprintf("%064x", index+1),
			Size: 100, ModifiedAt: now, ObservedAt: now, Fingerprints: []storage.MediaFingerprintInput{
				{Algorithm: storage.FingerprintOSHash, AlgorithmVersion: storage.FingerprintOSHashVersion,
					Value: fmt.Sprintf("%016x", index+1)},
				{Algorithm: storage.FingerprintMD5, AlgorithmVersion: storage.FingerprintMD5Version,
					Value: fmt.Sprintf("%032x", index+1)},
			}})
	}
	if err := database.CommitObservedFiles(ctx, files); err != nil {
		t.Fatalf("observe files: %v", err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil || len(locations) != len(files) {
		t.Fatalf("list locations = %d, %v", len(locations), err)
	}
	type blobGroup struct {
		blobID string
		group  []extensions.MetadataFetchFingerprint
	}
	groups := []blobGroup{}
	renditions := []storage.CreateRenditionParams{}
	for index, location := range locations {
		inputs := []storage.MediaFingerprintInput{{Algorithm: storage.FingerprintStashVideoPHash,
			AlgorithmVersion: "stash-v0.30.0-exact-v1", Value: "ff", DurationMS: 60_000}}
		if location.RelativePath != "legacy.mp4" {
			phash := strconv.FormatUint(uint64(index+1)<<40|0xabc, 16)
			inputs = append(inputs, storage.MediaFingerprintInput{Algorithm: storage.FingerprintStashVideoPHash,
				AlgorithmVersion: storage.FingerprintPHashVersion, Value: phash, DurationMS: 60_000})
			stored, err := database.ListMediaFingerprints(ctx, location.BlobID)
			if err != nil || len(stored) != 2 {
				t.Fatalf("list observed fingerprints = %#v, %v", stored, err)
			}
			// md5 < oshash < phash: the stored algorithm order.
			groups = append(groups, blobGroup{blobID: location.BlobID, group: []extensions.MetadataFetchFingerprint{
				{Hash: stored[0].Value, Algorithm: "MD5"}, {Hash: stored[1].Value, Algorithm: "OSHASH"},
				{Hash: phash, Algorithm: "PHASH"}}})
		}
		if err := database.UpsertMediaFingerprints(ctx, location.BlobID, inputs); err != nil {
			t.Fatalf("upsert pHash: %v", err)
		}
		renditions = append(renditions, storage.CreateRenditionParams{BlobID: location.BlobID, Label: location.RelativePath})
	}
	slices.SortFunc(groups, func(a, b blobGroup) int {
		switch {
		case a.blobID < b.blobID:
			return -1
		case a.blobID > b.blobID:
			return 1
		}
		return 0
	})
	presentation := func(values []storage.CreateRenditionParams) []storage.CreatePresentationParams {
		return []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear", StereoLayout: "mono",
			EyeOrder: "not_applicable", FlatViewMode: "native", Renditions: values}}
	}
	graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: library.ID, Title: "Many parts", Editions: []storage.CreateEditionParams{
			{Name: "Original", Presentations: presentation(renditions)},
			{Name: "Alternate", Presentations: presentation([]storage.CreateRenditionParams{
				{BlobID: groups[0].blobID, Label: "Duplicate"}})},
		}})
	if err != nil {
		t.Fatalf("create scene: %v", err)
	}
	expected := make([][]extensions.MetadataFetchFingerprint, 0, len(groups))
	for _, group := range groups {
		expected = append(expected, group.group)
	}
	return database, graph.Scene.ID, expected
}

func pluginFingerprintRequest(t *testing.T, blobCount int) ([][]extensions.MetadataFetchFingerprint,
	[][]extensions.MetadataFetchFingerprint) {
	t.Helper()
	database, sceneID, expected := seedStoredSceneFingerprints(t, blobCount)
	stub := pluginRepository()
	stub.provider.IncludeFingerprints = true
	stub.entity.Entity.ID = sceneID
	plugins := readyPlugin()
	plugins.result = extensions.MetadataProviderResult{Outcome: extensions.MetadataOutcomeNoMatch}
	service := metadata.New(storedFingerprintRepository{providerRepositoryStub: stub, database: database},
		metadata.Config{Secrets: secretResolverStub{}, Plugins: plugins})
	_, _ = service.Run(context.Background(), "provider-1", sceneID, "operator-1")
	if len(plugins.calls) != 1 {
		t.Fatalf("plugin was invoked %d times", len(plugins.calls))
	}
	return plugins.calls[0].Request.Entity.Fingerprints, expected
}

func TestPluginReceivesCompleteFingerprintGroupsForAManyRowScene(t *testing.T) {
	// 30 blobs carry 120 stored rows: well past 64 rows, well under 64 groups.
	got, expected := pluginFingerprintRequest(t, 30)
	if len(expected) != 30 || !slices.EqualFunc(got, expected, slices.Equal) {
		t.Fatalf("plugin fingerprint groups = %d %v, want %d %v", len(got), got, len(expected), expected)
	}
}

func TestPluginReceivesExactlySixtyFourCompleteGroupsForAManyBlobScene(t *testing.T) {
	got, expected := pluginFingerprintRequest(t, 70)
	if len(got) != 64 || !slices.EqualFunc(got, expected[:64], slices.Equal) {
		t.Fatalf("plugin fingerprint groups = %d %v, want the first 64 of %v", len(got), got, expected)
	}
}

func TestPluginFingerprintGroupsForASceneThatFitsAreUnchanged(t *testing.T) {
	// Five blobs store 21 rows, which the old 64-row bound already returned in
	// full; the groups sent are every current hash of every blob, in blob
	// order, exactly as before.
	got, expected := pluginFingerprintRequest(t, 5)
	if !slices.EqualFunc(got, expected, slices.Equal) {
		t.Fatalf("plugin fingerprint groups = %v, want %v", got, expected)
	}
}

func TestBuiltInProviderReceivesFortyCompleteFingerprintGroups(t *testing.T) {
	database, sceneID, expected := seedStoredSceneFingerprints(t, 70)
	var requestBody struct {
		MediaFingerprints [][]extensions.MetadataFetchFingerprint `json:"mediaFingerprints"`
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if err := json.NewDecoder(request.Body).Decode(&requestBody); err != nil {
			t.Errorf("decode provider request: %v", err)
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"claims":[{"field":"name","value":"Resolved","evidence":{},"confidence":0.9,"authority":30,"observedAt":"2026-08-10T12:00:00Z"}]}`))
	}))
	defer server.Close()
	stub := &providerRepositoryStub{
		provider: storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1", Key: "bounded", Version: "1",
			Endpoint: server.URL, Enabled: true, OutboundEnabled: true, IncludeFingerprints: true,
			AllowedFields: []string{"name"}, Timeout: time.Second, MaxResultBytes: 1024},
		entity: storage.CatalogEntityGraph{Entity: storage.CatalogEntity{ID: sceneID, LibraryID: "library-1",
			Kind: "scene", Name: "Many parts"}},
	}
	service := metadata.New(storedFingerprintRepository{providerRepositoryStub: stub, database: database},
		metadata.Config{HTTPClient: server.Client(), Secrets: secretResolverStub{}})
	if _, err := service.Run(context.Background(), "provider-1", sceneID, "operator-1"); err != nil {
		t.Fatalf("built-in provider run: %v", err)
	}
	if !slices.EqualFunc(requestBody.MediaFingerprints, expected[:40], slices.Equal) {
		t.Fatalf("built-in fingerprint groups = %d %v, want the first 40 of %v",
			len(requestBody.MediaFingerprints), requestBody.MediaFingerprints, expected)
	}
}
