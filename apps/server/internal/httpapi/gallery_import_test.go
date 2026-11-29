package httpapi_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type galleryImportFixture struct {
	db        *storage.Database
	config    storage.Config
	libraryID string
	params    storage.ProviderGalleryImport
}

func newGalleryImportFixture(t *testing.T, adapter string, pluginIDs ...string) *galleryImportFixture {
	t.Helper()
	ctx := context.Background()
	f := &galleryImportFixture{config: storage.Config{DSN: storagetest.DSN(t)}}
	var err error
	f.db, err = storage.Open(ctx, f.config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Close() })
	library, err := f.db.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Photo collection"})
	if err != nil {
		t.Fatal(err)
	}
	f.libraryID = library.ID
	performer, err := f.db.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: "Fixture performer",
		// Successful imports require the exact current provider identity link.
		Aliases: []storage.CreateCatalogEntityAliasParams{{Namespace: "gallery-test", ExternalID: "performer-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pluginID := ""
	if len(pluginIDs) > 0 {
		pluginID = pluginIDs[0]
	}
	provider, err := f.db.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "gallery-test", Name: "Gallery source", Version: "1", Adapter: adapter, PluginID: pluginID,
		ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://metadata.invalid/gallery",
		SecretReference: "VELVET_METADATA_GALLERY_TEST", AllowedFields: []string{"external_alias", "performer_image_set"},
		ImageHosts: []string{"images.example"}, RequestBudget: 25,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.db.UpdateMetadataProviderPolicy(ctx, provider.ID, storage.UpdateMetadataProviderPolicyParams{
		OutboundEnabled: true, AutoGalleryPull: true, ContentProfile: storage.MetadataContentProfileAdult,
	}, "operator")
	if err != nil {
		t.Fatal(err)
	}
	f.params = storage.ProviderGalleryImport{ProviderID: provider.ID, PerformerEntityID: performer.ID,
		PerformerExternalID: "performer-1", GalleryExternalID: "gallery-1", Title: "Photo set",
		SourceRoot: t.TempDir(), ObservedAt: time.Now().UTC(),
		Files: []storage.ProviderGalleryFile{galleryImportFile("3"), galleryImportFile("1"), galleryImportFile("2")}}
	return f
}

func galleryImportFile(id string) storage.ProviderGalleryFile {
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("photo:"+id)))
	return storage.ProviderGalleryFile{ExternalID: id, RelativePath: "gallery/" + id + ".jpg", SHA256: digest,
		Size: 100, Rights: "licensed", Attribution: "Fixture source"}
}

func (f *galleryImportFixture) routes(t testing.TB) http.Handler {
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		ImageGalleries: f.db,
		Discovery:      f.db,
		Audit:          f.db,
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "admin", Roles: []string{"admin"}}},
	})
	return handler.Routes()
}

func assertImportedSequence(t *testing.T, detail map[string]any, expected []string) {
	t.Helper()
	items := detail["items"].([]any)
	ids := make([]string, len(items))
	for index, value := range items {
		item := value.(map[string]any)
		ids[index] = item["image"].(map[string]any)["identityKey"].(string)
		if item["position"] != float64(index) {
			t.Fatalf("non-contiguous order: %#v", item)
		}
	}
	if !reflect.DeepEqual(ids, expected) {
		t.Fatalf("got order %v, want %v", ids, expected)
	}
}

