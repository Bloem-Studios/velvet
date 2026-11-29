package main

import (
	"strings"
	"testing"
	"time"
)

func TestNewFileToPHashToleranceIsWiderThanRecoveryWait(t *testing.T) {
	metric, ok := metricByName("new_file.to_phash_ms")
	if !ok {
		t.Fatal("new_file.to_phash_ms is not reported")
	}
	if !metric.Tolerance.Gate || metric.Tolerance.Absolute <= float64(recoveryInterval.Milliseconds()) {
		t.Fatalf("tolerance %+v must gate and exceed the %s recovery wait", metric.Tolerance, recoveryInterval)
	}
}

func TestEveryMetricIsDefinedOnce(t *testing.T) {
	seen := map[string]bool{}
	for _, metric := range metrics {
		if seen[metric.Name] || metric.Unit == "" || metric.Description == "" {
			t.Fatalf("metric %q is duplicated or undocumented", metric.Name)
		}
		seen[metric.Name] = true
	}
}

func TestSummarizeReportsMedianRangeAndSpread(t *testing.T) {
	got := summarize([]float64{120, 100, 110}, toleranceDuration)
	if got.Median != 110 || got.Min != 100 || got.Max != 120 || got.Samples != 3 || !got.SpreadWithinTolerance {
		t.Fatalf("summary = %+v", got)
	}
	if even := summarize([]float64{4, 1, 3, 2}, toleranceExact); even.Median != 2.5 || even.SpreadWithinTolerance {
		t.Fatalf("even summary = %+v", even)
	}
}

func TestAgreesUsesTheLargerOfRelativeAndAbsolute(t *testing.T) {
	cases := []struct {
		a, b  float64
		limit tolerance
		want  bool
	}{
		{1000, 1250, toleranceDuration, true},  // 25% of 1250 = 312.5
		{1000, 1400, toleranceDuration, false}, // 400 > 350
		{10, 200, toleranceDuration, true},     // under the 250 ms floor
		{2000, 8000, toleranceNewFileToPHash, true},
		{2000, 9000, toleranceNewFileToPHash, false},
		{131072, 131072, toleranceExact, true},
		{131072, 131080, toleranceExact, false},
	}
	for _, c := range cases {
		if got := agrees(c.a, c.b, c.limit); got != c.want {
			t.Errorf("agrees(%v, %v, %+v) = %v, want %v", c.a, c.b, c.limit, got, c.want)
		}
	}
}

func resultWith(driver string, digest string, values map[string][]float64) Result {
	database := databaseResult{Driver: driver, Status: "ok"}
	count := 0
	for _, series := range values {
		count = max(count, len(series))
	}
	for index := range count {
		repetition := repetition{Index: index + 1, Metrics: map[string]float64{}, Parity: digest, ParityRows: 10}
		for name, series := range values {
			if index < len(series) {
				repetition.Metrics[name] = series[index]
			}
		}
		database.Repetitions = append(database.Repetitions, repetition)
	}
	summarizeDatabase(&database)
	return Result{Schema: resultSchema, Fixtures: fixtureLibrary{ManifestSHA256: "fixtures"},
		Host: hostInfo{Hostname: "host", CPU: "cpu"}, Databases: []databaseResult{database}}
}

func TestCompareResultsAgreesWithinTolerance(t *testing.T) {
	this := resultWith("postgres", "same", map[string][]float64{
		"full_scan.wall_ms":            {1000, 1010, 990},
		"new_file.to_phash_ms":         {3000, 7000, 5000},
		"hash.bytes_read_per_new_file": {9000, 9000, 9000},
		"idle.db_row_writes_per_min":   {0, 0, 0},
	})
	other := resultWith("postgres", "same", map[string][]float64{
		"full_scan.wall_ms":            {1100, 1150, 1120},
		"new_file.to_phash_ms":         {8000, 4000, 9000},
		"hash.bytes_read_per_new_file": {9000, 9000, 9000},
		"idle.db_row_writes_per_min":   {600, 600, 600},
	})
	outcome := compareResults(this, other, "other.json")
	if !outcome.Agree {
		t.Fatalf("expected agreement: %+v", outcome)
	}
	if outcome.Parity["postgres"] != "identical" {
		t.Fatalf("parity = %v", outcome.Parity)
	}
}

