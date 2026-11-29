package demo

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/inspector"
	"github.com/Velvet-Project/velvet-server/internal/scanner"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const demoSourceName = "Rights-cleared demo corpus"

type BootstrapConfig struct {
	DatabaseDSN        string
	DataRoot           string
	ManifestPath       string
	CorpusRoot         string
	FFprobePath        string
	FFprobeConcurrency int
	FFprobeTimeout     time.Duration
	Timeout            time.Duration
}

type BootstrapResult struct {
	CorpusID   string `json:"corpusId"`
	LibraryID  string `json:"libraryId"`
	SourceID   string `json:"sourceId"`
	ScanID     string `json:"scanId"`
	AssetCount int    `json:"assetCount"`
}

func Bootstrap(ctx context.Context, configuration BootstrapConfig) (BootstrapResult, error) {
	if err := validateBootstrapConfig(configuration); err != nil {
		return BootstrapResult{}, err
	}
	manifest, err := LoadManifest(configuration.ManifestPath)
	if err != nil {
		return BootstrapResult{}, err
	}
	verified, err := VerifyCorpus(ctx, manifest, configuration.CorpusRoot)
	if err != nil {
		return BootstrapResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, configuration.Timeout)
	defer cancel()
	database, err := storage.Open(ctx, storage.Config{DSN: configuration.DatabaseDSN})
	if err != nil {
		return BootstrapResult{}, fmt.Errorf("open isolated demo database: %w", err)
	}
	defer database.Close()

	library, source, err := ensureIsolatedCatalog(ctx, database, manifest, configuration.CorpusRoot)
	if err != nil {
		return BootstrapResult{}, err
	}
	inspectionService := inspector.New(database, inspector.Config{Path: configuration.FFprobePath,
		Concurrency: configuration.FFprobeConcurrency, Timeout: configuration.FFprobeTimeout})
	defer inspectionService.Close()
	scanService := scanner.New(database)
	scanService.SetInspectionNotifier(inspectionService)
	defer scanService.Close()
	job, _, err := scanService.Start(ctx, library.ID)
	if err != nil {
		return BootstrapResult{}, fmt.Errorf("start deterministic demo scan: %w", err)
	}
	job, err = waitForDemoScan(ctx, scanService, library.ID, job.ID)
	if err != nil {
		return BootstrapResult{}, err
	}
	locations, err := waitForDemoInspections(ctx, database, library.ID, len(manifest.Assets))
	if err != nil {
		return BootstrapResult{}, err
	}
	if err := verifyCatalogLocations(manifest, locations); err != nil {
		return BootstrapResult{}, err
	}
	page, err := database.ListScenesPage(ctx, storage.ListScenesPageParams{LibraryID: library.ID, Limit: maxAssets})
	if err != nil {
		return BootstrapResult{}, fmt.Errorf("list bootstrapped demo scenes: %w", err)
	}
	if len(page.Items) != verified.AssetCount || page.Total != int64(verified.AssetCount) {
		return BootstrapResult{}, fmt.Errorf("demo catalog contains %d scenes; expected %d", len(page.Items), verified.AssetCount)
	}
	if err := verifyCatalogSemantics(ctx, database, manifest, page.Items); err != nil {
		return BootstrapResult{}, err
	}
	return BootstrapResult{CorpusID: manifest.CorpusID, LibraryID: library.ID, SourceID: source.ID,
		ScanID: job.ID, AssetCount: verified.AssetCount}, nil
}

func validateBootstrapConfig(configuration BootstrapConfig) error {
	dataRoot := filepath.Clean(configuration.DataRoot)
	if !config.DemoDatabaseDSN(dataRoot, configuration.DatabaseDSN) {
		return errors.New("demo bootstrap requires its dedicated PostgreSQL database, reached through the socket inside the demo data root")
	}
	if !filepath.IsAbs(filepath.Clean(configuration.ManifestPath)) ||
		!filepath.IsAbs(filepath.Clean(configuration.CorpusRoot)) {
		return errors.New("demo bootstrap manifest and corpus root must be absolute")
	}
	if strings.TrimSpace(configuration.FFprobePath) == "" || configuration.FFprobeConcurrency < 1 ||
		configuration.FFprobeConcurrency > 4 || configuration.FFprobeTimeout <= 0 ||
		configuration.FFprobeTimeout > 2*time.Minute {
		return errors.New("demo bootstrap FFprobe limits are invalid")
	}
	if configuration.Timeout <= 0 || configuration.Timeout > 30*time.Minute {
		return errors.New("demo bootstrap timeout must be between zero and 30 minutes")
	}
	return nil
}

