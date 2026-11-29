package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

type waitSampleObserver struct {
	*storage.Database
	done chan struct{}
}

func (observer waitSampleObserver) SampleRequestWaits(ctx context.Context, queries *storage.RequestQueries) ([]storage.RequestWait, error) {
	defer close(observer.done)
	return observer.Database.SampleRequestWaits(ctx, queries)
}

type diagnosticLogs chan string

func (logs diagnosticLogs) Write(p []byte) (int, error) {
	logs <- string(p)
	return len(p), nil
}

func TestSlowRequestLogsOneRedactedSnapshotOfItsPostgresWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dsn := storagetest.DSN(t)
	db, err := storage.Open(ctx, storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	blocker, err := raw.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	const secret = "sentinel-private-value"
	if _, err := blocker.ExecContext(ctx, "LOCK TABLE server_settings IN ACCESS EXCLUSIVE MODE /* "+secret+" */"); err != nil {
		t.Fatal(err)
	}

	logs := make(diagnosticLogs, 16)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(previous)

	var diagnostic slowRequestDiagnostic
	const route = "/api/v1/libraries/{libraryId}/processing"
	request := httptest.NewRequest(http.MethodGet, "/api/v1/libraries/"+secret+"/processing?token="+secret, nil)
	request = request.WithContext(ctx)
	sampled := make(chan struct{})
	const threshold = 200 * time.Millisecond
	tracked, finish := diagnostic.track(request, route, time.Now(), threshold, waitSampleObserver{db, sampled})
	finished := make(chan error, 1)
	go func() {
		_, err := db.GetProcessingPolicy(tracked.Context())
		finished <- err
	}()
	select {
	case <-sampled:
	case <-ctx.Done():
		t.Fatal("slow request did not sample")
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	finish()

	var payload struct {
		Level, Msg, Route string
		Duration          int64                 `json:"duration_ms"`
		Sample            string                `json:"db_sample"`
		Waits             []storage.RequestWait `json:"db_waits"`
	}
	select {
	case output := <-logs:
		if strings.Contains(output, secret) || strings.Contains(output, "server_settings") ||
			strings.Contains(output, "request_id") || strings.Contains(output, "token") || strings.Contains(output, `"pid"`) {
			t.Fatalf("diagnostic exposed request or SQL details: %s", output)
		}
		if err := json.Unmarshal([]byte(output), &payload); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("slow request did not log")
	}
	if payload.Level != "WARN" || payload.Msg != "slow API request" || payload.Route != route ||
		payload.Duration < threshold.Milliseconds() || payload.Sample != "sampled" || len(payload.Waits) != 1 {
		t.Fatalf("slow diagnostic = %+v", payload)
	}
	wait := payload.Waits[0]
	if wait.Type != "Lock" || wait.Event != "relation" || wait.Fingerprint == "" ||
		len(wait.Blockers) != 1 || wait.Blockers[0].Ordinal != 1 || wait.Blockers[0].Command != "LOCK" {
		t.Fatalf("request wait = %+v", wait)
	}

	_, finishBurst := diagnostic.track(request, route, time.Now().Add(-threshold-time.Second), threshold, db)
	finishBurst()
	select {
	case output := <-logs:
		t.Fatalf("extra warning during the rate limit: %s", output)
	case <-time.After(100 * time.Millisecond):
	}
}