func TestCompareResultsFailsOnGatedDifferenceOrFingerprintChange(t *testing.T) {
	base := map[string][]float64{"hash.bytes_read_per_new_file": {9000}}
	if outcome := compareResults(resultWith("postgres", "a", base), resultWith("postgres", "a",
		map[string][]float64{"hash.bytes_read_per_new_file": {9008}}), "x"); outcome.Agree {
		t.Fatal("an exact metric that changed must disagree")
	}
	if outcome := compareResults(resultWith("postgres", "a", base), resultWith("postgres", "b", base), "x"); outcome.Agree ||
		outcome.Parity["postgres"] != "DIFFERENT" {
		t.Fatalf("a changed fingerprint digest must disagree: %+v", outcome)
	}
	otherFixtures := resultWith("postgres", "a", base)
	otherFixtures.Fixtures.ManifestSHA256 = "different"
	if outcome := compareResults(resultWith("postgres", "a", base), otherFixtures, "x"); outcome.Agree {
		t.Fatal("different fixture sets must not be reported as agreeing")
	}
}

// Older results can hold a skipped database entry (sqlite);
// it is noted, never compared.
func TestCompareResultsSkipsSkippedDatabases(t *testing.T) {
	this := resultWith("postgres", "a", map[string][]float64{"full_scan.wall_ms": {10}})
	this.Databases = append(this.Databases, databaseResult{Driver: "sqlite", Status: "skipped"})
	other := resultWith("postgres", "a", map[string][]float64{"full_scan.wall_ms": {12}})
	outcome := compareResults(this, other, "x")
	if !outcome.Agree || !hasNote(outcome, "sqlite: not compared") {
		t.Fatalf("outcome = %+v", outcome)
	}
}

func hasNote(outcome comparison, prefix string) bool {
	for _, note := range outcome.Notes {
		if strings.HasPrefix(note, prefix) {
			return true
		}
	}
	return false
}

func TestHostLoadIsReportedButNeverGates(t *testing.T) {
	var load hostLoad
	load.observe(&loadSample{One: 4}, 16)
	if load.Loaded || load.MaxPerCPU != 0.25 {
		t.Fatalf("quiet load = %+v", load)
	}
	load.observe(&loadSample{One: 12}, 16)
	if !load.Loaded || load.Start.One != 4 || load.End.One != 12 {
		t.Fatalf("loaded load = %+v", load)
	}
	this := resultWith("postgres", "a", map[string][]float64{"full_scan.wall_ms": {100}})
	other := resultWith("postgres", "a", map[string][]float64{"full_scan.wall_ms": {110}})
	this.Load, other.Load = load, load
	outcome := compareResults(this, other, "x")
	if !outcome.Agree || !hasNote(outcome, "this run ran on a loaded host") {
		t.Fatalf("a loaded host must be noted without changing agreement: %+v", outcome)
	}
}

func TestPeakAndMeanOverlap(t *testing.T) {
	base := time.Unix(0, 0)
	at := func(seconds float64) time.Time { return base.Add(time.Duration(seconds * float64(time.Second))) }
	spans := []interval{
		{Kind: "phash", Start: at(0), End: at(4)},
		{Kind: "phash", Start: at(1), End: at(2)},
		{Kind: "phash", Start: at(4), End: at(6)}, // starts as the first ends
		{Kind: "ffmpeg", Start: at(0), End: at(10)},
	}
	if got := peakOverlap(spans, "phash", at(0), at(10)); got != 2 {
		t.Fatalf("peak = %d, want 2", got)
	}
	if got := peakOverlap(spans, "phash", at(5), at(10)); got != 1 {
		t.Fatalf("windowed peak = %d, want 1", got)
	}
	if got := meanOverlap(spans, "phash", at(0), at(10)); got < 0.699 || got > 0.701 {
		t.Fatalf("mean = %v, want 0.7", got)
	}
}