func ensureIsolatedCatalog(ctx context.Context, database *storage.Database, manifest Manifest,
	corpusRoot string) (storage.Library, storage.LibrarySource, error) {
	libraries, err := database.ListLibraries(ctx)
	if err != nil {
		return storage.Library{}, storage.LibrarySource{}, fmt.Errorf("list demo libraries: %w", err)
	}
	if len(libraries) != 1 || libraries[0].ID != storage.DefaultLibraryID {
		return storage.Library{}, storage.LibrarySource{}, errors.New("demo database is not isolated or contains non-demo libraries")
	}
	library := libraries[0]
	if library.Name != manifest.LibraryName {
		library, err = database.UpdateLibrary(ctx, library.ID, storage.CreateLibraryParams{Name: manifest.LibraryName})
		if err != nil {
			return storage.Library{}, storage.LibrarySource{}, fmt.Errorf("name demo library: %w", err)
		}
	}
	sources, err := database.ListLibrarySourcesByLibrary(ctx, library.ID)
	if err != nil {
		return storage.Library{}, storage.LibrarySource{}, fmt.Errorf("list demo sources: %w", err)
	}
	if len(sources) > 1 {
		return storage.Library{}, storage.LibrarySource{}, errors.New("demo database contains unexpected library sources")
	}
	root := filepath.Clean(corpusRoot)
	if len(sources) == 1 {
		source := sources[0]
		if source.Name != demoSourceName || source.Kind != storage.LibrarySourceKindFilesystem ||
			filepath.Clean(source.Locator) != root || !source.Enabled || source.Writable {
			return storage.Library{}, storage.LibrarySource{}, errors.New("existing demo source does not match the isolated read-only corpus")
		}
		return library, source, nil
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: demoSourceName, Kind: storage.LibrarySourceKindFilesystem, Locator: root, Enabled: true, Writable: false})
	if err != nil {
		return storage.Library{}, storage.LibrarySource{}, fmt.Errorf("create demo source: %w", err)
	}
	return library, source, nil
}

func waitForDemoScan(ctx context.Context, service *scanner.Service, libraryID, scanID string) (storage.ScanJob, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		job, err := service.Get(ctx, libraryID, scanID)
		if err != nil {
			return storage.ScanJob{}, fmt.Errorf("read demo scan: %w", err)
		}
		switch job.Status {
		case storage.ScanJobCompleted:
			return job, nil
		case storage.ScanJobFailed, storage.ScanJobCancelled:
			return storage.ScanJob{}, fmt.Errorf("demo scan ended as %s", job.Status)
		}
		select {
		case <-ctx.Done():
			return storage.ScanJob{}, fmt.Errorf("wait for demo scan: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func waitForDemoInspections(ctx context.Context, database *storage.Database, libraryID string,
	expected int) ([]storage.FileLocation, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		locations, err := database.ListFileLocations(ctx, libraryID)
		if err != nil {
			return nil, fmt.Errorf("list demo media inspections: %w", err)
		}
		completed := len(locations) == expected
		for _, location := range locations {
			if location.Inspection.Status == storage.InspectionFailed {
				return nil, fmt.Errorf("demo media inspection failed for a licensed asset")
			}
			completed = completed && location.Inspection.Status == storage.InspectionCompleted
		}
		if completed {
			return locations, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for demo media inspections: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func verifyCatalogLocations(manifest Manifest, locations []storage.FileLocation) error {
	assets := make(map[string]Asset, len(manifest.Assets))
	for _, asset := range manifest.Assets {
		assets[asset.RelativePath] = asset
	}
	if len(locations) != len(assets) {
		return fmt.Errorf("demo source contains %d cataloged files; expected %d", len(locations), len(assets))
	}
	for _, location := range locations {
		asset, exists := assets[filepath.ToSlash(location.RelativePath)]
		if !exists || location.Size != asset.Bytes || !location.Available {
			return fmt.Errorf("demo catalog location is not declared by the rights manifest")
		}
	}
	return nil
}

func verifyCatalogSemantics(ctx context.Context, database *storage.Database, manifest Manifest,
	scenes []storage.Scene) error {
	assets := make(map[string]Asset, len(manifest.Assets))
	for _, asset := range manifest.Assets {
		assets[asset.SHA256] = asset
	}
	matched := make(map[string]struct{}, len(assets))
	for _, scene := range scenes {
		graph, err := database.GetCanonicalSceneGraph(ctx, scene.ID)
		if err != nil {
			return fmt.Errorf("load bootstrapped demo scene: %w", err)
		}
		for _, edition := range graph.Editions {
			for _, presentation := range edition.Presentations {
				for _, rendition := range presentation.Renditions {
					asset, exists := assets[rendition.Availability.SHA256]
					if !exists {
						continue
					}
					if _, duplicate := matched[asset.ID]; duplicate {
						return errors.New("demo asset produced duplicate canonical renditions")
					}
					expectedKind := asset.Presentation.Kind
					if expectedKind == "vr180" {
						expectedKind = "vr"
					}
					if presentation.Presentation.Kind != expectedKind ||
						presentation.Presentation.Projection != asset.Presentation.Projection ||
						presentation.Presentation.StereoLayout != asset.Presentation.StereoLayout {
						return fmt.Errorf("demo asset %q canonical presentation does not match its rights manifest", asset.ID)
					}
					expectedSubtitle := ""
					if len(asset.Captions) != 0 {
						expectedSubtitle = asset.Captions[0].Format
					}
					if rendition.Rendition.SubtitleCodec != expectedSubtitle {
						return fmt.Errorf("demo asset %q canonical subtitle codec %q does not match manifest %q",
							asset.ID, rendition.Rendition.SubtitleCodec, expectedSubtitle)
					}
					matched[asset.ID] = struct{}{}
				}
			}
		}
	}
	if len(matched) != len(assets) {
		return fmt.Errorf("demo catalog matched %d manifest assets; expected %d", len(matched), len(assets))
	}
	return nil
}
