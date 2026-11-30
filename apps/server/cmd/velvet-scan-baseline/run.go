package main

import (
	"github.com/Velvet-Project/velvet-server/internal/postgresconn"

	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/application"
	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/pgtest"
)

const (
	adminToken     = "c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1"
	sampleInterval = 100 * time.Millisecond
	// quiesceFor is how long the pipeline must show no unfinished work
	// before a phase that needs a quiet server starts. It is longer than
	// the recovery interval, so work a recovery pass would still schedule
	// (pHash, presentation assets) has had its chance to appear.
	quiesceFor   = recoveryInterval + 1500*time.Millisecond
	drainTimeout = 15 * time.Minute
)

type adminResolver struct{}

func (adminResolver) ResolveIdentity(*http.Request) (httpapi.Principal, error) {
	return httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "scan-baseline", Roles: []string{"admin"}}, nil
}

// harness holds what every repetition shares.
type harness struct {
	ffmpeg, ffprobe   string
	shimDir           string // empty when launches are not counted
	fixtures          fixtureLibrary
	workRoot          string
	cache             string
	keep              bool
	processingMode    string // set through the API before scanning when not empty
	load              *hostLoad
	postgresAdminDSN  string
	logf              func(string, ...any)
	effectiveSettings *settings
}

// repetitionRun is one fresh server, database and library, measured once.
type repetitionRun struct {
	h         *harness
	driver    string
	index     int
	dir       string
	library   string // library directory on disk
	libraryID string
	app       *application.Application
	obs       *observer
	counter   *writeCounter
	sampler   *sampler
	shimLog   string
	md5       bool
	result    repetition
	cleanup   []func()
	dbVersion string
}

func (h *harness) runRepetition(ctx context.Context, driver string, index int) (rep repetition, version string, err error) {
	run := &repetitionRun{h: h, driver: driver, index: index, counter: newWriteCounter(),
		result: repetition{Index: index, Metrics: map[string]float64{}}}
	defer func() {
		for i := len(run.cleanup) - 1; i >= 0; i-- {
			run.cleanup[i]()
		}
	}()
	cpus := runtime.NumCPU()
	sample, _ := sampleLoad()
	run.result.Load.observe(sample, cpus)
	defer func() {
		sample, _ := sampleLoad()
		rep.Load.observe(sample, cpus)
		if h.load != nil {
			h.load.observe(sample, cpus)
		}
	}()
	if err := run.start(ctx); err != nil {
		return repetition{}, "", err
	}
	if err := run.measure(ctx); err != nil {
		return repetition{}, run.dbVersion, err
	}
	return run.result, run.dbVersion, nil
}

