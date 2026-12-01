package httpapi

import (
	"net/url"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestBloemSceneWindowParameters(t *testing.T) {
	now := time.Date(2026, 12, 1, 20, 0, 0, 123456789, time.UTC)
	t.Run("not windowed without offset or snapshot", func(t *testing.T) {
		var params storage.ListScenesPageParams
		windowed, _, ok := bloemSceneWindow(url.Values{"cursor": {"abc"}}, &params, now)
		if windowed || !ok || params.Offset != 0 || params.CreatedBefore != nil {
			t.Fatalf("windowed=%v ok=%v params=%+v", windowed, ok, params)
		}
	})
	t.Run("first window page takes the server's time as its snapshot", func(t *testing.T) {
		var params storage.ListScenesPageParams
		windowed, snapshot, ok := bloemSceneWindow(url.Values{"offset": {"0"}}, &params, now)
		if !windowed || !ok || !snapshot.Equal(now) || params.CreatedBefore == nil || !params.CreatedBefore.Equal(now) {
			t.Fatalf("windowed=%v ok=%v snapshot=%v params=%+v", windowed, ok, snapshot, params)
		}
	})
	t.Run("later pages keep the given snapshot", func(t *testing.T) {
		var params storage.ListScenesPageParams
		given := "2026-12-01T19:00:00.5Z"
		windowed, snapshot, ok := bloemSceneWindow(url.Values{"offset": {"120"}, "snapshot": {given}}, &params, now)
		want, _ := time.Parse(time.RFC3339Nano, given)
		if !windowed || !ok || params.Offset != 120 || !snapshot.Equal(want) || !params.CreatedBefore.Equal(want) {
			t.Fatalf("windowed=%v ok=%v snapshot=%v params=%+v", windowed, ok, snapshot, params)
		}
	})
	for name, values := range map[string]url.Values{
		"negative offset":    {"offset": {"-1"}},
		"offset over bound":  {"offset": {"10000001"}},
		"offset not a count": {"offset": {"ten"}},
		"offset with cursor": {"offset": {"60"}, "cursor": {"abc"}},
		"snapshot not time":  {"offset": {"0"}, "snapshot": {"yesterday"}},
	} {
		t.Run(name, func(t *testing.T) {
			var params storage.ListScenesPageParams
			if _, _, ok := bloemSceneWindow(values, &params, now); ok {
				t.Fatalf("accepted %v", values)
			}
		})
	}
}
