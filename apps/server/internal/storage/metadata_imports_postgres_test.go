package storage_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The claimed work is approved when import begins. A later review must leave
// its rejection and refresh deletion authoritative when both calls commit.
func TestPostgresProviderGalleryConcurrentReview(t *testing.T) {
	for _, kind := range []storage.CatalogEntityKind{storage.CatalogEntityPerformer, storage.CatalogEntityStudio} {
		for _, decision := range []string{storage.MetadataMatchUnmatched, storage.MetadataMatchKeepSeparate} {
			t.Run(string(kind)+"/"+decision, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				database, raw := openPostgresConcurrencyFixture(t, ctx)
				library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Concurrent gallery approval"})
				if err != nil {
					t.Fatal(err)
				}
				target, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
					LibraryID: library.ID, Kind: kind, Name: "Gallery target"})
				if err != nil {
					t.Fatal(err)
				}
				provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
					LibraryID: library.ID, Key: "stashdb", Name: "Gallery provider", Version: "1",
					Adapter: storage.MetadataProviderAdapterStashBox, Endpoint: "https://metadata.invalid/graphql",
					AllowedFields: []string{"external_alias", "performer_image_set", "studio_image_set"},
					ImageHosts:    []string{"images.invalid"}, ContentProfile: storage.MetadataContentProfileAdult})
				if err != nil {
					t.Fatal(err)
				}
				provider, err = database.UpdateMetadataProviderPolicy(ctx, provider.ID, storage.UpdateMetadataProviderPolicyParams{
					OutboundEnabled: true, AutoGalleryPull: true, ContentProfile: storage.MetadataContentProfileAdult}, "operator")
				if err != nil {
					t.Fatal(err)
				}
				candidates, err := database.UpsertMetadataMatchCandidates(ctx, provider.ID, target.ID, string(kind),
					[]storage.MetadataMatchCandidateInput{{ExternalID: "identity-1", DisplayName: "Approved target", EvidenceJSON: []byte(`{}`)}}, time.Now().UTC())
				if err != nil || len(candidates) != 1 {
					t.Fatalf("seed candidate: %+v %v", candidates, err)
				}
				if _, err := database.ReviewMetadataMatchCandidate(ctx, provider.ID, candidates[0].ID, storage.MetadataMatchMatched, "approver"); err != nil {
					t.Fatal(err)
				}
				identityField := "performerExternalId"
				if kind == storage.CatalogEntityStudio {
					identityField = "studioExternalId"
				}
				payload, err := json.Marshal(map[string]any{identityField: "identity-1", "galleryExternalId": "gallery-1", "title": "Claimed gallery",
					"images": []map[string]string{{"externalId": "image-1", "url": "https://images.invalid/1.jpg", "rights": "licensed"}}})
				if err != nil {
					t.Fatal(err)
				}
				if err := database.EnqueueProviderImagePull(ctx, storage.ProviderImagePull{ProviderID: provider.ID, EntityID: target.ID,
					EntityKind: string(kind), Actor: "system:metadata-refresh", ImageSetJSON: payload}); err != nil {
					t.Fatal(err)
				}
				claimed, err := database.ClaimDueProviderImagePulls(ctx, time.Now().Add(time.Second), 1, time.Minute)
				if err != nil || len(claimed) != 1 {
					t.Fatalf("claim approved gallery payload: %+v %v", claimed, err)
				}
				var imageSet map[string]json.RawMessage
				if err := json.Unmarshal(claimed[0].ImageSetJSON, &imageSet); err != nil {
					t.Fatal(err)
				}
				params := storage.ProviderGalleryImport{ProviderID: claimed[0].ProviderID, EntityID: claimed[0].EntityID,
					EntityKind: claimed[0].EntityKind, SourceRoot: t.TempDir(), ObservedAt: time.Now().UTC()}
				for field, destination := range map[string]*string{identityField: &params.EntityExternalID,
					"galleryExternalId": &params.GalleryExternalID, "title": &params.Title} {
					if err := json.Unmarshal(imageSet[field], destination); err != nil {
						t.Fatal(err)
					}
				}
				var images []struct{ ExternalID, Rights string }
				if err := json.Unmarshal(imageSet["images"], &images); err != nil || len(images) != 1 {
					t.Fatalf("decode claimed image: %+v %v", images, err)
				}
				// Replace only network/download work with valid tiny file metadata.
				params.Files = []storage.ProviderGalleryFile{{ExternalID: images[0].ExternalID, Rights: images[0].Rights,
					RelativePath: "image.jpg", SHA256: strings.Repeat("a", 64), Size: 10}}
				var refreshCount int
				if err := raw.QueryRowContext(ctx, `SELECT COUNT(*) FROM metadata_provider_refresh_targets WHERE provider_id=$1 AND entity_id=$2`,
					provider.ID, target.ID).Scan(&refreshCount); err != nil || refreshCount != 1 {
					t.Fatalf("approval did not enroll refresh: %d %v", refreshCount, err)
				}
				// First source creation follows approval and precedes all gallery,
				// image, relationship and refresh writes. The trigger only waits.
				release, paused := postgresWriteBarrier(t, ctx, raw, "library_sources", "BEFORE INSERT ON library_sources FOR EACH ROW")
				imported := make(chan error, 1)
				var gallery storage.CatalogGallery
				go func() {
					var err error
					gallery, err = database.ImportProviderGallery(ctx, params)
					imported <- err
				}()
				importPID := paused()
				reviewed := make(chan error, 1)
				go func() {
					_, err := database.ReviewMetadataMatchCandidate(ctx, provider.ID, candidates[0].ID, decision, "distinct-rejector")
					reviewed <- err
				}()
				if postgresCompletedOrBlocked(t, ctx, raw, reviewed, importPID) {
					t.Log("rejection committed while approved import was paused before its first write")
				} else {
					t.Log("review waited for approved import transaction; releasing import")
				}
				release()
				awaitPostgresOperation(t, ctx, imported, "gallery import")
				awaitPostgresOperation(t, ctx, reviewed, "distinct rejection")
				got, err := database.GetMetadataMatchCandidate(ctx, provider.ID, candidates[0].ID)
				if err != nil || got.Status != decision || got.ReviewedBy != "distinct-rejector" || got.ReviewedAt == nil {
					t.Fatalf("both calls committed but rejection lost: %+v %v", got, err)
				}
				graph, err := database.GetCatalogEntityGraph(ctx, target.ID)
				if err != nil || len(graph.Aliases) != 0 {
					t.Fatalf("rejected alias retained: %+v %v", graph.Aliases, err)
				}
				var persisted storage.CatalogGallery
				if gallery.ID == "" {
					// A studio's images are its logo and a stash-box
					// performer's are its portraits, never a gallery:
					// the image keeps the relationship.
					if len(gallery.Items) != 1 {
						t.Fatalf("completed %s import returned no image: %+v", kind, gallery)
					}
					image, err := database.GetCatalogImage(ctx, library.ID, gallery.Items[0].Image.ID)
					if err != nil || len(image.Relationships) != 1 || image.Relationships[0].ID != target.ID {
						t.Fatalf("completed import's historical image/relationship lost: %+v %v", image, err)
					}
					persisted.Relationships = image.Relationships
				} else {
					persisted, err = database.GetCatalogGallery(ctx, library.ID, gallery.ID)
					if err != nil || len(persisted.Items) != 1 || len(persisted.Relationships) != 1 || persisted.Relationships[0].ID != target.ID {
						t.Fatalf("completed import's historical gallery/relationship lost: %+v %v", persisted, err)
					}
				}
				if err := raw.QueryRowContext(ctx, `SELECT COUNT(*) FROM metadata_provider_refresh_targets WHERE provider_id=$1 AND entity_id=$2`,
					provider.ID, target.ID).Scan(&refreshCount); err != nil {
					t.Fatal(err)
				}
				t.Logf("both calls committed: decision=%s actor=%s galleryRelationships=%d refreshTargets=%d",
					got.Status, got.ReviewedBy, len(persisted.Relationships), refreshCount)
				if refreshCount != 0 {
					t.Fatalf("both calls committed but rejected identity was re-enrolled for refresh: %d", refreshCount)
				}
			})
		}
	}
}