func (run *repetitionRun) start(ctx context.Context) error {
	run.dir = filepath.Join(run.h.workRoot, fmt.Sprintf("%s-%d", run.driver, run.index))
	if err := os.RemoveAll(run.dir); err != nil {
		return err
	}
	if err := os.MkdirAll(run.dir, 0o755); err != nil {
		return err
	}
	if !run.h.keep {
		run.cleanup = append(run.cleanup, func() { _ = os.RemoveAll(run.dir) })
	}
	run.library = filepath.Join(run.dir, "library")
	configuration, err := config.Load()
	if err != nil {
		return fmt.Errorf("load server configuration defaults: %w", err)
	}
	for _, name := range []string{"assets", "runtime", "extensions", "metadata-images", "backups", "managed", "playback"} {
		if err := os.MkdirAll(filepath.Join(run.dir, name), 0o700); err != nil {
			return err
		}
	}
	// Reserved for broker policy without opening a listener.
	configuration.HTTPAddress = "127.0.0.1:8080"
	configuration.LogLevel = "error"
	configuration.GeneratedAssetRoot = filepath.Join(run.dir, "assets")
	configuration.RuntimeRoot = filepath.Join(run.dir, "runtime")
	configuration.PlaybackRuntimeRoot = filepath.Join(run.dir, "playback")
	configuration.ExtensionRoot = filepath.Join(run.dir, "extensions")
	configuration.MetadataImageRoot = filepath.Join(run.dir, "metadata-images")
	configuration.BackupRoot = filepath.Join(run.dir, "backups")
	configuration.ManagedMediaRoot = filepath.Join(run.dir, "managed")
	configuration.FaceInferenceModelRoot = filepath.Join(configuration.ManagedMediaRoot, "extension-models", "people-identification")
	configuration.BootstrapDeviceToken = adminToken
	configuration.BootstrapDeviceScopes = []string{"catalog:read", "catalog:write"}
	configuration.FFmpegPath, configuration.FFprobePath = run.h.ffmpeg, run.h.ffprobe
	if run.h.shimDir != "" {
		run.shimLog = filepath.Join(run.dir, "launches.tsv")
		if err := writeShimConfig(run.h.shimDir, run.h.ffmpeg, run.h.ffprobe, run.shimLog); err != nil {
			return err
		}
		configuration.FFmpegPath = filepath.Join(run.h.shimDir, "ffmpeg")
		configuration.FFprobePath = filepath.Join(run.h.shimDir, "ffprobe")
	}
	readDSN, drop, err := createPostgresDatabase(ctx, run.h.postgresAdminDSN, fmt.Sprintf("velvet_scan_baseline_%d", time.Now().UnixNano()))
	if err != nil {
		return err
	}
	run.cleanup = append(run.cleanup, drop)
	name, unregister, err := countingPostgresDSN(readDSN, run.counter)
	if err != nil {
		return err
	}
	run.cleanup = append(run.cleanup, unregister)
	if err := useTracedDatabase(&configuration, readDSN, name); err != nil {
		return fmt.Errorf("server configuration: %w", err)
	}
	run.md5 = configuration.MediaMD5Enabled
	if run.h.effectiveSettings.FingerprintWorkers == 0 {
		s := run.h.effectiveSettings
		s.FingerprintWorkers, s.SoftwareFingerprintWorkers = configuration.FingerprintWorkers, configuration.SoftwareFingerprintWorkers
		s.FFprobeConcurrency, s.GeneratedAssetWorkers, s.SpriteWorkers = configuration.FFprobeConcurrency, configuration.GeneratedAssetWorkers, configuration.SpriteWorkers
		s.MediaMD5Enabled = configuration.MediaMD5Enabled
		s.GeneratedFingerprintTimeMS = configuration.GeneratedFingerprintTimeout.Milliseconds()
	}
	app, err := application.NewWithOptions(ctx, configuration, buildinfo.Info{Version: "scan-baseline"},
		application.Options{IdentityResolver: adminResolver{}})
	if err != nil {
		return fmt.Errorf("start server: %w", err)
	}
	run.app = app
	// Registered after the database drop, so it runs first: the server
	// closes its connections before the database is removed.
	run.cleanup = append(run.cleanup, func() { _ = app.Close() })
	db, err := postgresconn.Open(readDSN)
	if err != nil {
		return errors.New("open the observer's PostgreSQL connection")
	}
	db.SetMaxOpenConns(2)
	run.cleanup = append(run.cleanup, func() { _ = db.Close() })
	run.obs = &observer{db: db}
	if err := db.QueryRowContext(ctx, "SHOW server_version").Scan(&run.dbVersion); err != nil {
		return fmt.Errorf("read database version: %w", err)
	}
	if run.h.processingMode != "" {
		body := `{"paused":false,"mode":` + strconv.Quote(run.h.processingMode) + `}`
		if err := run.call(http.MethodPut, "/api/v1/processing", body, http.StatusOK, nil); err != nil {
			return fmt.Errorf("set processing mode: %w", err)
		}
	}
	// The baseline measures the whole pipeline draining, as it did before
	// the preview generation policy existed: its trickle
	// default would hold the library's previews and sprites for hours.
	if err := run.call(http.MethodPatch, "/api/v1/processing", `{"previewGeneration":{"mode":"background"}}`,
		http.StatusOK, nil); err != nil {
		return fmt.Errorf("run the whole preview backlog: %w", err)
	}
	if run.h.effectiveSettings.ProcessingMode == "" {
		run.h.effectiveSettings.ProcessingMode = run.obs.processingMode(ctx)
	}
	run.sampler = startSampler(ctx, run.obs, sampleInterval)
	run.cleanup = append(run.cleanup, run.sampler.close)

	run.libraryID, err = run.createLibrary()
	if err != nil {
		return err
	}
	for _, file := range run.h.fixtures.set(setLibrary) {
		if err := placeFile(run.h.fixtures.path(file), filepath.Join(run.library, "videos", file.Name)); err != nil {
			return err
		}
	}
	images, err := listImages(run.h.fixtures.ImageDir)
	if err != nil {
		return err
	}
	for _, image := range images {
		if err := placeFile(image, filepath.Join(run.library, "images", filepath.Base(image))); err != nil {
			return err
		}
	}
	return nil
}