func TestProviderGalleryRefreshPreservesManualOrderAfterRestart(t *testing.T) {
	f := newGalleryImportFixture(t, storage.MetadataProviderAdapterPerformerGallery)
	ctx := context.Background()
	gallery, err := f.db.ImportProviderGallery(ctx, f.params)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/libraries/" + f.libraryID + "/galleries"
	detail := performJSONRequest(t, f.routes(t), http.MethodGet, base+"/"+gallery.ID, nil, http.StatusOK)
	assertImportedSequence(t, detail, []string{"3", "1", "2"})
	cover := gallery.Items[2].Image.ID
	performJSONRequest(t, f.routes(t), http.MethodPatch, base+"/"+gallery.ID, map[string]any{
		"coverImageId": cover,
		"chapters":     []map[string]any{{"index": 1, "title": "Favorites"}},
		"items": []map[string]any{
			{"imageId": cover, "position": 0, "chapterIndex": 1},
			{"imageId": gallery.Items[0].Image.ID, "position": 1},
			{"imageId": gallery.Items[1].Image.ID, "position": 2},
		},
	}, http.StatusOK)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.db, err = storage.Open(ctx, f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.params.Files = []storage.ProviderGalleryFile{galleryImportFile("1"), galleryImportFile("4"), galleryImportFile("2")}
	for range 2 {
		refreshed, err := f.db.ImportProviderGallery(ctx, f.params)
		if err != nil {
			t.Fatal(err)
		}
		if refreshed.ID != gallery.ID {
			t.Fatal("refresh duplicated gallery")
		}
		detail = performJSONRequest(t, f.routes(t), http.MethodGet, base+"/"+gallery.ID, nil, http.StatusOK)
		assertImportedSequence(t, detail, []string{"2", "1", "4"})
		if detail["coverImageId"] != cover || len(detail["chapters"].([]any)) != 1 ||
			detail["items"].([]any)[0].(map[string]any)["chapterIndex"] != float64(1) {
			t.Fatalf("refresh lost cover or chapters: %#v", detail)
		}
		page := performJSONRequest(t, f.routes(t), http.MethodGet, base, nil, http.StatusOK)
		if page["total"] != float64(1) {
			t.Fatalf("duplicate galleries: %#v", page)
		}
	}
}

func TestExplicitGalleryImportDoesNotEnableAutomaticPulling(t *testing.T) {
	f := newGalleryImportFixture(t, storage.MetadataProviderAdapterStashBox)
	ctx := context.Background()
	_, err := f.db.UpdateMetadataProviderPolicy(ctx, f.params.ProviderID, storage.UpdateMetadataProviderPolicyParams{
		OutboundEnabled: true, ContentProfile: storage.MetadataContentProfileAdult,
	}, "operator")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ImportProviderGallery(ctx, f.params); !errors.Is(err, storage.ErrMetadataProviderInvalid) {
		t.Fatalf("automatic import ignored the saved policy: %v", err)
	}
	f.params.ManualPull = true
	gallery, err := f.db.ImportProviderGallery(ctx, f.params)
	if err != nil || gallery.ItemCount != 3 {
		t.Fatalf("explicit gallery import: %#v, %v", gallery, err)
	}
	provider, err := f.db.GetMetadataProvider(ctx, f.params.ProviderID)
	if err != nil || provider.AutoGalleryPull {
		t.Fatalf("explicit import enabled automatic pulling: %#v, %v", provider, err)
	}
}

func TestGalleryCatalogDistinguishesProviderPhotoSetsFromArtwork(t *testing.T) {
	for _, test := range []struct {
		name, adapter, pluginID, externalID string
		images, galleries                   float64
	}{
		{"photo set", storage.MetadataProviderAdapterPerformerGallery, "", "gallery-1", 3, 1},
		{"profile artwork", storage.MetadataProviderAdapterStashBox, "", "gallery-1", 0, 0},
		{"Babepedia album", storage.MetadataProviderAdapterPlugin, storage.MetadataBabepediaPluginID, "babepedia-gallery:123", 3, 1},
		{"Babepedia profile", storage.MetadataProviderAdapterPlugin, storage.MetadataBabepediaPluginID, "Performer:images", 0, 0},
		{"unrelated provider album key", storage.MetadataProviderAdapterStashBox, "", "babepedia-gallery:123", 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newGalleryImportFixture(t, test.adapter, test.pluginID)
			f.params.GalleryExternalID = test.externalID
			gallery, err := f.db.ImportProviderGallery(context.Background(), f.params)
			if err != nil {
				t.Fatal(err)
			}
			base := "/api/v1/libraries/" + f.libraryID
			routes := f.routes(t)
			for _, kind := range []struct {
				path, searchKind string
				total            float64
			}{
				{"images", "image", test.images}, {"galleries", "gallery", test.galleries},
			} {
				page := performJSONRequest(t, routes, http.MethodGet, base+"/"+kind.path+"?limit=1", nil, http.StatusOK)
				if page["total"] != kind.total {
					t.Errorf("%s total: got %v, want %v", kind.path, page["total"], kind.total)
				}
				seen := len(page["items"].([]any))
				for page["nextCursor"] != nil {
					page = performJSONRequest(t, routes, http.MethodGet, base+"/"+kind.path+"?limit=1&cursor="+page["nextCursor"].(string), nil, http.StatusOK)
					seen += len(page["items"].([]any))
				}
				if float64(seen) != kind.total {
					t.Errorf("%s pagination count: %d", kind.path, seen)
				}
				search := performJSONRequest(t, routes, http.MethodGet, base+"/search?kind="+kind.searchKind, nil, http.StatusOK)
				if float64(len(search["items"].([]any))) != kind.total {
					t.Errorf("%s search leaked/hid items: %#v", kind.path, search)
				}
			}
			stats := performJSONRequest(t, routes, http.MethodGet, base+"/statistics", nil, http.StatusOK)
			if stats["images"] != test.images || stats["galleries"] != test.galleries {
				t.Errorf("classification counts: %#v", stats)
			}
			// Artwork is hidden from media browsing, not erased or made unavailable
			// to existing entity gallery links and authorized artwork selection.
			// A stash-box performer's portraits are its artwork and never a
			// gallery at all; the images stay reachable.
			scoped := performJSONRequest(t, routes, http.MethodGet, base+"/galleries?entityId="+f.params.PerformerEntityID, nil, http.StatusOK)
			if test.adapter == storage.MetadataProviderAdapterStashBox {
				if gallery.ID != "" || scoped["total"] != float64(0) {
					t.Fatalf("stash-box portraits became a performer gallery: %#v", scoped)
				}
			} else {
				if scoped["total"] != float64(1) || scoped["items"].([]any)[0].(map[string]any)["id"] != gallery.ID {
					t.Fatalf("performer galleries must include provider artwork: %#v", scoped)
				}
				performJSONRequest(t, routes, http.MethodGet, base+"/galleries/"+gallery.ID, nil, http.StatusOK)
			}
			performJSONRequest(t, routes, http.MethodGet, base+"/images/"+gallery.Items[0].Image.ID, nil, http.StatusOK)
		})
	}
}

