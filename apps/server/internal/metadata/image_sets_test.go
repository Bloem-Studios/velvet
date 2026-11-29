package metadata

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestWebsiteProvidersKeepEveryImageSet(t *testing.T) {
	set := func(gallery string) storage.ProviderMetadataClaim {
		return storage.ProviderMetadataClaim{Field: "performer_image_set", ValueJSON: []byte(`{"performerExternalId":"Riley_Reid",
			"galleryExternalId":"` + gallery + `","title":"t","images":[{"externalId":"babepedia:1","url":"https://www.babepedia.com/pics/a.jpg"}]}`)}
	}
	claims := []storage.ProviderMetadataClaim{set("Riley_Reid:images"), set("babepedia-gallery:1"), set("babepedia-gallery:1")}
	website := storage.MetadataProvider{Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataBabepediaPluginID}
	kind, sets, ok := entityImageSetsFromClaims(website, claims)
	if !ok || kind != storage.CatalogEntityPerformer || len(sets) != 2 {
		t.Fatalf("website sets %d %v", len(sets), ok)
	}
	stashbox := storage.MetadataProvider{Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataStashBoxPluginID}
	if _, sets, _ := entityImageSetsFromClaims(stashbox, claims); len(sets) != 1 {
		t.Fatalf("stash-box keeps the first set only, got %d", len(sets))
	}
}

func TestImagePullDecodesSetsWrapperAndLegacySet(t *testing.T) {
	legacy := []byte(`{"performerExternalId":"a","galleryExternalId":"a:images","title":"t","images":[]}`)
	wrapped := []byte(`{"sets":[{"performerExternalId":"a","galleryExternalId":"g1","title":"t","images":[]},
		{"performerExternalId":"a","galleryExternalId":"g2","title":"t","images":[]}],"continue":true}`)
	if sets, more, err := decodeImagePullSets(legacy); err != nil || len(sets) != 1 || more {
		t.Fatalf("legacy %v %v %v", sets, more, err)
	}
	if sets, more, err := decodeImagePullSets(wrapped); err != nil || len(sets) != 2 || !more {
		t.Fatalf("wrapped %v %v %v", sets, more, err)
	}
}

// recordedImagePulls keeps what queueEntityImagePull enqueues.
type recordedImagePulls struct {
	pulls []storage.ProviderImagePull
}

func (pulls *recordedImagePulls) EnqueueProviderImagePull(_ context.Context, pull storage.ProviderImagePull) error {
	if len(pull.ImageSetJSON) > storage.MaxProviderImagePullSetBytes {
		return fmt.Errorf("image set of %d bytes is over the limit", len(pull.ImageSetJSON))
	}
	pulls.pulls = append(pulls.pulls, pull)
	return nil
}

func (*recordedImagePulls) ClaimDueProviderImagePulls(context.Context, time.Time, int, time.Duration) ([]storage.ProviderImagePull, error) {
	return nil, nil
}

func (*recordedImagePulls) CompleteProviderImagePull(context.Context, string, string, int64) error {
	return nil
}

func (*recordedImagePulls) RetryProviderImagePull(context.Context, string, string, int64, time.Time, string) error {
	return nil
}

func queueingService() (*Service, *recordedImagePulls) {
	pulls := &recordedImagePulls{}
	return &Service{imagePulls: imagePuller{repository: pulls, wake: make(chan struct{}, 1)}}, pulls
}

// imageSetClaim is a performer_image_set claim for gallery with count images
// whose URLs are padded to pad bytes.
func imageSetClaim(t *testing.T, gallery string, count, pad int) storage.ProviderMetadataClaim {
	t.Helper()
	value := providerEntityImageSet{PerformerExternalID: "Riley_Reid", GalleryExternalID: gallery, Title: "t"}
	for index := 0; index < count; index++ {
		value.Images = append(value.Images, providerEntityImage{ExternalID: fmt.Sprintf("%s:%d", gallery, index),
			URL: "https://www.babepedia.com/pics/" + strings.Repeat("a", pad) + fmt.Sprintf("%d.jpg", index)})
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return storage.ProviderMetadataClaim{Field: "performer_image_set", ValueJSON: encoded}
}

func TestWebsiteImagePullQueuesEverySetAndStashBoxKeepsTheLegacyList(t *testing.T) {
	claims := []storage.ProviderMetadataClaim{imageSetClaim(t, "Riley_Reid:images", 1, 0),
		imageSetClaim(t, "babepedia-gallery:1", 1, 0)}
	website := storage.MetadataProvider{ID: "site", Adapter: storage.MetadataProviderAdapterPlugin,
		PluginID: storage.MetadataBabepediaPluginID}
	service, pulls := queueingService()
	if queued, err := service.queueEntityImagePull(context.Background(), website, "performer", "performer-1", claims,
		"system:metadata-refresh", true); err != nil || !queued {
		t.Fatalf("website pull not queued: %v %v", queued, err)
	}
	sets, more, err := decodeImagePullSets(pulls.pulls[0].ImageSetJSON)
	if err != nil || len(sets) != 2 || !more || sets[1].GalleryExternalID != "babepedia-gallery:1" {
		t.Fatalf("website pull = %s", pulls.pulls[0].ImageSetJSON)
	}
	stashbox := storage.MetadataProvider{ID: "stashdb", Adapter: storage.MetadataProviderAdapterPlugin,
		PluginID: storage.MetadataStashBoxPluginID}
	service, pulls = queueingService()
	if queued, err := service.queueEntityImagePull(context.Background(), stashbox, "performer", "performer-1", claims,
		"system:metadata-refresh", false); err != nil || !queued {
		t.Fatalf("stash-box pull not queued: %v %v", queued, err)
	}
	var legacy providerEntityImageSet
	encoded := pulls.pulls[0].ImageSetJSON
	if strings.Contains(string(encoded), `"sets"`) || json.Unmarshal(encoded, &legacy) != nil ||
		legacy.GalleryExternalID != "Riley_Reid:images" {
		t.Fatalf("stash-box pull changed encoding: %s", encoded)
	}
}

func TestWebsiteImagePullOverTheSizeLimitKeepsTheFirstSetsAndContinues(t *testing.T) {
	// Three sets of about 100 KiB each: only the first two fit in one pull.
	claims := []storage.ProviderMetadataClaim{imageSetClaim(t, "Riley_Reid:images", 100, 900),
		imageSetClaim(t, "babepedia-gallery:1", 100, 900), imageSetClaim(t, "babepedia-gallery:2", 100, 900)}
	website := storage.MetadataProvider{ID: "site", Adapter: storage.MetadataProviderAdapterPlugin,
		PluginID: storage.MetadataBabepediaPluginID}
	service, pulls := queueingService()
	if queued, err := service.queueEntityImagePull(context.Background(), website, "performer", "performer-1", claims,
		"system:metadata-refresh", false); err != nil || !queued {
		t.Fatalf("oversized website pull not queued: %v %v", queued, err)
	}
	encoded := pulls.pulls[0].ImageSetJSON
	sets, more, err := decodeImagePullSets(encoded)
	if err != nil || len(encoded) > storage.MaxProviderImagePullSetBytes || len(sets) != 2 || !more ||
		sets[0].GalleryExternalID != "Riley_Reid:images" || sets[1].GalleryExternalID != "babepedia-gallery:1" {
		t.Fatalf("oversized pull kept %d sets (continue=%v, %d bytes): %v", len(sets), more, len(encoded), err)
	}
}
