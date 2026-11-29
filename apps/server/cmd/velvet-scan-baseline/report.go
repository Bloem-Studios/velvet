package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

const resultSchema = 1

// recoveryInterval mirrors the job service's recovery pass
// (internal/jobs/service.go recoveryInterval). In older builds, a newly inspected
// video waited for that pass before its pHash job is queued, so the
// new-file-to-pHash time varies by up to this much from the ticker's phase
// alone.
const recoveryInterval = 5 * time.Second

// Tolerances are fixed constants, chosen before any run and never fitted
// from results. Two runs agree on a metric when their medians differ by no
// more than max(Relative × larger median, Absolute).
type tolerance struct {
	Relative float64 `json:"relative"`
	Absolute float64 `json:"absolute"`
	// Gate is false for context metrics that are reported but never decide
	// agreement, such as how much background work happened to overlap a
	// scan.
	Gate bool `json:"gate"`
}

var (
	// Wall-clock durations of scans and per-file work.
	toleranceDuration = tolerance{Relative: 0.25, Absolute: 250, Gate: true}
	// Throughput (files/s, MiB/s).
	toleranceRate = tolerance{Relative: 0.25, Absolute: 0, Gate: true}
	// The new-file-to-pHash time includes today's recovery wait, which alone
	// varies by up to recoveryInterval; the tolerance is wider than it.
	toleranceNewFileToPHash = tolerance{Relative: 0, Absolute: float64((recoveryInterval + 1500*time.Millisecond).Milliseconds()), Gate: true}
	// Database writes for a scan of fixed fixtures. Job progress writes
	// depend slightly on timing.
	toleranceWrites = tolerance{Relative: 0.10, Absolute: 25, Gate: true}
	// Deterministic counts: bytes the byte pass reads, pHash launches per file.
	toleranceExact = tolerance{Relative: 0, Absolute: 0, Gate: true}
	// Peak concurrency: one worker either way is noise.
	tolerancePeak = tolerance{Relative: 0, Absolute: 1, Gate: true}
	// Context only.
	toleranceInfo = tolerance{Gate: false}
)

type metricDefinition struct {
	Name        string
	Unit        string
	Tolerance   tolerance
	Description string
}

