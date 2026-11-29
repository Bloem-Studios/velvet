// Package stashparity proves that Velvet's stored fingerprints equal the ones
// a pinned Stash release computes for the same bytes.
//
// It is test and operator tooling only. It never changes how a fingerprint is
// computed: the Velvet side runs the production scanner (with compatibility
// MD5 enabled), inspector, fingerprint asset request, and generated-asset
// service against a throwaway PostgreSQL database, then reads back what storage
// recorded. Media is read in place and never written.
package stashparity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/hwgraph"
	"github.com/Velvet-Project/velvet-server/internal/inspector"
	"github.com/Velvet-Project/velvet-server/internal/scanner"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// VelvetConfig selects the media runtime the Velvet pipeline uses.
type VelvetConfig struct {
	FFmpegPath, FFprobePath string
	// DatabaseDSN names the PostgreSQL database the run records into. It
	// must be a database of the run's own, empty or freshly migrated; the
	// caller creates and drops it.
	DatabaseDSN string
	// WorkRoot holds the generated assets. It must be
	// outside the media root. Empty uses a new temporary directory.
	WorkRoot string
	// Workers bounds concurrent pHash generations. Zero uses two, the
	// production default.
	Workers int
	// Timeout bounds the whole run. Zero uses one hour.
	Timeout time.Duration
	// BackgroundDevice pins pHash decoding to one device, as
	// VELVET_BACKGROUND_HARDWARE_DEVICE does; the zero value pins nothing.
	BackgroundDevice hwgraph.DeviceSelector
	// HardwareVerification decodes pHashes on the GPU without the measured
	// speed rule (generatedassets.Config.HardwareVerification), so a parity
	// run exercises the GPU path itself. Every value is still confirmed in
	// software on its own source.
	HardwareVerification bool
}

// StoredFingerprint is one fingerprint exactly as Velvet's storage returned it.
type StoredFingerprint struct {
	Algorithm  string `json:"algorithm"`
	Version    string `json:"version"`
	Value      string `json:"value"`
	DurationMS int64  `json:"durationMs,omitempty"`
}

// PHashAttempt is one recorded pHash generation attempt.
type PHashAttempt struct {
	Executor  string `json:"executor"`
	Status    string `json:"status"`
	ErrorCode string `json:"errorCode,omitempty"`
}

// VelvetFile is what Velvet stored for one media file.
type VelvetFile struct {
	RelativePath     string              `json:"relativePath"`
	Size             int64               `json:"size"`
	SHA256           string              `json:"sha256"`
	InspectionStatus string              `json:"inspectionStatus"`
	DurationMS       int64               `json:"durationMs"`
	Fingerprints     []StoredFingerprint `json:"fingerprints"`
	PHashAttempts    []PHashAttempt      `json:"phashAttempts,omitempty"`
	PHashError       string              `json:"phashError,omitempty"`
}

// Fingerprint returns the stored value for algorithm at its current version.
func (file VelvetFile) Fingerprint(algorithm storage.FingerprintAlgorithm) (StoredFingerprint, bool) {
	version := map[storage.FingerprintAlgorithm]string{
		storage.FingerprintOSHash: storage.FingerprintOSHashVersion, storage.FingerprintMD5: storage.FingerprintMD5Version,
		storage.FingerprintStashVideoPHash: storage.FingerprintPHashVersion,
	}[algorithm]
	for _, value := range file.Fingerprints {
		if value.Algorithm == string(algorithm) && value.Version == version {
			return value, true
		}
	}
	return StoredFingerprint{}, false
}

// VelvetRun is the outcome of one Velvet pipeline run over a media root.
type VelvetRun struct {
	ScanStatus      string       `json:"scanStatus"`
	ScanError       string       `json:"scanError,omitempty"`
	ScanFailedFiles int64        `json:"scanFailedFiles"`
	Files           []VelvetFile `json:"files"`
	// HardwareReady reports whether the generated-asset service sensed a
	// hardware pHash decoder, so the hardware path ran with its software
	// confirmation.
	HardwareReady bool `json:"hardwareReady"`
}

