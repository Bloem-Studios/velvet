package userdata

import "testing"

// The cases mirror the user-data plugin's own finished rule: a known duration
// with under five seconds remaining, where a position at or past the end has
// none remaining.
func TestUserDataResumeFinished(t *testing.T) {
	for _, testCase := range []struct {
		name                   string
		positionMS, durationMS int64
		finished               bool
	}{
		{"4999 ms remaining", 55_001, 60_000, true},
		{"5000 ms remaining", 55_000, 60_000, false},
		{"early in the scene", 10_000, 60_000, false},
		{"unknown duration at the start", 0, 0, false},
		{"unknown duration with progress", 90_000, 0, false},
		{"position at the duration", 60_000, 60_000, true},
		{"position past the duration", 70_000, 60_000, true},
		{"short scene from the start", 0, 4_999, true},
	} {
		item := Resume{PositionMS: testCase.positionMS, DurationMS: testCase.durationMS}
		if got := item.Finished(); got != testCase.finished {
			t.Errorf("%s: Finished() = %v, want %v", testCase.name, got, testCase.finished)
		}
	}
}
