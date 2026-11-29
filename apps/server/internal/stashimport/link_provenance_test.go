package stashimport_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/stashimport"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Link provenance: a Stash import's links are manual, and a link
// an operator removes afterwards is not added back by repeating the import or
// by a provider applying the imported scene.
func TestStashImportLinksAreImportedAndARemovalSurvivesReimportAndApply(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Imported Stash"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Migrated media", Kind: storage.LibrarySourceKindFilesystem, Locator: "/media", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, file := range []struct{ path, content string }{{"new/scenes/one.mp4", "one"},
		{"new/scenes/alternate.mp4", "alternate"}} {
		digest := sha256.Sum256([]byte(file.content))
		if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
			RelativePath: file.path, SHA256: hex.EncodeToString(digest[:]), Size: int64(len(file.content)),
			ModifiedAt: now, ObservedAt: now}}); err != nil {
			t.Fatal(err)
		}
	}
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{LibraryID: library.ID,
		Key: "stashdb", Name: "StashDB", Version: "stash-box-v1", Adapter: storage.MetadataProviderAdapterStashBox,
		ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://stashdb.org/graphql",
		AllowedFields: []string{"external_alias", "performers", "studio", "tags"}})
	if err != nil {
		t.Fatal(err)
	}
	service := stashimport.NewService(database)
	request := stashimport.Request{LibraryID: library.ID, DeploymentKey: "old-home", Archive: stashExportFixture(t),
		SourceRemap: map[string]string{"/old/media": source.ID}, PathRemap: map[string]string{"/old/media": "new"}}
	plan, err := service.Plan(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	request.ExpectedDigest = plan.Digest
	if result, err := service.Import(ctx, request); err != nil || !result.Applied {
		t.Fatalf("import = %#v, %v", result, err)
	}
	sceneID, err := database.ResolveExternalAlias(ctx, "stash:old-home:scene", "101")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []storage.CatalogEntityKind{storage.CatalogEntityPerformer, storage.CatalogEntityStudio,
		storage.CatalogEntityTag} {
		sources, err := database.ListSceneLinkSources(ctx, sceneID, kind)
		if err != nil || len(sources) == 0 {
			t.Fatalf("imported %s links = %#v, %v", kind, sources, err)
		}
		for id, source := range sources {
			if source.Kind != storage.SceneLinkSourceImported {
				t.Fatalf("an imported %s link %s is not manual: %#v", kind, id, source)
			}
		}
	}
	tags, err := database.ListSceneCatalogEntities(ctx, sceneID, storage.CatalogEntityTag)
	if err != nil || len(tags) != 1 {
		t.Fatalf("imported tags = %#v, %v", tags, err)
	}
	studios, err := database.ListSceneCatalogEntities(ctx, sceneID, storage.CatalogEntityStudio)
	if err != nil || len(studios) != 1 {
		t.Fatalf("imported studios = %#v, %v", studios, err)
	}
	for _, kind := range []storage.CatalogEntityKind{storage.CatalogEntityTag, storage.CatalogEntityStudio} {
		if err := database.SetSceneCatalogEntities(ctx, sceneID, kind, nil); err != nil {
			t.Fatal(err)
		}
	}
	if repeated, err := service.Import(ctx, request); err != nil || !repeated.Resumed {
		t.Fatalf("repeated import = %#v, %v", repeated, err)
	}
	claim := func(field, value string) storage.ProviderMetadataClaim {
		return storage.ProviderMetadataClaim{Field: field, ValueJSON: json.RawMessage(value),
			EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 50, ObservedAt: time.Now().UTC()}
	}
	if err := database.AccumulateSceneMetadataClaims(ctx, provider.ID, sceneID, []storage.ProviderMetadataClaim{
		claim("tags", `[{"id":"remote-feature","name":"Feature"}]`),
		claim("studio", `{"id":"remote-studio","name":"Studio"}`)}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []storage.CatalogEntityKind{storage.CatalogEntityTag, storage.CatalogEntityStudio} {
		linked, err := database.ListSceneCatalogEntities(ctx, sceneID, kind)
		if err != nil || len(linked) != 0 {
			t.Fatalf("a removed imported %s came back: %#v, %v", kind, linked, err)
		}
	}
	for _, entity := range []storage.CatalogEntity{tags[0], studios[0]} {
		if removed, err := database.SceneLinkRemoved(ctx, sceneID, entity.ID); err != nil || !removed {
			t.Fatalf("removal of %s = %v, %v", entity.Name, removed, err)
		}
	}
}
