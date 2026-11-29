package timedactions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	ParserVersion  = "funscript-v1"
	SummaryVersion = "funscript-summary-v1"
	SummaryBuckets = 64
)

type Axis string

const (
	AxisStroke    Axis = "stroke"
	AxisSurge     Axis = "surge"
	AxisSway      Axis = "sway"
	AxisTwist     Axis = "twist"
	AxisRoll      Axis = "roll"
	AxisPitch     Axis = "pitch"
	AxisVibrate   Axis = "vibrate"
	AxisValve     Axis = "valve"
	AxisSuction   Axis = "suction"
	AxisLubricate Axis = "lubricate"
)

type Status string

const (
	StatusPlayable Status = "playable"
	StatusInvalid  Status = "invalid"
)

type Limits struct {
	MaxBytes   int64
	MaxActions int
}

type Action struct {
	AtMS     int64 `json:"at"`
	Position int   `json:"pos"`
}

type Result struct {
	Status          Status
	Version         string
	Inverted        bool
	Range           int
	Actions         []Action
	ActionCount     int
	OutOfRangeCount int
	FirstAtMS       int64
	LastAtMS        int64
	MinPosition     int
	MaxPosition     int
	Summary         Summary
}

type Summary struct {
	Version          string  `json:"version"`
	Heatmap          []int   `json:"heatmap"`
	AverageSpeed     float64 `json:"averageSpeed"`
	PeakSpeed        float64 `json:"peakSpeed"`
	ActiveDurationMS int64   `json:"activeDurationMs"`
}

func CanonicalJSON(result Result) ([]byte, error) {
	return json.Marshal(struct {
		Version  string   `json:"version,omitempty"`
		Inverted bool     `json:"inverted"`
		Range    int      `json:"range"`
		Actions  []Action `json:"actions"`
	}{Version: result.Version, Inverted: result.Inverted, Range: result.Range, Actions: result.Actions})
}

type diagnosticError struct {
	code string
	err  error
}

func (err diagnosticError) Error() string { return err.err.Error() }
func (err diagnosticError) Unwrap() error { return err.err }

func DiagnosticCode(err error) string {
	var diagnostic diagnosticError
	if errors.As(err, &diagnostic) {
		return diagnostic.code
	}
	return ""
}

type rawAction struct {
	At  json.Number `json:"at"`
	Pos json.Number `json:"pos"`
}

type rawScript struct {
	Version  json.RawMessage `json:"version"`
	Inverted bool            `json:"inverted"`
	Range    *float64        `json:"range"`
	Actions  []rawAction     `json:"actions"`
}

