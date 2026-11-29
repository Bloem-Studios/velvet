package pluginretirement

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstalledPluginInventoryHasOneExecutableDispositionPerBehavior(t *testing.T) {
	report := Report()
	if report.Version != "1" || report.StashRuntimeRequired || len(report.Behaviors) < 15 {
		t.Fatalf("retirement contract is incomplete: %#v", report)
	}
	requiredPackages := []string{
		"babepediaGalleryScraper", "CommunityScriptsUILibrary", "externalLinksEnhanced",
		"extraPerformerInfo", "performerGallery", "performerSceneCompare",
		"performerStashboxUrlToID", "stashdb-performer-gallery", "StashInteractiveTools",
		"stashPerformerMatchScrape", "stashTagPerformerImage", "timestampTrade", "TPDBMarkers",
		"porngals4-gallery", "date-parser", "filename-parser", "path-parser", "title-from-filename",
		"default-data-for-path", "duplicate-marker-detector", "phash-duplicate-tagger",
		"scene-marker-tags-to-scene", "scene-cover-cropper", "set-scene-cover", "extended-stats",
		"tag-graph", "stash-batch-result-toggle", "stash-userscript-library", "userscript-functions",
		"cropper-js", "github-scraper-checker",
	}
	seenIDs := map[string]bool{}
	seenPackages := map[string]bool{}
	for _, behavior := range report.Behaviors {
		if behavior.ID == "" || seenIDs[behavior.ID] {
			t.Fatalf("behavior identity must be unique: %q", behavior.ID)
		}
		seenIDs[behavior.ID] = true
		if behavior.Disposition != "native" && behavior.Disposition != "extension" && behavior.Disposition != "retired" {
			t.Fatalf("behavior %s has unknown disposition %q", behavior.ID, behavior.Disposition)
		}
		if behavior.Replacement == "" || behavior.Verification == "" || len(behavior.OperationIDs) == 0 {
			t.Fatalf("behavior %s lacks an operator replacement/proof path", behavior.ID)
		}
		for _, packageID := range behavior.ObservedPackages {
			seenPackages[packageID] = true
		}
	}
	for _, packageID := range requiredPackages {
		if !seenPackages[packageID] {
			t.Errorf("installed package %s has no disposition", packageID)
		}
	}
	if len(seenPackages) != len(requiredPackages) {
		t.Fatalf("inventory is not exact: got %d packages, want %d", len(seenPackages), len(requiredPackages))
	}
}

func TestReportReturnsAnImmutableSnapshot(t *testing.T) {
	first := Report()
	first.Behaviors[0].ID = "mutated"
	first.Behaviors[0].ObservedPackages[0] = "mutated"
	first.Behaviors[0].OperationIDs[0] = "mutated"
	second := Report()
	if second.Behaviors[0].ID == "mutated" || second.Behaviors[0].ObservedPackages[0] == "mutated" ||
		second.Behaviors[0].OperationIDs[0] == "mutated" {
		t.Fatal("callers can mutate the embedded retirement report")
	}
}

func TestStashDisabledManifestReferencesPublishedVelvetOperations(t *testing.T) {
	openAPIPath := filepath.Join("..", "..", "api", "openapi.yaml")
	openAPI, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	contract := string(openAPI)
	for _, behavior := range Report().Behaviors {
		for _, operationID := range behavior.OperationIDs {
			if !strings.Contains(contract, "operationId: "+operationID) {
				t.Errorf("behavior %s references unpublished operation %s", behavior.ID, operationID)
			}
		}
	}
}
