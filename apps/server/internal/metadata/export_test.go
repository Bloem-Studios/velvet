package metadata

import "time"

// SetRunDeadlinesForTest shortens a plugin run's deadline and the time a
// website gallery walk leaves for saving, and returns the restore.
func SetRunDeadlinesForTest(run, reserve time.Duration) func() {
	previousRun, previousReserve := pluginRunTimeout, imageSetRefReserve
	pluginRunTimeout, imageSetRefReserve = run, reserve
	return func() { pluginRunTimeout, imageSetRefReserve = previousRun, previousReserve }
}

// SetStudioRefreshClockForTest fixes the clock that picks a studio
// refresh's hour bucket.
func SetStudioRefreshClockForTest(refreshes *StudioRefreshes, now func() time.Time) {
	refreshes.now = now
}
