package jobs

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/processing"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Bloem: provider artwork runs through disk stall; other background thumbnails still wait for any stall.
func TestBloemProviderArtworkRunsThroughDiskStall(t *testing.T) {
	service, err := New(policyRepository{assets: map[string]storage.GeneratedAsset{
		"scene-cover":   {ID: "scene-cover", Type: "thumbnail", Parameters: json.RawMessage(`{"recipeVersion":"provider-scene-cover-v1"}`)},
		"portrait":      {ID: "portrait", Type: "thumbnail", Parameters: json.RawMessage(`{"recipeVersion":"provider-portrait-v1"}`)},
		"studio-logo":   {ID: "studio-logo", Type: "thumbnail", Parameters: json.RawMessage(`{"recipeVersion":"provider-studio-logo-v2"}`)},
		"frame-cover":   {ID: "frame-cover", Type: "thumbnail", Parameters: json.RawMessage(`{"recipeVersion":"scene-cover-v1"}`)},
		"preview":       {ID: "preview", Type: string(storage.SeekAssetPreview)},
		"no-parameters": {ID: "no-parameters", Type: "thumbnail", Parameters: json.RawMessage(`not json`)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]admissionRule{
		"scene-cover":   admitThroughDiskStall,
		"portrait":      admitThroughDiskStall,
		"studio-logo":   admitThroughDiskStall,
		"frame-cover":   admitWhenResourcesAllow,
		"preview":       admitWhenResourcesAllow,
		"no-parameters": admitWhenResourcesAllow,
	} {
		t.Run(id, func(t *testing.T) {
			job := storage.Job{Type: storage.JobTypeGeneratedAsset,
				RequestJSON: requestJSON(t, map[string]any{"assetId": id, "interactive": false})}
			plan := service.planRun(context.Background(), job)
			if plan.admission != want {
				t.Fatalf("admission = %d, want %d (lane %d)", plan.admission, want, plan.lane)
			}
			if (want == admitThroughDiskStall) != (plan.lane == laneBloemProviderArtwork) {
				t.Fatalf("lane = %d, want the provider artwork lane only for provider artwork", plan.lane)
			}
			if want == admitThroughDiskStall && plan.work != processing.Metadata {
				t.Fatalf("provider artwork work = %s, want metadata (no permit)", plan.work)
			}
			if want != admitThroughDiskStall && plan.work == processing.Metadata {
				t.Fatalf("other asset took no permit")
			}
		})
	}
	interactive := storage.Job{Type: storage.JobTypeGeneratedAsset,
		RequestJSON: requestJSON(t, map[string]any{"assetId": "scene-cover", "interactive": true})}
	if plan := service.planRun(context.Background(), interactive); plan.admission != admitImmediately {
		t.Fatalf("interactive provider artwork admission = %d, want immediate", plan.admission)
	}
}

func TestBloemProviderArtworkIsNotBackgroundMedia(t *testing.T) {
	if backgroundAssetLane(laneBloemProviderArtwork) {
		t.Fatal("provider artwork lane counted as background media")
	}
	if !backgroundAssetLane(laneGeneratedAsset) {
		t.Fatal("the background lane stopped counting as background media")
	}
}