// metrics is the complete, ordered list the harness reports. Later slices
// cite these names in their before/after evidence.
var metrics = []metricDefinition{
	{"full_scan.wall_ms", "ms", toleranceDuration, "Full scan of the fixture library, request to completed job"},
	{"full_scan.files_per_s", "files/s", toleranceRate, "Files hashed per second of full scan"},
	{"full_scan.hash_mib_per_s", "MiB/s", toleranceRate, "Bytes hashed per second of full scan"},
	{"full_scan.db_row_writes", "rows", toleranceInfo, "Rows written during the full scan window (overlaps inspection and assets)"},
	{"full_scan.phash_stored_at_end", "files", toleranceInfo, "Completed work: videos with a stored pHash when the full scan completed"},
	{"full_scan.phash_queued_at_end", "jobs", toleranceInfo, "Queued work: pHash jobs queued or running when the full scan completed"},
	{"full_scan.peak_fingerprint_workers", "workers", tolerancePeak, "Peak concurrent pHash attempts during the full scan"},

	{"backlog_hash.files_per_s", "files/s", toleranceRate, "New-file hash rate while the full scan's pHash backlog runs"},
	{"backlog_hash.hash_mib_per_s", "MiB/s", toleranceRate, "New-file byte rate while the pHash backlog runs"},
	{"backlog_hash.wall_ms", "ms", toleranceDuration, "Scan of the backlog batch"},
	{"backlog_hash.mean_fingerprint_workers", "workers", toleranceInfo, "Mean active pHash attempts during that scan (shows the backlog was real)"},

	{"idle_hash.files_per_s", "files/s", toleranceRate, "New-file hash rate with fingerprint workers idle"},
	{"idle_hash.hash_mib_per_s", "MiB/s", toleranceRate, "New-file byte rate with fingerprint workers idle"},
	{"idle_hash.wall_ms", "ms", toleranceDuration, "Scan of the idle batch"},
	{"idle_hash.peak_fingerprint_workers", "workers", toleranceInfo, "Peak pHash attempts during that scan; 0 confirms idle"},

	{"unchanged_scan.wall_ms", "ms", toleranceDuration, "Incremental scan with nothing changed"},
	{"unchanged_scan.db_row_writes", "rows", toleranceWrites, "Rows written by the unchanged incremental scan"},
	{"unchanged_scan.db_write_txns", "txns", toleranceWrites, "Write transactions during the unchanged incremental scan"},

	{"changed_scan.wall_ms", "ms", toleranceDuration, "Incremental scan with a few changed files"},
	{"changed_scan.db_row_writes", "rows", toleranceWrites, "Rows written by the changed-files incremental scan"},
	{"changed_scan.db_write_txns", "txns", toleranceWrites, "Write transactions during the changed-files incremental scan"},

	{"idle.db_row_writes_per_min", "rows/min", toleranceInfo, "Rows a quiescent server writes per minute"},

	{"inspection.per_file_ms", "ms", toleranceDuration, "Median FFprobe inspection, started to stored"},
	{"inspection.full_library_ms", "ms", toleranceDuration, "Full scan start to the last library inspection stored"},

	{"phash.software.per_file_ms", "ms", toleranceDuration, "Median software pHash attempt, started to finished"},
	{"phash.hardware.per_file_ms", "ms", toleranceDuration, "Median hardware pHash attempt; absent unless a GPU attempt finished, as pHashes run on the CPU"},
	{"phash.queue_wait_ms", "ms", toleranceInfo, "Median pHash job queued to started, full-library drain"},
	{"phash.full_library_ms", "ms", toleranceDuration, "Full scan start to the last library pHash stored"},
	{"phash.ffmpeg_launches_per_file", "launches", toleranceExact, "FFmpeg frame-grab launches per pHash"},
	{"phash.peak_fingerprint_workers", "workers", tolerancePeak, "Peak concurrent pHash attempts over the full-library drain"},
	{"phash.peak_ffmpeg_processes", "processes", toleranceInfo, "Peak concurrent FFmpeg processes over the full-library drain"},
	{"phash.peak_goroutines", "goroutines", toleranceInfo, "Peak server goroutines over the full-library drain"},

	{"new_file.to_phash_ms", "ms", toleranceNewFileToPHash, "New file placed to its pHash stored, includes today's recovery wait"},
	{"new_file.to_scan_complete_ms", "ms", toleranceInfo, "New file placed to its scan completed"},
	{"new_file.to_inspected_ms", "ms", toleranceInfo, "New file placed to its inspection stored"},
	{"new_file.to_phash_queued_ms", "ms", toleranceInfo, "New file placed to its pHash job created"},
	{"new_file.to_phash_started_ms", "ms", toleranceInfo, "New file placed to its pHash attempt started"},

	{"hash.bytes_read_per_new_file", "bytes", toleranceExact, "Bytes the production byte pass reads per newly hashed video, mean"},
	{"hash.read_ratio", "x size", toleranceExact, "Bytes read divided by file size, mean"},
	{"hash.read_calls_per_new_file", "calls", toleranceExact, "Read calls per newly hashed video, mean"},

	{"ffmpeg.launches_total", "launches", toleranceInfo, "All FFmpeg launches in the repetition"},
	{"ffprobe.launches_total", "launches", toleranceInfo, "All FFprobe launches in the repetition"},
}

func metricByName(name string) (metricDefinition, bool) {
	for _, metric := range metrics {
		if metric.Name == name {
			return metric, true
		}
	}
	return metricDefinition{}, false
}