func TestGalleryCatalogExportImportPreservesClassificationAndManualChoices(t *testing.T) {
	// Babepedia's profile set is an artwork gallery; a stash-box performer's
	// portraits are no gallery at all.
	for _, test := range []struct{ adapter, pluginID string }{
		{storage.MetadataProviderAdapterPlugin, storage.MetadataBabepediaPluginID},
		{storage.MetadataProviderAdapterPerformerGallery, ""},
	} {
		adapter, artwork := test.adapter, test.pluginID != ""
		t.Run(adapter+test.pluginID, func(t *testing.T) {
			f := newGalleryImportFixture(t, adapter, test.pluginID)
			gallery, err := f.db.ImportProviderGallery(context.Background(), f.params)
			if err != nil {
				t.Fatal(err)
			}
			base := "/api/v1/libraries/" + f.libraryID
			cover := gallery.Items[2].Image.ID
			performJSONRequest(t, f.routes(t), http.MethodPatch, base+"/galleries/"+gallery.ID, map[string]any{
				"coverImageId": cover, "items": []map[string]any{
					{"imageId": cover, "position": 0},
					{"imageId": gallery.Items[0].Image.ID, "position": 1},
					{"imageId": gallery.Items[1].Image.ID, "position": 2},
				},
			}, http.StatusOK)
			snapshot := performJSONRequest(t, f.routes(t), http.MethodGet, base+"/image-gallery-export", nil, http.StatusOK)
			copyLibrary, err := f.db.CreateLibrary(context.Background(), storage.CreateLibraryParams{Name: "Restored without source locations"})
			if err != nil {
				t.Fatal(err)
			}
			copyBase := "/api/v1/libraries/" + copyLibrary.ID
			performJSONRequest(t, f.routes(t), http.MethodPost, copyBase+"/image-gallery-import", snapshot, http.StatusNoContent)
			copyImages := performJSONRequest(t, f.routes(t), http.MethodGet, copyBase+"/images", nil, http.StatusOK)
			wantImages := float64(3)
			if artwork {
				wantImages = 0
			}
			if copyImages["total"] != wantImages {
				t.Fatalf("metadata-only restore lost image classification: total=%v", copyImages["total"])
			}
			performJSONRequest(t, f.routes(t), http.MethodDelete, base+"/galleries/"+gallery.ID, nil, http.StatusNoContent)
			performJSONRequest(t, f.routes(t), http.MethodPost, base+"/image-gallery-import", snapshot, http.StatusNoContent)
			page := performJSONRequest(t, f.routes(t), http.MethodGet, base+"/galleries", nil, http.StatusOK)
			want := float64(1)
			if artwork {
				want = 0
			}
			if page["total"] != want {
				t.Fatalf("restore lost classification: total=%v", page["total"])
			}
			refreshed, err := f.db.ImportProviderGallery(context.Background(), f.params)
			if err != nil {
				t.Fatal(err)
			}
			detail := performJSONRequest(t, f.routes(t), http.MethodGet, base+"/galleries/"+refreshed.ID, nil, http.StatusOK)
			assertImportedSequence(t, detail, []string{"2", "3", "1"})
			if detail["coverImageId"] != cover {
				t.Fatal("restore/refresh lost manual cover")
			}
		})
	}
}

func TestProviderGalleryRefreshRetainsIntentionalRepeatedImagePositions(t *testing.T) {
	f := newGalleryImportFixture(t, storage.MetadataProviderAdapterPerformerGallery)
	gallery, err := f.db.ImportProviderGallery(context.Background(), f.params)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/libraries/" + f.libraryID + "/galleries/" + gallery.ID
	performJSONRequest(t, f.routes(t), http.MethodPatch, base, map[string]any{"items": []map[string]any{
		{"imageId": gallery.Items[2].Image.ID, "position": 0},
		{"imageId": gallery.Items[0].Image.ID, "position": 1},
		{"imageId": gallery.Items[2].Image.ID, "position": 2},
		{"imageId": gallery.Items[1].Image.ID, "position": 3},
	}}, http.StatusOK)
	for range 2 {
		if _, err := f.db.ImportProviderGallery(context.Background(), f.params); err != nil {
			t.Fatal(err)
		}
		detail := performJSONRequest(t, f.routes(t), http.MethodGet, base, nil, http.StatusOK)
		assertImportedSequence(t, detail, []string{"2", "3", "2", "1"})
	}
}