func (run *repetitionRun) createLibrary() (string, error) {
	var library struct {
		ID string `json:"id"`
	}
	if err := run.call(http.MethodPost, "/api/v1/libraries", `{"name":"Scan baseline"}`, http.StatusCreated, &library); err != nil {
		return "", err
	}
	body := `{"name":"Generated fixtures","kind":"filesystem","locator":` + strconv.Quote(run.library) + `,"enabled":true}`
	if err := os.MkdirAll(run.library, 0o755); err != nil {
		return "", err
	}
	if err := run.call(http.MethodPost, "/api/v1/libraries/"+library.ID+"/sources", body, http.StatusCreated, nil); err != nil {
		return "", err
	}
	return library.ID, nil
}

func (run *repetitionRun) call(method, path, body string, want int, result any) error {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Authorization", "Bearer "+adminToken)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	run.app.Handler().ServeHTTP(response, request)
	if response.Code != want {
		return fmt.Errorf("%s %s: status %d: %s", method, path, response.Code, strings.TrimSpace(response.Body.String()))
	}
	if result != nil {
		return json.Unmarshal(response.Body.Bytes(), result)
	}
	return nil
}

// scan requests a library scan and waits for it to finish, observing
// completion through the harness's own connection rather than the API, so
// polling never competes for the server's database connection.
func (run *repetitionRun) scan(ctx context.Context) (scanStatus, error) {
	var started struct {
		ID string `json:"id"`
	}
	if err := run.call(http.MethodPost, "/api/v1/libraries/"+run.libraryID+"/scans", "", http.StatusAccepted, &started); err != nil {
		return scanStatus{}, err
	}
	deadline := time.Now().Add(drainTimeout)
	for {
		status, err := run.obs.scan(ctx, started.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return scanStatus{}, err
		}
		switch status.Status {
		case "completed":
			return status, nil
		case "failed", "cancelled":
			return status, fmt.Errorf("scan %s ended %s", started.ID, status.Status)
		}
		if time.Now().After(deadline) {
			return status, fmt.Errorf("scan %s did not finish within %s", started.ID, drainTimeout)
		}
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// waitForPHashes waits until every named video has a stored pHash.
func (run *repetitionRun) waitForPHashes(ctx context.Context, paths []string) (map[string]*videoState, error) {
	deadline := time.Now().Add(drainTimeout)
	for {
		states, err := run.obs.videos(ctx, run.libraryID)
		if err != nil {
			return nil, err
		}
		missing := 0
		for _, path := range paths {
			state := states[path]
			if state == nil || state.PHash == "" {
				missing++
			}
			if state != nil && state.PHashFailed {
				return nil, fmt.Errorf("pHash generation failed for %s", path)
			}
		}
		if missing == 0 {
			return states, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%d videos still lack a pHash after %s", missing, drainTimeout)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// waitForBacklog waits until a pHash attempt is running and at least one
// more pHash job waits behind it.
func (run *repetitionRun) waitForBacklog(ctx context.Context) error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		work, err := run.obs.activeWork(ctx)
		if err != nil {
			return err
		}
		running := work["perceptual_fingerprint running"]
		if running >= 1 && running+work["perceptual_fingerprint queued"] >= 2 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no pHash backlog formed within 2m (%v); use more -files", work)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// quiesce waits until no pipeline work is unfinished for quiesceFor and
// returns the quiet window it observed.
func (run *repetitionRun) quiesce(ctx context.Context) (time.Time, time.Time, error) {
	deadline := time.Now().Add(drainTimeout)
	var quietSince time.Time
	for {
		work, err := run.obs.activeWork(ctx)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		now := time.Now()
		if pendingWork(work) == 0 {
			if quietSince.IsZero() {
				quietSince = now
			}
			if now.Sub(quietSince) >= quiesceFor {
				return quietSince, now, nil
			}
		} else {
			quietSince = time.Time{}
		}
		if now.After(deadline) {
			return time.Time{}, time.Time{}, fmt.Errorf("pipeline did not quiesce within %s: %v", drainTimeout, work)
		}
		select {
		case <-ctx.Done():
			return time.Time{}, time.Time{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

type phaseWindow struct {
	name   string
	cache  string
	start  time.Time
	writes writeSnapshot
}

func (run *repetitionRun) begin(name, cache string) phaseWindow {
	return phaseWindow{name: name, cache: cache, start: time.Now(), writes: run.counter.snapshot()}
}

// end closes a phase window and records its evidence.
func (run *repetitionRun) end(ctx context.Context, window phaseWindow, scan *scanStatus) (phaseDetail, error) {
	finished := time.Now()
	writes := run.counter.snapshot().minus(window.writes)
	detail := phaseDetail{Name: window.name, Cache: window.cache, StartedAt: window.start, FinishedAt: finished,
		Writes: writes, TopWrites: writes.topTables(12)}
	if scan != nil {
		// Copy: callers reuse their status variable for the next phase.
		copied := *scan
		detail.Scan = &copied
	}
	launches, err := readLaunches(run.shimLog)
	if err != nil {
		return detail, err
	}
	if run.shimLog != "" {
		detail.Launches = launchesIn(launches, window.start, finished)
		spans := launchIntervals(launches)
		detail.PeakProcesses = map[string]int{
			"ffmpeg":  peakOverlap(spans, "ffmpeg", window.start, finished),
			"ffprobe": peakOverlap(spans, "ffprobe", window.start, finished),
		}
	}
	detail.PeakJobs, detail.PeakGoroutines = peaks(run.sampler.window(window.start, finished))
	work, err := run.obs.activeWork(ctx)
	if err != nil {
		return detail, err
	}
	detail.WorkAtEnd = work
	run.result.Phases = append(run.result.Phases, detail)
	return detail, nil
}

func (run *repetitionRun) set(name string, value float64) { run.result.Metrics[name] = value }

func (run *repetitionRun) warn(format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	run.result.Warnings = append(run.result.Warnings, message)
	run.h.logf("  warning: %s", message)
}

func (run *repetitionRun) setRate(prefix string, status scanStatus) {
	seconds := status.wall().Seconds()
	run.set(prefix+".wall_ms", float64(status.wall().Milliseconds()))
	if seconds > 0 {
		run.set(prefix+".files_per_s", float64(status.Hashed)/seconds)
		run.set(prefix+".hash_mib_per_s", float64(status.BytesHashed)/(1<<20)/seconds)
	}
}

func videoPaths(files []fixtureFile) []string {
	paths := make([]string, 0, len(files))
	for _, file := range files {
		paths = append(paths, "videos/"+file.Name)
	}
	return paths
}

func (run *repetitionRun) measure(ctx context.Context) error {
	fixtures := run.h.fixtures
	library := videoPaths(fixtures.set(setLibrary))
	backlog := videoPaths(fixtures.set(setBacklog))
	idle := videoPaths(fixtures.set(setIdle))
	latency := videoPaths(fixtures.set(setLatency))

	// Full scan.
	if err := prepareCache(run.h.cache, run.library); err != nil {
		return err
	}
	run.h.logf("  full scan of %d videos", len(library))
	full := run.begin("full_scan", run.h.cache)
	status, err := run.scan(ctx)
	if err != nil {
		return err
	}
	attemptsAtEnd, err := run.obs.phashAttempts(ctx)
	if err != nil {
		return err
	}
	detail, err := run.end(ctx, full, &status)
	if err != nil {
		return err
	}
	run.setRate("full_scan", status)
	run.set("full_scan.db_row_writes", float64(detail.Writes.totalRows()))
	states, err := run.obs.videos(ctx, run.libraryID)
	if err != nil {
		return err
	}
	stored := 0
	for _, state := range states {
		if state.PHash != "" {
			stored++
		}
	}
	run.set("full_scan.phash_stored_at_end", float64(stored))
	run.set("full_scan.phash_queued_at_end", float64(detail.WorkAtEnd["perceptual_fingerprint queued"]+detail.WorkAtEnd["perceptual_fingerprint running"]))
	run.set("full_scan.peak_fingerprint_workers", float64(peakOverlap(attemptIntervals(attemptsAtEnd, detail.FinishedAt), "phash", full.start, detail.FinishedAt)))

	// New files while the full scan's pHash backlog runs. Today pHash jobs
	// are queued by the recovery pass after inspection, not by the scan, so
	// wait until the backlog really exists: a pHash attempt is running and
	// more fingerprint work is waiting behind it.
	run.h.logf("  waiting for the pHash backlog to form")
	if err := run.waitForBacklog(ctx); err != nil {
		return err
	}
	run.h.logf("  new-file batch of %d during the pHash backlog", len(backlog))
	for _, file := range fixtures.set(setBacklog) {
		if err := placeFile(fixtures.path(file), filepath.Join(run.library, "videos", file.Name)); err != nil {
			return err
		}
	}
	backlogWindow := run.begin("backlog_hash", "warm")
	status, err = run.scan(ctx)
	if err != nil {
		return err
	}
	detail, err = run.end(ctx, backlogWindow, &status)
	if err != nil {
		return err
	}
	run.setRate("backlog_hash", status)
	attempts, err := run.obs.phashAttempts(ctx)
	if err != nil {
		return err
	}
	run.set("backlog_hash.mean_fingerprint_workers", meanOverlap(attemptIntervals(attempts, detail.FinishedAt), "phash", status.CreatedAt, status.CompletedAt))
	if detail.WorkAtEnd["perceptual_fingerprint queued"]+detail.WorkAtEnd["perceptual_fingerprint running"] == 0 {
		run.warn("the pHash backlog drained during the backlog batch; use more -files or longer -duration")
	}

	// Drain the full library's pipeline.
	run.h.logf("  waiting for %d pHashes", len(library)+len(backlog))
	drain := phaseWindow{name: "drain", cache: "warm", start: full.start, writes: full.writes}
	states, err = run.waitForPHashes(ctx, append(append([]string{}, library...), backlog...))
	if err != nil {
		return err
	}
	drainDetail, err := run.end(ctx, drain, nil)
	if err != nil {
		return err
	}
	if err := run.recordDrain(ctx, full.start, drainDetail, states, append(append([]string{}, library...), backlog...)); err != nil {
		return err
	}
	if _, _, err := run.quiesce(ctx); err != nil {
		return err
	}
	idleDetail, err := run.idleWindow(ctx, quiesceFor)
	if err != nil {
		return err
	}
	if minutes := idleDetail.FinishedAt.Sub(idleDetail.StartedAt).Minutes(); minutes > 0 {
		run.set("idle.db_row_writes_per_min", float64(idleDetail.Writes.totalRows())/minutes)
	}

	// Incremental scan, nothing changed.
	run.h.logf("  unchanged incremental scan")
	unchanged := run.begin("unchanged_scan", "warm")
	status, err = run.scan(ctx)
	if err != nil {
		return err
	}
	detail, err = run.end(ctx, unchanged, &status)
	if err != nil {
		return err
	}
	run.set("unchanged_scan.wall_ms", float64(status.wall().Milliseconds()))
	run.set("unchanged_scan.db_row_writes", float64(detail.Writes.totalRows()))
	run.set("unchanged_scan.db_write_txns", float64(detail.Writes.Txns))
	if status.Hashed != 0 {
		run.warn("unchanged scan hashed %d files", status.Hashed)
	}

	// Incremental scan, a few changed files.
	changedFiles := fixtures.set(setChanged)
	run.h.logf("  incremental scan with %d changed files", len(changedFiles))
	librarySet := fixtures.set(setLibrary)
	var changedPaths []string
	for index, file := range changedFiles {
		target := filepath.Join(run.library, "videos", librarySet[index].Name)
		if err := replaceFile(fixtures.path(file), target); err != nil {
			return err
		}
		changedPaths = append(changedPaths, "videos/"+librarySet[index].Name)
	}
	changed := run.begin("changed_scan", "warm")
	status, err = run.scan(ctx)
	if err != nil {
		return err
	}
	detail, err = run.end(ctx, changed, &status)
	if err != nil {
		return err
	}
	run.set("changed_scan.wall_ms", float64(status.wall().Milliseconds()))
	run.set("changed_scan.db_row_writes", float64(detail.Writes.totalRows()))
	run.set("changed_scan.db_write_txns", float64(detail.Writes.Txns))
	if _, err := run.waitForPHashes(ctx, changedPaths); err != nil {
		return err
	}
	if _, _, err := run.quiesce(ctx); err != nil {
		return err
	}

	// New files with fingerprint workers idle.
	run.h.logf("  new-file batch of %d with fingerprint workers idle", len(idle))
	for _, file := range fixtures.set(setIdle) {
		if err := placeFile(fixtures.path(file), filepath.Join(run.library, "videos", file.Name)); err != nil {
			return err
		}
	}
	idleHash := run.begin("idle_hash", "warm")
	status, err = run.scan(ctx)
	if err != nil {
		return err
	}
	detail, err = run.end(ctx, idleHash, &status)
	if err != nil {
		return err
	}
	run.setRate("idle_hash", status)
	attempts, err = run.obs.phashAttempts(ctx)
	if err != nil {
		return err
	}
	idlePeak := peakOverlap(attemptIntervals(attempts, detail.FinishedAt), "phash", status.CreatedAt, status.CompletedAt)
	run.set("idle_hash.peak_fingerprint_workers", float64(idlePeak))
	if idlePeak > 0 {
		run.warn("a pHash ran during the idle new-file scan; its rate is not an idle measurement")
	}
	if _, err := run.waitForPHashes(ctx, idle); err != nil {
		return err
	}
	if _, _, err := run.quiesce(ctx); err != nil {
		return err
	}

	// One new file, placed to stored pHash.
	if err := run.measureNewFile(ctx, fixtures.set(setLatency)[0], latency[0]); err != nil {
		return err
	}

	// Bytes the byte pass reads, replayed against the production function.
	allNew := append(append(append(append([]string{}, library...), backlog...), idle...), latency...)
	if err := run.measureBytePass(ctx, allNew); err != nil {
		return err
	}
	launches, err := readLaunches(run.shimLog)
	if err != nil {
		return err
	}
	if run.shimLog != "" {
		ffmpegTotal, ffprobeTotal := 0, 0
		for _, process := range launches {
			if process.Tool == "ffmpeg" {
				ffmpegTotal++
			} else {
				ffprobeTotal++
			}
		}
		run.set("ffmpeg.launches_total", float64(ffmpegTotal))
		run.set("ffprobe.launches_total", float64(ffprobeTotal))
	}
	digest, rows, err := run.obs.fingerprintDigest(ctx, run.libraryID)
	if err != nil {
		return err
	}
	run.result.Parity, run.result.ParityRows = digest, rows
	return nil
}

// idleWindow records the writes a quiesced server makes over length, which
// spans at least one recovery pass. No scan or job runs in it, so every row
// is periodic background writing.
func (run *repetitionRun) idleWindow(ctx context.Context, length time.Duration) (phaseDetail, error) {
	window := run.begin("idle", "warm")
	select {
	case <-ctx.Done():
		return phaseDetail{}, ctx.Err()
	case <-time.After(length):
	}
	return run.end(ctx, window, nil)
}

func (run *repetitionRun) recordDrain(ctx context.Context, scanStart time.Time, detail phaseDetail, states map[string]*videoState, paths []string) error {
	attempts, err := run.obs.phashAttempts(ctx)
	if err != nil {
		return err
	}
	blobs := map[string]bool{}
	var lastPHash, lastInspection time.Time
	var inspections []float64
	for _, path := range paths {
		state := states[path]
		blobs[state.BlobID] = true
		if state.PHashStored.After(lastPHash) {
			lastPHash = state.PHashStored
		}
		if state.Inspected.After(lastInspection) {
			lastInspection = state.Inspected
		}
		if !state.Inspected.IsZero() && !state.InspectFrom.IsZero() {
			inspections = append(inspections, float64(state.Inspected.Sub(state.InspectFrom).Milliseconds()))
		}
	}
	run.set("inspection.full_library_ms", float64(lastInspection.Sub(scanStart).Milliseconds()))
	if len(inspections) > 0 {
		run.set("inspection.per_file_ms", median(inspections))
	}
	run.set("phash.full_library_ms", float64(lastPHash.Sub(scanStart).Milliseconds()))
	var software, hardware, waits []float64
	var drained []phashAttempt
	for _, attempt := range attempts {
		if !blobs[attempt.BlobID] {
			continue
		}
		drained = append(drained, attempt)
		if attempt.Status != "ready" || attempt.Completed.IsZero() {
			continue
		}
		duration := float64(attempt.Completed.Sub(attempt.Started).Milliseconds())
		if attempt.Executor == "software" {
			software = append(software, duration)
		} else {
			hardware = append(hardware, duration)
		}
		if !attempt.JobStarted.IsZero() && !attempt.AssetQueued.IsZero() {
			waits = append(waits, float64(attempt.JobStarted.Sub(attempt.AssetQueued).Milliseconds()))
		}
	}
	if len(software) > 0 {
		run.set("phash.software.per_file_ms", median(software))
	}
	if len(hardware) > 0 {
		run.set("phash.hardware.per_file_ms", median(hardware))
	}
	if len(waits) > 0 {
		run.set("phash.queue_wait_ms", median(waits))
	}
	if failed := len(drained) - len(software) - len(hardware); failed > 0 {
		run.warn("%d pHash attempts did not finish ready", failed)
	}
	run.set("phash.peak_fingerprint_workers", float64(peakOverlap(attemptIntervals(drained, detail.FinishedAt), "phash", scanStart, detail.FinishedAt)))
	run.set("phash.peak_goroutines", float64(detail.PeakGoroutines))
	if run.shimLog != "" {
		run.set("phash.peak_ffmpeg_processes", float64(detail.PeakProcesses["ffmpeg"]))
		frames := detail.Launches["ffmpeg phash_frame"]
		if ready := len(software) + len(hardware); ready > 0 {
			run.set("phash.ffmpeg_launches_per_file", float64(frames)/float64(ready))
		}
	}
	return nil
}

func (run *repetitionRun) measureNewFile(ctx context.Context, file fixtureFile, path string) error {
	run.h.logf("  one new file, placed to stored pHash")
	window := run.begin("new_file", "warm")
	if err := placeFile(run.h.fixtures.path(file), filepath.Join(run.library, path)); err != nil {
		return err
	}
	placed := time.Now()
	status, err := run.scan(ctx)
	if err != nil {
		return err
	}
	states, err := run.waitForPHashes(ctx, []string{path})
	if err != nil {
		return err
	}
	if _, err := run.end(ctx, window, &status); err != nil {
		return err
	}
	state := states[path]
	attempts, err := run.obs.phashAttempts(ctx)
	if err != nil {
		return err
	}
	since := func(at time.Time) float64 { return float64(at.Sub(placed).Milliseconds()) }
	run.set("new_file.to_phash_ms", since(state.PHashStored))
	run.set("new_file.to_scan_complete_ms", since(status.CompletedAt))
	run.set("new_file.to_inspected_ms", since(state.Inspected))
	for _, attempt := range attempts {
		if attempt.BlobID == state.BlobID {
			run.set("new_file.to_phash_queued_ms", since(attempt.AssetQueued))
			run.set("new_file.to_phash_started_ms", since(attempt.Started))
			break
		}
	}
	return nil
}

func (run *repetitionRun) measureBytePass(ctx context.Context, paths []string) error {
	states, err := run.obs.videos(ctx, run.libraryID)
	if err != nil {
		return err
	}
	var bytes, reads, ratios []float64
	for _, path := range paths {
		state := states[path]
		if state == nil {
			continue
		}
		replay, hashes, err := replayBytePass(ctx, filepath.Join(run.library, path), run.md5)
		if err != nil {
			return err
		}
		if hashes.SHA256 != state.SHA256 || hashes.OSHash != state.OSHash {
			return fmt.Errorf("byte-pass replay of %s does not match the stored SHA-256/OSHash; the replay no longer mirrors the scanner", path)
		}
		bytes = append(bytes, float64(replay.Bytes))
		reads = append(reads, float64(replay.Reads))
		ratios = append(ratios, float64(replay.Bytes)/float64(replay.Size))
	}
	if len(bytes) == 0 {
		return errors.New("no hashed videos to replay")
	}
	run.set("hash.bytes_read_per_new_file", mean(bytes))
	run.set("hash.read_calls_per_new_file", mean(reads))
	run.set("hash.read_ratio", mean(ratios))
	return nil
}

func median(values []float64) float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 0 {
		return (sorted[middle-1] + sorted[middle]) / 2
	}
	return sorted[middle]
}

func mean(values []float64) float64 {
	var total float64
	for _, value := range values {
		total += value
	}
	return total / float64(len(values))
}

// createPostgresDatabase makes a disposable database through the
// administrator connection and returns its DSN and a drop function.
func createPostgresDatabase(ctx context.Context, adminDSN, name string) (string, func(), error) {
	// The server's DSN is built and checked first (pgtest.DatabaseDSN drops
	// every database override and verifies the result names name), so the
	// server never writes the administrator's database and a DSN that
	// cannot name the throwaway one creates nothing. No error quotes the DSN.
	target, err := pgtest.DatabaseDSN(adminDSN, name)
	if err != nil {
		return "", nil, err
	}
	admin, err := postgresconn.Open(adminDSN)
	if err != nil {
		return "", nil, errors.New("open the PostgreSQL administrator connection")
	}
	if _, err := admin.ExecContext(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		_ = admin.Close()
		return "", nil, pgtest.Redact(fmt.Errorf("create PostgreSQL database: %w", err), adminDSN)
	}
	drop := func() {
		dropCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = admin.ExecContext(dropCtx, `DROP DATABASE IF EXISTS "`+name+`" WITH (FORCE)`)
		_ = admin.Close()
	}
	return target, drop, nil
}

func writeShimConfig(dir, ffmpeg, ffprobe, log string) error {
	raw, _ := json.Marshal(map[string]any{"tools": map[string]string{"ffmpeg": ffmpeg, "ffprobe": ffprobe}, "log": log})
	return os.WriteFile(filepath.Join(dir, "procshim.json"), raw, 0o600)
}

// useTracedDatabase validates the server configuration with the database's
// real DSN, then points the server at traced, the pgx configuration
// countingPostgresDSN registered for it. The registered name is no
// PostgreSQL connection string, so startup validation must see the DSN;
// storage passes the name to sql.Open("pgx", ...) unchanged.
func useTracedDatabase(configuration *config.Config, dsn, traced string) error {
	configuration.DatabaseDriver, configuration.DatabaseDSN = "postgres", dsn
	if err := configuration.Validate(); err != nil {
		return err
	}
	configuration.DatabaseDSN = traced
	return nil
}
