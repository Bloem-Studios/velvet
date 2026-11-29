package storage

import (
	"sync"
	"time"
)

const (
	performerIdentityQuietWindow    = 2 * time.Second
	performerIdentityMaxDeferral    = 10 * time.Minute
	performerIdentityLockWaitBudget = 2 * time.Second
	performerIdentityBusyDelay      = 5 * time.Second
)

type metadataApplyActivity struct {
	mu        sync.Mutex
	libraries map[string]libraryApplyActivity
}

type libraryApplyActivity struct {
	active          int
	finished        time.Time
	deferredSince   time.Time
	fallbackRunning bool
}

func (activity libraryApplyActivity) quiet(now time.Time) bool {
	return activity.active == 0 && now.Sub(activity.finished) >= performerIdentityQuietWindow
}

// begin counts applies just before they join the library lock queue, through
// transaction completion. A busy library stays on the deferral clock until
// a drain sees it quiet, even if there was a gap between recovery passes.
func (activity *metadataApplyActivity) begin(libraryID string) func() {
	activity.mu.Lock()
	now := time.Now()
	if activity.libraries == nil {
		activity.libraries = make(map[string]libraryApplyActivity)
	}
	library := activity.libraries[libraryID]
	if library.deferredSince.IsZero() {
		library.deferredSince = now
	}
	library.active++
	activity.libraries[libraryID] = library
	activity.mu.Unlock()
	return func() {
		activity.mu.Lock()
		library := activity.libraries[libraryID]
		library.active--
		library.finished = time.Now()
		activity.libraries[libraryID] = library
		activity.mu.Unlock()
	}
}

func (activity *metadataApplyActivity) deferredLibraries(now time.Time) []string {
	activity.mu.Lock()
	defer activity.mu.Unlock()
	deferred := []string{}
	for libraryID, library := range activity.libraries {
		if library.fallbackRunning {
			deferred = append(deferred, libraryID)
		} else if library.quiet(now) {
			delete(activity.libraries, libraryID)
		} else if now.Sub(library.deferredSince) < performerIdentityMaxDeferral {
			deferred = append(deferred, libraryID)
		}
	}
	return deferred
}

// admit rechecks activity immediately before starting each check.
func (activity *metadataApplyActivity) admit(libraryID string, now time.Time) (performerIdentityLockMode, bool) {
	activity.mu.Lock()
	defer activity.mu.Unlock()
	library := activity.libraries[libraryID]
	if library.fallbackRunning {
		return performerIdentityLockNowait, false
	}
	if library.quiet(now) {
		return performerIdentityLockNowait, true
	}
	if now.Sub(library.deferredSince) < performerIdentityMaxDeferral {
		return performerIdentityLockNowait, false
	}
	library.fallbackRunning = true
	activity.libraries[libraryID] = library
	return performerIdentityLockBoundedWait, true
}

// finishFallback releases the library's admission. Only a completed check
// starts a new deferral window.
func (activity *metadataApplyActivity) finishFallback(libraryID string, checked bool) {
	activity.mu.Lock()
	defer activity.mu.Unlock()
	library := activity.libraries[libraryID]
	library.fallbackRunning = false
	if checked {
		library.deferredSince = time.Now()
	}
	activity.libraries[libraryID] = library
}
