package jobs

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// bloemProviderArtworkWork is the processing kind provider artwork waits for: no permit of the budget.
const bloemProviderArtworkWork = processing.Metadata

// Bloem: provider artwork runs through disk stall.
//
// A thumbnail made from an image a metadata provider supplied (a scene cover,
// performer portrait or studio logo from StashDB, ThePornDB or TMDB) reads one
// small image Velvet already stored, never the library's media. Upstream holds
// it, like every background asset, while the container reports any resource
// stall; a long scan of a network share keeps the io stall high for days, so
// on CT192 21,019 scene covers stayed pending behind the Scenes scan
// (2026-12-01). These jobs now take the admission provider lookups have
// (admitThroughDiskStall): they still wait for memory pressure, but run
// through disk and CPU stall. Nor do they take a Generation permit: the scan's
// hashing holds most of the budget and the rest goes to previews and sprites,
// so after the admission fix they still trickled at a few a minute. Like
// provider lookups they take the Metadata kind, which holds no permit of the
// budget (the background pause still applies); the generated-asset lane's
// workers (VELVET_GENERATED_ASSET_WORKERS) bound how many run at once.

// bloemProviderArtworkThroughDiskStall reports whether a background generated
// asset job makes provider artwork, and so may run through disk stall.
func (service *Service) bloemProviderArtworkThroughDiskStall(ctx context.Context, job storage.Job, plan runPlan) bool {
	if job.Type != storage.JobTypeGeneratedAsset || plan.lane != laneGeneratedAsset ||
		plan.admission != admitWhenResourcesAllow {
		return false
	}
	var request struct {
		AssetID string `json:"assetId"`
	}
	if json.Unmarshal(job.RequestJSON, &request) != nil || request.AssetID == "" {
		return false
	}
	asset, err := service.repository.GetGeneratedAsset(ctx, job.LibraryID, request.AssetID)
	if err != nil || asset.Type != "thumbnail" {
		return false
	}
	return bloemProviderArtworkRecipe(asset.Parameters)
}

// bloemProviderArtworkRecipe reports whether thumbnail parameters name a
// provider artwork recipe (provider-scene-cover-v1, provider-portrait-v1,
// provider-studio-logo-v2, provider-studio-mark-v1, ...).
func bloemProviderArtworkRecipe(parameters json.RawMessage) bool {
	var thumbnail struct {
		RecipeVersion string `json:"recipeVersion"`
	}
	if json.Unmarshal(parameters, &thumbnail) != nil {
		return false
	}
	return strings.HasPrefix(thumbnail.RecipeVersion, "provider-")
}
