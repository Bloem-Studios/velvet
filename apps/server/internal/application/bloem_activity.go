package application

// Bloem: the play log (internal/bloem/activity) and library maintenance
// (httpapi.SetBloemLibraryMaintenance). One call in application.go after httpapi.New.

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// bloemRetentionDaysVariable names how many days of play log to keep
// (default activity.DefaultRetentionDays; invalid or not positive = default).
const bloemRetentionDaysVariable = "VELVET_BLOEM_PLAY_LOG_RETENTION_DAYS"

// startBloemActivity gives the HTTP handler's playback hooks the play log
// and starts its daily retention, registered with life so Close (or a
// failed startup) clears the play log from httpapi, stops the retention and
// waits for it to exit.
func startBloemActivity(life *lifetimes, database *storage.Database) error {
	store := activity.NewStore(database.BloemSQL())
	httpapi.SetBloemActivity(store)
	httpapi.SetBloemLibraryMaintenance(database)
	days := bloemRetentionDays(os.Getenv(bloemRetentionDaysVariable))
	ctx, cancel := context.WithCancel(context.Background())
	exited := make(chan struct{})
	err := life.run("bloem play log retention", func() {
		go func() {
			defer close(exited)
			activity.RunRetention(ctx, store, days, slog.Default())
		}()
	}, func() error {
		// Requests served while the rest shuts down must not reach a
		// closed pool: the hooks become no-ops first.
		httpapi.SetBloemActivity(nil)
		httpapi.SetBloemLibraryMaintenance(nil)
		cancel()
		<-exited
		return nil
	})
	if err != nil {
		cancel()
	}
	return err
}

// bloemRetentionDays parses the retention setting; empty, invalid and
// non-positive values give activity.DefaultRetentionDays.
func bloemRetentionDays(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return activity.DefaultRetentionDays
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days <= 0 {
		slog.Warn("ignoring invalid "+bloemRetentionDaysVariable, "value", raw,
			"retention_days", activity.DefaultRetentionDays)
		return activity.DefaultRetentionDays
	}
	return days
}
