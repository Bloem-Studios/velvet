package storage

import (
	"context"
	"database/sql"
	"fmt"
)

const (
	PreviewSkipSeconds = "seconds"
	PreviewSkipPercent = "percent"
	PreviewMaxSeconds  = 600
	PreviewMaxPercent  = 45

	shortPreviewSourceMS = 25_000
)

// PreviewSampling controls automatic hover previews. Each edge uses its own
// unit. Explicit clip ranges and the timelines used for seeking are independent.
type PreviewSampling struct {
	Start PreviewSkip `json:"start"`
	End   PreviewSkip `json:"end"`
}

type PreviewSkip struct {
	Unit  string `json:"unit"`
	Value int64  `json:"value"`
}

func (skip PreviewSkip) valid() bool {
	return skip.Value >= 0 && ((skip.Unit == PreviewSkipSeconds && skip.Value <= PreviewMaxSeconds) ||
		(skip.Unit == PreviewSkipPercent && skip.Value <= PreviewMaxPercent))
}

func (sampling PreviewSampling) Valid() bool { return sampling.Start.valid() && sampling.End.valid() }

// PreviewWindow returns the stored policy or the installation default.
func (policy ProcessingPolicy) PreviewWindow() PreviewSampling {
	if policy.PreviewSampling != nil {
		return *policy.PreviewSampling
	}
	return PreviewSampling{Start: PreviewSkip{Unit: PreviewSkipSeconds, Value: 10},
		End: PreviewSkip{Unit: PreviewSkipSeconds, Value: 10}}
}

func (skip PreviewSkip) milliseconds(durationMS int64) int64 {
	if durationMS <= 0 {
		return 0
	}
	if skip.Unit == PreviewSkipPercent {
		value := skip.Value
		if durationMS < shortPreviewSourceMS {
			value = min(value, 5)
		}
		return durationMS/100*value + durationMS%100*value/100
	}
	return min(skip.Value*1000, durationMS/20)
}

// StartMS is also used by new automatic scene cover picks.
func (sampling PreviewSampling) StartMS(durationMS int64) int64 {
	return sampling.Start.milliseconds(durationMS)
}

func (sampling PreviewSampling) key() string {
	return fmt.Sprintf("%s:%d/%s:%d", sampling.Start.Unit, sampling.Start.Value, sampling.End.Unit, sampling.End.Value)
}

func (sampling PreviewSampling) parameterPattern() string {
	return likeFragment(`"previewWindow":"` + sampling.key() + `"`)
}

func (database *Database) previewSampling(ctx context.Context) (PreviewSampling, error) {
	return previewSamplingFrom(ctx, database.sql)
}

func previewSamplingFrom(ctx context.Context, queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (PreviewSampling, error) {
	policy, err := readProcessingPolicy(ctx, queryer)
	return policy.PreviewWindow(), err
}

func windowedPreviewSamples(durationMS int64, sampling PreviewSampling) []previewSample {
	if durationMS <= 0 {
		return nil
	}
	start := sampling.StartMS(durationMS)
	window := durationMS - sampling.End.milliseconds(durationMS) - start
	length := min(int64(previewSegmentDurationMS), window)
	count := min(int64(previewSegmentCount), window/length)
	if count == 1 {
		return []previewSample{{StartMS: start, DurationMS: length}}
	}
	// Fit full segments at both ends of the window, spacing their starts
	// evenly between them. Divide first so large durations cannot overflow.
	span := window - length
	gaps := count - 1
	samples := make([]previewSample, count)
	for index := int64(0); index < count; index++ {
		offset := span/gaps*index + span%gaps*index/gaps
		samples[index] = previewSample{StartMS: start + offset, DurationMS: length}
	}
	return samples
}