// RunVelvet scans mediaRoot read-only through Velvet's production pipeline and
// returns every fingerprint storage recorded.
func RunVelvet(ctx context.Context, mediaRoot string, config VelvetConfig) (VelvetRun, error) {
	mediaRoot, err := filepath.Abs(mediaRoot)
	if err != nil {
		return VelvetRun{}, err
	}
	if config.FFmpegPath == "" || config.FFprobePath == "" {
		return VelvetRun{}, errors.New("ffmpeg and ffprobe paths are required")
	}
	if config.DatabaseDSN == "" {
		return VelvetRun{}, errors.New("a throwaway PostgreSQL database is required")
	}
	if config.Timeout <= 0 {
		config.Timeout = time.Hour
	}
	if config.Workers < 1 {
		config.Workers = 2
	}
	ctx, cancel := context.WithTimeout(ctx, config.Timeout)
	defer cancel()
	workRoot := config.WorkRoot
	if workRoot == "" {
		workRoot, err = os.MkdirTemp("", "velvet-stash-parity-*")
		if err != nil {
			return VelvetRun{}, err
		}
		defer os.RemoveAll(workRoot)
	}
	if relative, relErr := filepath.Rel(mediaRoot, workRoot); relErr == nil && filepath.IsLocal(relative) {
		return VelvetRun{}, errors.New("the work root must be outside the media root")
	}
	database, err := storage.Open(ctx, storage.Config{DSN: config.DatabaseDSN})
	if err != nil {
		return VelvetRun{}, fmt.Errorf("open throwaway database: %w", err)
	}
	defer database.Close()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Stash parity"})
	if err != nil {
		return VelvetRun{}, fmt.Errorf("create parity library: %w", err)
	}
	if _, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: mediaRoot, Enabled: true, Writable: false}); err != nil {
		return VelvetRun{}, fmt.Errorf("create read-only parity source: %w", err)
	}

	inspection := inspector.New(database, inspector.Config{Path: config.FFprobePath, Concurrency: 2, Timeout: 2 * time.Minute})
	defer inspection.Close()
	scan := scanner.NewWithOptions(database, scanner.Options{CompatibilityMD5: true})
	scan.SetInspectionNotifier(inspection)
	defer scan.Close()
	job, _, err := scan.Start(ctx, library.ID)
	if err != nil {
		return VelvetRun{}, fmt.Errorf("start scan: %w", err)
	}
	job, err = waitForScan(ctx, scan, library.ID, job.ID)
	if err != nil {
		return VelvetRun{}, err
	}
	run := VelvetRun{ScanStatus: string(job.Status), ScanError: job.ErrorMessage, ScanFailedFiles: job.Counters.FailedFiles}
	locations, err := waitForInspections(ctx, database, library.ID)
	if err != nil {
		return VelvetRun{}, err
	}

	generator := generatedassets.New(database, generatedassets.Config{FFmpegPath: config.FFmpegPath,
		FFprobePath: config.FFprobePath, PersistentRoot: filepath.Join(workRoot, "generated"),
		RuntimeRoot: filepath.Join(workRoot, "runtime"), BackgroundDevice: config.BackgroundDevice,
		HardwareVerification: config.HardwareVerification})
	run.HardwareReady = generator.FingerprintHardwareReady(ctx)
	assets, err := generateFingerprints(ctx, database, generator, library.ID, config.Workers)
	if err != nil {
		return VelvetRun{}, err
	}

	for _, location := range locations {
		file := VelvetFile{RelativePath: filepath.ToSlash(location.RelativePath), Size: location.Size,
			InspectionStatus: string(location.Inspection.Status), DurationMS: location.Inspection.DurationMS}
		blob, err := database.GetPortableBlobReference(ctx, location.BlobID)
		if err != nil {
			return VelvetRun{}, fmt.Errorf("read blob of %s: %w", location.RelativePath, err)
		}
		file.SHA256 = blob.SHA256
		stored, err := database.ListMediaFingerprints(ctx, location.BlobID)
		if err != nil {
			return VelvetRun{}, fmt.Errorf("read fingerprints of %s: %w", location.RelativePath, err)
		}
		for _, value := range stored {
			file.Fingerprints = append(file.Fingerprints, StoredFingerprint{Algorithm: string(value.Algorithm),
				Version: value.AlgorithmVersion, Value: value.Value, DurationMS: value.DurationMS})
		}
		if asset, ok := assets[location.BlobID]; ok {
			file.PHashError = asset.err
			attempts, err := database.ListGeneratedAssetAttempts(ctx, library.ID, asset.id)
			if err != nil {
				return VelvetRun{}, fmt.Errorf("read pHash attempts of %s: %w", location.RelativePath, err)
			}
			for _, attempt := range attempts {
				file.PHashAttempts = append(file.PHashAttempts, PHashAttempt{Executor: attempt.Executor,
					Status: attempt.Status, ErrorCode: attempt.Error.Code})
			}
		}
		run.Files = append(run.Files, file)
	}
	sort.Slice(run.Files, func(i, j int) bool { return run.Files[i].RelativePath < run.Files[j].RelativePath })
	return run, nil
}

