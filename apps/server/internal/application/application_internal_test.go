package application

import (
	"context"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestPruneJourneyTimingSamplesAppliesRetentionDays(t *testing.T) {
	ctx := context.Background()
	database, err := storage.Open(ctx, storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	sample := []storage.JourneyTimingSample{{Journey: "app_ready", Platform: "web", Build: "1", DurationMS: 10}}
	for _, recorded := range []time.Time{time.Now().AddDate(0, 0, -31), time.Now().AddDate(0, 0, -29)} {
		if err := database.RecordJourneyTimingSamples(ctx, sample, recorded); err != nil {
			t.Fatal(err)
		}
	}
	(&Application{database: database}).pruneJourneyTimingSamples(ctx, 30)
	summary, err := database.SummarizeJourneyTimings(ctx, time.Now().AddDate(-1, 0, 0))
	if err != nil || len(summary) != 1 || summary[0].Count != 1 {
		t.Fatalf("retained samples = %#v, %v", summary, err)
	}
}
