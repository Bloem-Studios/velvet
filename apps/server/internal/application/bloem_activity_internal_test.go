package application

import (
	"context"
	"slices"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

func TestBloemRetentionDaysDefaultsInvalidValues(t *testing.T) {
	for raw, want := range map[string]int{
		"": activity.DefaultRetentionDays, "30": 30, " 90 ": 90, "0": activity.DefaultRetentionDays,
		"-5": activity.DefaultRetentionDays, "a year": activity.DefaultRetentionDays,
	} {
		if got := bloemRetentionDays(raw); got != want {
			t.Fatalf("bloemRetentionDays(%q) = %d, want %d", raw, got, want)
		}
	}
}

func TestBloemPlayLogRetentionRunsForTheApplicationLifetime(t *testing.T) {
	t.Setenv(bloemRetentionDaysVariable, "30")
	recorded := recordLifetimes("", nil)
	app, err := newApplication(context.Background(), applicationConfiguration(t), buildinfo.Info{Version: "test"},
		Options{}, recorded.life)
	if err != nil {
		t.Fatalf("start application: %v", err)
	}
	if !slices.Contains(recorded.started, "bloem play log retention") {
		t.Fatalf("startup did not own the play log retention: %v", recorded.started)
	}
	if _, ok := httpapi.CurrentBloemActivity().(*activity.Store); !ok {
		t.Fatalf("startup did not give httpapi the play log: %#v", httpapi.CurrentBloemActivity())
	}
	if err := app.Close(); err != nil {
		t.Fatalf("close application: %v", err)
	}
	if store := httpapi.CurrentBloemActivity(); store != nil {
		t.Fatalf("Close left httpapi a play log on a closed database: %#v", store)
	}
	retention := slices.Index(recorded.stopped, "bloem play log retention")
	if retention < 0 || retention > slices.Index(recorded.stopped, "storage") {
		t.Fatalf("play log retention must stop before storage closes: %v", recorded.stopped)
	}
}
