package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type writeDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func TestStashPreviewDigestRequiresLowercaseSHA256(t *testing.T) {
	valid := strings.Repeat("a", 64)
	if !validStashPreviewDigest(valid) {
		t.Fatal("valid SHA-256 digest was rejected")
	}
	for _, value := range []string{strings.Repeat("A", 64), strings.Repeat("z", 64), strings.Repeat("a", 63)} {
		if validStashPreviewDigest(value) {
			t.Fatalf("invalid digest %q was accepted", value)
		}
	}
}

func (recorder *writeDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	recorder.deadline = deadline
	return nil
}

func TestConnectedStashPreviewAndApplyExtendTheirResponseWriteDeadlines(t *testing.T) {
	for _, fixture := range []struct {
		name string
		path string
		run  func(*Handler, http.ResponseWriter, *http.Request)
		want time.Duration
	}{
		{name: "preview", path: "/api/v1/libraries/library-1/stash-imports/connection/plan", run: (*Handler).planStashConnection, want: 125 * time.Second},
		{name: "apply", path: "/api/v1/libraries/library-1/stash-imports/connection/apply", run: (*Handler).applyStashConnection, want: 29 * time.Minute},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			startedAt := time.Now()
			base := &writeDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			response := &responseStatusWriter{ResponseWriter: base, status: http.StatusOK}
			request := httptest.NewRequest(http.MethodPost, fixture.path, nil)

			fixture.run(NewTestHandler(t, Dependencies{}), response, request)

			minimum := startedAt.Add(fixture.want - time.Second)
			maximum := startedAt.Add(fixture.want + time.Second)
			if base.deadline.Before(minimum) || base.deadline.After(maximum) {
				t.Fatalf("write deadline = %v, want between %v and %v", base.deadline, minimum, maximum)
			}
		})
	}
}