func Parse(reader io.Reader, limits Limits, durationMS int64) (Result, error) {
	if limits.MaxBytes <= 0 || limits.MaxActions <= 0 || durationMS < 0 {
		return Result{}, diagnosticError{code: "limits_invalid", err: errors.New("timed-action parser limits are invalid")}
	}
	payload, err := io.ReadAll(io.LimitReader(reader, limits.MaxBytes+1))
	if err != nil {
		return Result{}, fmt.Errorf("read timed-action payload: %w", err)
	}
	if int64(len(payload)) > limits.MaxBytes {
		return Result{}, diagnosticError{code: "bytes_limit", err: errors.New("timed-action payload exceeds its byte limit")}
	}
	payload = bytes.TrimPrefix(payload, []byte{0xef, 0xbb, 0xbf})
	decoder := json.NewDecoder(bytes.NewReader(payload))
	var raw rawScript
	if err := decoder.Decode(&raw); err != nil {
		return Result{}, diagnosticError{code: "json_invalid", err: errors.New("timed-action payload is invalid JSON")}
	}
	if len(raw.Actions) == 0 {
		return Result{}, diagnosticError{code: "actions_empty", err: errors.New("timed-action payload has no actions")}
	}
	if len(raw.Actions) > limits.MaxActions {
		return Result{}, diagnosticError{code: "actions_limit", err: errors.New("timed-action payload exceeds its action limit")}
	}
	rangeValue := 100
	if raw.Range != nil {
		if !integerInRange(*raw.Range, 0, 100) {
			return Result{}, diagnosticError{code: "range_invalid", err: errors.New("timed-action range is invalid")}
		}
		rangeValue = int(*raw.Range)
	}
	actions := make([]Action, 0, len(raw.Actions))
	outOfRange := 0
	minPosition, maxPosition := 100, 0
	for _, item := range raw.Actions {
		at, valid := jsonIntegerInRange(item.At, 0, math.MaxInt64)
		if !valid {
			return Result{}, diagnosticError{code: "timestamp_invalid", err: errors.New("timed-action timestamp is invalid")}
		}
		position, valid := jsonIntegerInRange(item.Pos, 0, 100)
		if !valid {
			return Result{}, diagnosticError{code: "position_invalid", err: errors.New("timed-action position is invalid")}
		}
		action := Action{AtMS: at, Position: int(position)}
		if durationMS > 0 && action.AtMS > durationMS {
			outOfRange++
			continue
		}
		actions = append(actions, action)
		minPosition = min(minPosition, action.Position)
		maxPosition = max(maxPosition, action.Position)
	}
	if len(actions) == 0 {
		return Result{}, diagnosticError{code: "timeline_empty", err: errors.New("timed-action payload has no actions inside the media timeline")}
	}
	sort.SliceStable(actions, func(left, right int) bool { return actions[left].AtMS < actions[right].AtMS })
	result := Result{
		Status: StatusPlayable, Version: normalizeVersion(raw.Version), Inverted: raw.Inverted, Range: rangeValue,
		Actions: actions, ActionCount: len(raw.Actions), OutOfRangeCount: outOfRange,
		FirstAtMS: actions[0].AtMS, LastAtMS: actions[len(actions)-1].AtMS,
		MinPosition: minPosition, MaxPosition: maxPosition,
	}
	result.Summary = summarize(actions)
	return result, nil
}

func summarize(actions []Action) Summary {
	summary := Summary{Version: SummaryVersion, Heatmap: make([]int, SummaryBuckets)}
	if len(actions) < 2 {
		return summary
	}
	duration := actions[len(actions)-1].AtMS - actions[0].AtMS
	if duration <= 0 {
		return summary
	}
	intensity := make([]float64, SummaryBuckets)
	bucketDuration := float64(duration) / SummaryBuckets
	totalDistance := 0.0
	for index := 1; index < len(actions); index++ {
		elapsed := actions[index].AtMS - actions[index-1].AtMS
		if elapsed <= 0 {
			continue
		}
		distance := math.Abs(float64(actions[index].Position - actions[index-1].Position))
		speed := distance * 1000 / float64(elapsed)
		totalDistance += distance
		summary.PeakSpeed = math.Max(summary.PeakSpeed, speed)
		if distance > 0 {
			summary.ActiveDurationMS += elapsed
		}
		segmentStart := float64(actions[index-1].AtMS - actions[0].AtMS)
		segmentEnd := float64(actions[index].AtMS - actions[0].AtMS)
		firstBucket := min(SummaryBuckets-1, max(0, int(segmentStart/bucketDuration)))
		lastBucket := min(SummaryBuckets-1, max(0, int(math.Ceil(segmentEnd/bucketDuration)-1)))
		for bucket := firstBucket; bucket <= lastBucket; bucket++ {
			bucketStart := float64(bucket) * bucketDuration
			bucketEnd := float64(bucket+1) * bucketDuration
			overlap := math.Max(0, math.Min(segmentEnd, bucketEnd)-math.Max(segmentStart, bucketStart))
			if overlap > 0 {
				// Integrating distance over each time bucket makes the strip independent of
				// how densely an otherwise identical linear movement was sampled.
				intensity[bucket] += distance * overlap / float64(elapsed)
			}
		}
	}
	summary.AverageSpeed = totalDistance * 1000 / float64(duration)
	peakIntensity := 0.0
	for _, value := range intensity {
		peakIntensity = math.Max(peakIntensity, value)
	}
	if peakIntensity > 0 {
		for index, value := range intensity {
			summary.Heatmap[index] = int(math.Round(value * 100 / peakIntensity))
		}
	}
	return summary
}

func integerInRange(value float64, minimum float64, maximum float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= minimum && value <= maximum && math.Trunc(value) == value
}