type summary struct {
	Median  float64 `json:"median"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
	Samples int     `json:"samples"`
	// SpreadWithinTolerance reports whether this run's own repetitions
	// agree, using the same constant as a two-run comparison.
	SpreadWithinTolerance bool `json:"spreadWithinTolerance"`
}

func summarize(values []float64, limit tolerance) summary {
	if len(values) == 0 {
		return summary{}
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	middle := len(sorted) / 2
	median := sorted[middle]
	if len(sorted)%2 == 0 {
		median = (sorted[middle-1] + sorted[middle]) / 2
	}
	low, high := sorted[0], sorted[len(sorted)-1]
	return summary{Median: median, Min: low, Max: high, Samples: len(values),
		SpreadWithinTolerance: agrees(low, high, limit)}
}

func agrees(a, b float64, limit tolerance) bool {
	allowed := math.Max(limit.Relative*math.Max(math.Abs(a), math.Abs(b)), limit.Absolute)
	return math.Abs(a-b) <= allowed+1e-9
}

func allowedDifference(a, b float64, limit tolerance) float64 {
	return math.Max(limit.Relative*math.Max(math.Abs(a), math.Abs(b)), limit.Absolute)
}

// Result is the file a harness run writes.
type Result struct {
	Schema     int                       `json:"schema"`
	StartedAt  time.Time                 `json:"startedAt"`
	FinishedAt time.Time                 `json:"finishedAt"`
	Host       hostInfo                  `json:"host"`
	Load       hostLoad                  `json:"hostLoad"`
	Velvet     velvetInfo                `json:"velvet"`
	FFmpeg     ffmpegInfo                `json:"ffmpeg"`
	Settings   settings                  `json:"settings"`
	Fixtures   fixtureLibrary            `json:"fixtures"`
	Tolerances map[string]tolerance      `json:"tolerances"`
	Databases  []databaseResult          `json:"databases"`
	Agreement  *comparison               `json:"agreement,omitempty"`
	Notes      []string                  `json:"notes,omitempty"`
	Metrics    map[string]metricMetadata `json:"metrics"`
}

type metricMetadata struct {
	Unit        string `json:"unit"`
	Description string `json:"description"`
}

type hostInfo struct {
	Hostname    string `json:"hostname"`
	OS          string `json:"os"`
	OSVersion   string `json:"osVersion"`
	Arch        string `json:"arch"`
	CPU         string `json:"cpu"`
	LogicalCPUs int    `json:"logicalCpus"`
	MemoryBytes int64  `json:"memoryBytes"`
	GoVersion   string `json:"goVersion"`
	WorkDir     string `json:"workDir"`
}

type velvetInfo struct {
	Commit string `json:"commit"`
	Dirty  bool   `json:"dirty"`
}

type ffmpegInfo struct {
	FFmpegPath     string `json:"ffmpegPath"`
	FFmpegVersion  string `json:"ffmpegVersion"`
	FFprobePath    string `json:"ffprobePath"`
	FFprobeVersion string `json:"ffprobeVersion"`
	Hwaccels       string `json:"hwaccels"`
	// Shimmed is true when launches were counted through procshim, which
	// adds a few milliseconds per launch to every run alike.
	Shimmed bool `json:"shimmed"`
}

type settings struct {
	Repetitions                int      `json:"repetitions"`
	Cache                      string   `json:"cache"`
	ProcessingMode             string   `json:"processingMode"`
	FingerprintWorkers         int      `json:"fingerprintWorkers"`
	SoftwareFingerprintWorkers int      `json:"softwareFingerprintWorkers"`
	FFprobeConcurrency         int      `json:"ffprobeConcurrency"`
	GeneratedAssetWorkers      int      `json:"generatedAssetWorkers"`
	SpriteWorkers              int      `json:"spriteWorkers"`
	MediaMD5Enabled            bool     `json:"mediaMd5Enabled"`
	GeneratedFingerprintTimeMS int64    `json:"generatedFingerprintTimeoutMs"`
	RecoveryIntervalMS         int64    `json:"recoveryIntervalMs"`
	QuiesceMS                  int64    `json:"quiesceMs"`
	SampleIntervalMS           int64    `json:"sampleIntervalMs"`
	VelvetEnvironment          []string `json:"velvetEnvironment"`
}

type databaseResult struct {
	Driver      string                   `json:"driver"`
	Version     string                   `json:"version,omitempty"`
	Status      string                   `json:"status"`
	SkipReason  string                   `json:"skipReason,omitempty"`
	Repetitions []repetition             `json:"repetitions,omitempty"`
	Summary     map[string]summary       `json:"summary,omitempty"`
	Parity      *fingerprintParityResult `json:"fingerprintParity,omitempty"`
}

type fingerprintParityResult struct {
	// Digest covers every stored (path, algorithm, version, value) row, so
	// any change to a stored fingerprint changes it.
	Digest    string `json:"digest"`
	Rows      int    `json:"rows"`
	Identical bool   `json:"identicalAcrossRepetitions"`
}

type repetition struct {
	Index      int                `json:"index"`
	Metrics    map[string]float64 `json:"metrics"`
	Phases     []phaseDetail      `json:"phases"`
	Load       hostLoad           `json:"hostLoad"`
	Parity     string             `json:"fingerprintDigest"`
	ParityRows int                `json:"fingerprintRows"`
	Warnings   []string           `json:"warnings,omitempty"`
}

// phaseDetail keeps the raw evidence behind a phase's metrics.
type phaseDetail struct {
	Name           string           `json:"name"`
	Cache          string           `json:"cache,omitempty"`
	StartedAt      time.Time        `json:"startedAt"`
	FinishedAt     time.Time        `json:"finishedAt"`
	Scan           *scanStatus      `json:"scan,omitempty"`
	Writes         writeSnapshot    `json:"writes"`
	TopWrites      []tableWrites    `json:"topWrites,omitempty"`
	Launches       map[string]int   `json:"launches,omitempty"`
	PeakProcesses  map[string]int   `json:"peakProcesses,omitempty"`
	PeakJobs       map[string]int   `json:"peakRunningJobs,omitempty"`
	PeakGoroutines int              `json:"peakGoroutines"`
	WorkAtEnd      map[string]int64 `json:"workAtEnd,omitempty"`
}

// comparison is the outcome of checking one result against another.
type comparison struct {
	Against string            `json:"against"`
	Agree   bool              `json:"agree"`
	Rows    []comparisonRow   `json:"rows"`
	Notes   []string          `json:"notes,omitempty"`
	Parity  map[string]string `json:"fingerprintParity,omitempty"`
}

type comparisonRow struct {
	Driver    string  `json:"driver"`
	Metric    string  `json:"metric"`
	Unit      string  `json:"unit"`
	This      float64 `json:"this"`
	Other     float64 `json:"other"`
	Allowed   float64 `json:"allowed"`
	Gate      bool    `json:"gate"`
	Agree     bool    `json:"agree"`
	Unmatched bool    `json:"unmatched,omitempty"`
}

func metricMetadataMap() map[string]metricMetadata {
	result := make(map[string]metricMetadata, len(metrics))
	for _, metric := range metrics {
		result[metric.Name] = metricMetadata{Unit: metric.Unit, Description: metric.Description}
	}
	return result
}

func toleranceMap() map[string]tolerance {
	result := make(map[string]tolerance, len(metrics))
	for _, metric := range metrics {
		result[metric.Name] = metric.Tolerance
	}
	return result
}

// summarizeDatabase fills Summary and Parity from the repetitions.
func summarizeDatabase(result *databaseResult) {
	result.Summary = map[string]summary{}
	for _, metric := range metrics {
		var values []float64
		for _, repetition := range result.Repetitions {
			if value, ok := repetition.Metrics[metric.Name]; ok {
				values = append(values, value)
			}
		}
		if len(values) > 0 {
			result.Summary[metric.Name] = summarize(values, metric.Tolerance)
		}
	}
	if len(result.Repetitions) > 0 {
		parity := &fingerprintParityResult{Digest: result.Repetitions[0].Parity, Rows: result.Repetitions[0].ParityRows, Identical: true}
		for _, repetition := range result.Repetitions[1:] {
			if repetition.Parity != parity.Digest || repetition.ParityRows != parity.Rows {
				parity.Identical = false
			}
		}
		result.Parity = parity
	}
}

// compareResults checks this run's medians against another run's, metric by
// metric, with the fixed tolerances. Fixture or setting differences are
// reported because they make a comparison meaningless.
func compareResults(this, other Result, otherName string) comparison {
	outcome := comparison{Against: otherName, Agree: true, Parity: map[string]string{}}
	if this.Fixtures.ManifestSHA256 != other.Fixtures.ManifestSHA256 {
		outcome.Notes = append(outcome.Notes, "fixture manifests differ; the runs measured different libraries")
		outcome.Agree = false
	}
	if this.Host.Hostname != other.Host.Hostname || this.Host.CPU != other.Host.CPU {
		outcome.Notes = append(outcome.Notes, "runs come from different hosts; timings are not comparable")
	}
	for _, side := range []struct {
		name string
		load hostLoad
	}{{"this run", this.Load}, {"the other run", other.Load}} {
		switch {
		case side.load.Start == nil:
			outcome.Notes = append(outcome.Notes, side.name+" did not record host load; noise from other work cannot be ruled out")
		case side.load.Loaded:
			outcome.Notes = append(outcome.Notes, fmt.Sprintf("%s ran on a loaded host (peak 1-minute load %.2f per CPU, threshold %.2f); its timings may be noisy",
				side.name, side.load.MaxPerCPU, side.load.Threshold))
		}
	}
	if this.Settings.Cache != other.Settings.Cache {
		outcome.Notes = append(outcome.Notes, "runs used different cache states")
	}
	for _, mine := range this.Databases {
		var theirs *databaseResult
		for index := range other.Databases {
			if other.Databases[index].Driver == mine.Driver {
				theirs = &other.Databases[index]
			}
		}
		if mine.Status != "ok" || theirs == nil || theirs.Status != "ok" {
			outcome.Notes = append(outcome.Notes, fmt.Sprintf("%s: not compared (this run %s, other run %s)", mine.Driver, mine.Status, statusOf(theirs)))
			continue
		}
		if mine.Parity != nil && theirs.Parity != nil {
			if mine.Parity.Digest == theirs.Parity.Digest {
				outcome.Parity[mine.Driver] = "identical"
			} else {
				outcome.Parity[mine.Driver] = "DIFFERENT"
				outcome.Agree = false
			}
		}
		for _, metric := range metrics {
			a, okA := mine.Summary[metric.Name]
			b, okB := theirs.Summary[metric.Name]
			if !okA && !okB {
				continue
			}
			row := comparisonRow{Driver: mine.Driver, Metric: metric.Name, Unit: metric.Unit, This: a.Median, Other: b.Median,
				Gate: metric.Tolerance.Gate}
			if okA != okB {
				row.Unmatched = true
				row.Agree = !metric.Tolerance.Gate
			} else {
				row.Allowed = allowedDifference(a.Median, b.Median, metric.Tolerance)
				row.Agree = !metric.Tolerance.Gate || agrees(a.Median, b.Median, metric.Tolerance)
			}
			if !row.Agree {
				outcome.Agree = false
			}
			outcome.Rows = append(outcome.Rows, row)
		}
	}
	return outcome
}

func statusOf(result *databaseResult) string {
	if result == nil {
		return "absent"
	}
	return result.Status
}

func readResult(path string) (Result, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Result{}, err
	}
	var result Result
	if err := json.Unmarshal(raw, &result); err != nil {
		return Result{}, fmt.Errorf("decode %s: %w", path, err)
	}
	if result.Schema != resultSchema {
		return Result{}, fmt.Errorf("%s has result schema %d; this harness reads %d", path, result.Schema, resultSchema)
	}
	return result, nil
}

func printSummary(out io.Writer, result Result) {
	fmt.Fprintf(out, "\nHost: %s — %s %s (%s), %s, %d logical CPUs, %.0f GiB\n", result.Host.Hostname, result.Host.OS,
		result.Host.OSVersion, result.Host.Arch, result.Host.CPU, result.Host.LogicalCPUs, float64(result.Host.MemoryBytes)/(1<<30))
	if load := result.Load; load.Start != nil {
		verdict := "quiet"
		if load.Loaded {
			verdict = "LOADED — timings may be noisy"
		}
		fmt.Fprintf(out, "Host load (1/5/15 min): start %.2f/%.2f/%.2f, end %.2f/%.2f/%.2f; peak %.2f per CPU (threshold %.2f): %s\n",
			load.Start.One, load.Start.Five, load.Start.Fifteen, load.End.One, load.End.Five, load.End.Fifteen,
			load.MaxPerCPU, load.Threshold, verdict)
	} else {
		fmt.Fprintln(out, "Host load: not available on this platform")
	}
	fmt.Fprintf(out, "Velvet %s%s; %s\n", result.Velvet.Commit, map[bool]string{true: " (dirty)", false: ""}[result.Velvet.Dirty], result.FFmpeg.FFmpegVersion)
	spec := result.Fixtures.Spec
	fmt.Fprintf(out, "Fixtures: %d library + 2×%d new + %d changed + 1 latency videos (%ds %dx%d@%d, %d kb/s), %d images; %.1f MiB; manifest %s\n",
		spec.Files, spec.NewFiles, spec.ChangedFiles, spec.DurationSeconds, spec.Width, spec.Height, spec.FPS, spec.BitrateKbps,
		spec.Images, float64(result.Fixtures.VideoBytes+result.Fixtures.ImageBytes)/(1<<20), short(result.Fixtures.ManifestSHA256))
	fmt.Fprintf(out, "Settings: %d repetitions, %s cache, %s processing, %d/%d fingerprint workers (total/software), MD5 %v\n\n",
		result.Settings.Repetitions, result.Settings.Cache, result.Settings.ProcessingMode, result.Settings.FingerprintWorkers,
		result.Settings.SoftwareFingerprintWorkers, result.Settings.MediaMD5Enabled)
	for _, database := range result.Databases {
		if database.Status != "ok" {
			fmt.Fprintf(out, "%s: %s — %s\n\n", database.Driver, strings.ToUpper(database.Status), database.SkipReason)
			continue
		}
		fmt.Fprintf(out, "%s %s\n", database.Driver, database.Version)
		table := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(table, "metric\tmedian\tmin\tmax\tunit\tspread ok\t")
		for _, metric := range metrics {
			value, ok := database.Summary[metric.Name]
			if !ok {
				continue
			}
			spread := "yes"
			if !metric.Tolerance.Gate {
				spread = "info"
			} else if !value.SpreadWithinTolerance {
				spread = "NO"
			}
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t\n", metric.Name, number(value.Median), number(value.Min), number(value.Max), metric.Unit, spread)
		}
		_ = table.Flush()
		for _, repetition := range database.Repetitions {
			if repetition.Load.Loaded {
				fmt.Fprintf(out, "repetition %d ran on a loaded host (peak %.2f per CPU)\n", repetition.Index, repetition.Load.MaxPerCPU)
			}
		}
		if database.Parity != nil {
			fmt.Fprintf(out, "fingerprints: %d stored rows, digest %s, identical across repetitions: %v\n", database.Parity.Rows,
				short(database.Parity.Digest), database.Parity.Identical)
		}
		fmt.Fprintln(out)
	}
	for _, note := range result.Notes {
		fmt.Fprintf(out, "note: %s\n", note)
	}
}

func printComparison(out io.Writer, outcome comparison) {
	fmt.Fprintf(out, "\nAgreement with %s (fixed tolerances: |a-b| <= max(relative × larger, absolute)):\n", outcome.Against)
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(table, "db\tmetric\tthis\tother\tallowed\tunit\tresult\t")
	for _, row := range outcome.Rows {
		verdict := "agree"
		switch {
		case row.Unmatched && row.Gate:
			verdict = "MISSING"
		case row.Unmatched:
			verdict = "info (missing)"
		case !row.Gate:
			verdict = "info"
		case !row.Agree:
			verdict = "DIFFER"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n", row.Driver, row.Metric, number(row.This), number(row.Other), number(row.Allowed), row.Unit, verdict)
	}
	_ = table.Flush()
	for driver, parity := range outcome.Parity {
		fmt.Fprintf(out, "%s stored fingerprints: %s\n", driver, parity)
	}
	for _, note := range outcome.Notes {
		fmt.Fprintf(out, "note: %s\n", note)
	}
	if outcome.Agree {
		fmt.Fprintln(out, "AGREE: every gated metric is within tolerance.")
	} else {
		fmt.Fprintln(out, "DISAGREE: at least one gated metric, fingerprint digest or fixture set differs.")
	}
}

func number(value float64) string {
	switch {
	case value == math.Trunc(value) && math.Abs(value) < 1e15:
		return fmt.Sprintf("%.0f", value)
	case math.Abs(value) >= 100:
		return fmt.Sprintf("%.0f", value)
	case math.Abs(value) >= 10:
		return fmt.Sprintf("%.1f", value)
	default:
		return fmt.Sprintf("%.2f", value)
	}
}

func short(digest string) string {
	if len(digest) > 12 {
		return digest[:12]
	}
	return digest
}
