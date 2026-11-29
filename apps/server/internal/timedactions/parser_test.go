package timedactions

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

func TestParseNormalizesPlayableFunscriptWithoutHidingInvalidTimelineActions(t *testing.T) {
	result, err := Parse(strings.NewReader("\ufeff"+`{
		"version": 1,
		"inverted": true,
		"range": 90,
		"actions": [
			{"at": 500, "pos": 100},
			{"at": 100, "pos": 20},
			{"at": 100, "pos": 40},
			{"at": 1200, "pos": 10}
		]
	}`), Limits{MaxBytes: 4096, MaxActions: 100}, 1000)
	if err != nil {
		t.Fatalf("parse funscript: %v", err)
	}
	if result.Status != StatusPlayable || result.Version != "1" || !result.Inverted || result.Range != 90 {
		t.Fatalf("unexpected parse summary: %#v", result)
	}
	if len(result.Actions) != 3 || result.Actions[0] != (Action{AtMS: 100, Position: 20}) ||
		result.Actions[1] != (Action{AtMS: 100, Position: 40}) ||
		result.Actions[2] != (Action{AtMS: 500, Position: 100}) {
		t.Fatalf("actions were not stably normalized: %#v", result.Actions)
	}
	if result.ActionCount != 4 || result.OutOfRangeCount != 1 || result.FirstAtMS != 100 || result.LastAtMS != 500 {
		t.Fatalf("unexpected action evidence: %#v", result)
	}
}

func TestParseRejectsUnsafeOrUnboundedFunscript(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		limits Limits
		code   string
	}{
		{name: "empty", body: `{"actions":[]}`, limits: Limits{MaxBytes: 100, MaxActions: 10}, code: "actions_empty"},
		{name: "position", body: `{"actions":[{"at":1,"pos":101}]}`, limits: Limits{MaxBytes: 100, MaxActions: 10}, code: "position_invalid"},
		{name: "negative", body: `{"actions":[{"at":-1,"pos":10}]}`, limits: Limits{MaxBytes: 100, MaxActions: 10}, code: "timestamp_invalid"},
		{name: "count", body: `{"actions":[{"at":1,"pos":10},{"at":2,"pos":20}]}`, limits: Limits{MaxBytes: 100, MaxActions: 1}, code: "actions_limit"},
		{name: "bytes", body: `{"actions":[{"at":1,"pos":10}]}`, limits: Limits{MaxBytes: 8, MaxActions: 10}, code: "bytes_limit"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(test.body), test.limits, 1000)
			if err == nil || DiagnosticCode(err) != test.code {
				t.Fatalf("expected %s, got %v", test.code, err)
			}
		})
	}
}

func TestParseBuildsSmallVersionedMotionSummary(t *testing.T) {
	result, err := Parse(strings.NewReader(`{"actions":[
		{"at":0,"pos":0},{"at":1000,"pos":10},{"at":1100,"pos":100},{"at":2000,"pos":100}
	]}`), Limits{MaxBytes: 4096, MaxActions: 100}, 0)
	if err != nil {
		t.Fatalf("parse summarized funscript: %v", err)
	}
	if result.Summary.Version != SummaryVersion || len(result.Summary.Heatmap) != SummaryBuckets ||
		result.Summary.AverageSpeed != 50 || result.Summary.PeakSpeed != 900 ||
		result.Summary.ActiveDurationMS != 1100 {
		t.Fatalf("unexpected motion summary: %#v", result.Summary)
	}
	peak := 0
	for _, value := range result.Summary.Heatmap {
		peak = max(peak, value)
	}
	if peak != 100 {
		t.Fatalf("heatmap was not normalized: %#v", result.Summary.Heatmap)
	}
}

func TestSummaryDistributesLongMotionAndIgnoresSamplingDensity(t *testing.T) {
	limits := Limits{MaxBytes: 64 << 10, MaxActions: 1000}
	coarse, err := Parse(strings.NewReader(`{"actions":[{"at":0,"pos":0},{"at":6400,"pos":64}]}`), limits, 0)
	if err != nil {
		t.Fatalf("parse coarse motion: %v", err)
	}
	denseActions := make([]string, 0, 65)
	for index := 0; index <= 64; index++ {
		denseActions = append(denseActions, fmt.Sprintf(`{"at":%d,"pos":%d}`, index*100, index))
	}
	dense, err := Parse(strings.NewReader(`{"actions":[`+strings.Join(denseActions, ",")+`]}`), limits, 0)
	if err != nil {
		t.Fatalf("parse dense motion: %v", err)
	}
	if !slices.Equal(coarse.Summary.Heatmap, dense.Summary.Heatmap) {
		t.Fatalf("sampling changed heatmap: coarse=%v dense=%v", coarse.Summary.Heatmap, dense.Summary.Heatmap)
	}
	for index, value := range coarse.Summary.Heatmap {
		if value < 95 {
			t.Fatalf("long motion did not cover bucket %d: %v", index, coarse.Summary.Heatmap)
		}
	}
}

func TestSummaryHandlesNearMaximumTimestampWithoutOverflow(t *testing.T) {
	result, err := Parse(strings.NewReader(`{"actions":[{"at":1,"pos":0},{"at":9223372036854775807,"pos":100}]}`), Limits{MaxBytes: 4096, MaxActions: 10}, 0)
	if err != nil {
		t.Fatalf("parse large timeline: %v", err)
	}
	if result.Summary.Heatmap[SummaryBuckets-1] == 0 {
		t.Fatalf("large timeline did not reach final bucket: %v", result.Summary.Heatmap)
	}
	if result.LastAtMS != math.MaxInt64 {
		t.Fatalf("last timestamp = %d, want %d", result.LastAtMS, int64(math.MaxInt64))
	}
}

func TestParsePreservesIntegerTimestampsBeyondFloatPrecision(t *testing.T) {
	const timestamp = int64(9007199254740993)
	result, err := Parse(strings.NewReader(`{"actions":[{"at":9007199254740993,"pos":50}]}`), Limits{MaxBytes: 4096, MaxActions: 10}, 0)
	if err != nil {
		t.Fatalf("parse precise timestamp: %v", err)
	}
	if result.LastAtMS != timestamp {
		t.Fatalf("timestamp = %d, want %d", result.LastAtMS, timestamp)
	}
}

func TestAxisForSidecarUsesSameDirectoryAndKnownSuffixes(t *testing.T) {
	tests := map[string]Axis{
		"movie.funscript":       AxisStroke,
		"movie.surge.funscript": AxisSurge,
		"movie.SWAY.FUNSCRIPT":  AxisSway,
		"movie.twist.funscript": AxisTwist,
		"movie.roll.funscript":  AxisRoll,
		"movie.pitch.funscript": AxisPitch,
		"movie.vib.funscript":   AxisVibrate,
		"movie.valve.funscript": AxisValve,
		"movie.suck.funscript":  AxisSuction,
		"movie.lube.funscript":  AxisLubricate,
	}
	for name, want := range tests {
		stem, got, ok := AxisForSidecar(name)
		if !ok || stem != "movie" || got != want {
			t.Fatalf("axis for %q = (%q,%q,%t), want movie/%q", name, stem, got, ok, want)
		}
	}
	if _, _, ok := AxisForSidecar("movie.txt"); ok {
		t.Fatal("non-funscript file was treated as a playable axis")
	}
}