func jsonIntegerInRange(value json.Number, minimum int64, maximum int64) (int64, bool) {
	// The JSON decoder has already validated the number's decimal grammar.
	mantissa := value.String()
	exponent := int64(0)
	if index := strings.IndexAny(mantissa, "eE"); index >= 0 {
		var err error
		exponent, err = strconv.ParseInt(mantissa[index+1:], 10, 64)
		if err != nil {
			// Preserve math/big's exponent-overflow rejection, even for zero.
			return 0, false
		}
		mantissa = mantissa[:index]
	}
	negative := strings.HasPrefix(mantissa, "-")
	if negative {
		mantissa = mantissa[1:]
	}
	first, last := -1, -1
	digitCount, leadingZeros, trailingZeros, fractionDigits := 0, 0, 0, 0
	fractional := false
	for index := 0; index < len(mantissa); index++ {
		digit := mantissa[index]
		if digit == '.' {
			fractional = true
			continue
		}
		digitCount++
		if fractional {
			fractionDigits++
		}
		if digit == '0' {
			trailingZeros++
			if first < 0 {
				leadingZeros++
			}
		} else {
			if first < 0 {
				first = index
			}
			last, trailingZeros = index, 0
		}
	}
	if digitCount == 0 {
		return 0, false
	}
	if first < 0 {
		return 0, minimum <= 0 && maximum >= 0
	}
	if exponent < math.MinInt64+int64(fractionDigits) {
		return 0, false
	}
	scale := exponent - int64(fractionDigits)
	// Preserve the former dependency's nonzero decimal-power limit before
	// cancellation. This is a net scale check, not a token or exponent cap.
	if scale < -1_000_000 || scale > 1_000_000 {
		return 0, false
	}
	significantDigits := digitCount - leadingZeros - trailingZeros
	if scale < -int64(trailingZeros) || significantDigits > 19 || scale > 19-int64(digitCount-leadingZeros) {
		return 0, false
	}
	// Only the surviving int64 digits reach ParseInt; no power is expanded.
	var digits [20]byte
	count := 0
	if negative {
		digits[count] = '-'
		count++
	}
	for index := first; index <= last; index++ {
		if mantissa[index] != '.' {
			digits[count] = mantissa[index]
			count++
		}
	}
	for zeros := scale + int64(trailingZeros); zeros > 0; zeros-- {
		digits[count] = '0'
		count++
	}
	parsed, err := strconv.ParseInt(string(digits[:count]), 10, 64)
	return parsed, err == nil && parsed >= minimum && parsed <= maximum
}

func normalizeVersion(raw json.RawMessage) string {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var number json.Number
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&number) == nil {
		if numeric, err := strconv.ParseFloat(number.String(), 64); err == nil && math.Trunc(numeric) == numeric {
			return strconv.FormatInt(int64(numeric), 10)
		}
		return number.String()
	}
	return ""
}

var axisSuffixes = []struct {
	suffix string
	axis   Axis
}{
	{suffix: ".surge.funscript", axis: AxisSurge},
	{suffix: ".sway.funscript", axis: AxisSway},
	{suffix: ".twist.funscript", axis: AxisTwist},
	{suffix: ".roll.funscript", axis: AxisRoll},
	{suffix: ".pitch.funscript", axis: AxisPitch},
	{suffix: ".vib.funscript", axis: AxisVibrate},
	{suffix: ".valve.funscript", axis: AxisValve},
	{suffix: ".suck.funscript", axis: AxisSuction},
	{suffix: ".lube.funscript", axis: AxisLubricate},
	{suffix: ".funscript", axis: AxisStroke},
}

func AxisForSidecar(path string) (string, Axis, bool) {
	base := filepath.Base(filepath.ToSlash(path))
	lower := strings.ToLower(base)
	for _, candidate := range axisSuffixes {
		if strings.HasSuffix(lower, candidate.suffix) {
			stem := base[:len(base)-len(candidate.suffix)]
			if stem == "" {
				return "", "", false
			}
			return stem, candidate.axis, true
		}
	}
	return "", "", false
}

func IsSidecarPath(path string) bool {
	_, _, ok := AxisForSidecar(path)
	return ok
}