type generatedFingerprint struct{ id, err string }

// generateFingerprints requests and runs every pHash asset the library needs,
// the way the job service's fingerprint scheduler does, and returns them by blob.
func generateFingerprints(ctx context.Context, database *storage.Database, generator *generatedassets.Service,
	libraryID string, workers int) (map[string]generatedFingerprint, error) {
	type work struct{ blobID, assetID, jobID string }
	var queue []work
	cursor := ""
	for {
		targets, next, err := database.ListFingerprintGenerationTargetPage(ctx,
			storage.FingerprintTargetPage{LibraryID: libraryID, AfterBlobID: cursor, Limit: 500})
		if err != nil {
			return nil, fmt.Errorf("list fingerprint targets: %w", err)
		}
		for _, target := range targets {
			// Mirrors jobs.Service.scheduleFingerprintTarget.
			interval := storage.FingerprintIntervalMS(target.DurationMS)
			if interval > 120_000 {
				continue
			}
			asset, job, _, err := database.RequestSeekAsset(ctx, target.LibraryID, target.BlobID,
				"stash-compatible-video-phash-"+target.BlobID, storage.SeekAssetParameters{
					RenditionID: target.RenditionID, Kind: storage.SeekAssetFingerprint, IntervalMS: interval,
				})
			if err != nil {
				return nil, fmt.Errorf("request fingerprint for blob %s: %w", target.BlobID, err)
			}
			queue = append(queue, work{blobID: target.BlobID, assetID: asset.ID, jobID: job.ID})
		}
		if next == "" || len(targets) == 0 || next == cursor {
			break
		}
		cursor = next
	}
	results := make(map[string]generatedFingerprint, len(queue))
	var mutex sync.Mutex
	slots := make(chan struct{}, workers)
	var group sync.WaitGroup
	for _, item := range queue {
		group.Add(1)
		go func() {
			defer group.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			result := generatedFingerprint{id: item.assetID}
			background := generatedassets.WithBackgroundMedia(ctx)
			_, err := generator.Run(background, item.assetID, item.jobID)
			// Mirrors the job service: an attempt that ended rather than decode in
			// software after a GPU attempt (an unsupported source on a host with
			// a GPU) is retried once, in software only.
			var runErr *generatedassets.RunError
			if errors.As(err, &runErr) && runErr.SoftwareRetry {
				_, err = generator.Run(generatedassets.WithSoftwareFingerprintRetry(background), item.assetID, item.jobID)
			}
			if err != nil {
				result.err = err.Error()
			}
			mutex.Lock()
			results[item.blobID] = result
			mutex.Unlock()
		}()
	}
	group.Wait()
	return results, ctx.Err()
}

func waitForScan(ctx context.Context, service *scanner.Service, libraryID, scanID string) (storage.ScanJob, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		job, err := service.Get(ctx, libraryID, scanID)
		if err != nil {
			return storage.ScanJob{}, fmt.Errorf("read scan: %w", err)
		}
		switch job.Status {
		case storage.ScanJobCompleted, storage.ScanJobFailed, storage.ScanJobCancelled:
			return job, nil
		}
		select {
		case <-ctx.Done():
			return storage.ScanJob{}, fmt.Errorf("wait for scan: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func waitForInspections(ctx context.Context, database *storage.Database, libraryID string) ([]storage.FileLocation, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		locations, err := database.ListFileLocations(ctx, libraryID)
		if err != nil {
			return nil, fmt.Errorf("list inspected media: %w", err)
		}
		settled := true
		for _, location := range locations {
			status := location.Inspection.Status
			settled = settled && (status == storage.InspectionCompleted || status == storage.InspectionFailed)
		}
		if settled {
			return locations, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for inspections: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}
