// Internal test package so tests can stub Store.now. No import cycle:
// storagetest imports storage, which imports bloem/schema but not activity.
package activity

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/bloem/schema"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
)

const (
	testAccount  = "account-digest-a"
	testLibrary  = "library-1"
	testScene    = "scene-1"
	testDuration = int64(3_600_000)
	firefoxLinux = "Mozilla/5.0 (X11; Linux x86_64; rv:132.0) Gecko/20100101 Firefox/132.0"
)

var t0 = time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := sql.Open("pgx", storagetest.DSN(t))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := schema.Migrate(context.Background(), db); err != nil {
		t.Fatalf("migrate bloem schema: %v", err)
	}
	store := NewStore(db)
	store.now = func() time.Time { return t0.Add(24 * time.Hour) }
	return store
}

type playRow struct {
	ID                                         string
	AccountDigest, LibraryID, SceneID          string
	StartedAt, LastActivityAt                  time.Time
	EndedAt                                    *time.Time
	WatchedMS, FurthestMS, LastPosMS, Duration int64
	Completed                                  bool
	Intent, Executor, ExecutorDevice           string
	Width, Height                              int
	Bitrate                                    int64
	ClientIP, UserAgent, DeviceLabel           string
}

func playRows(t *testing.T, store *Store) []playRow {
	t.Helper()
	rows, err := store.db.QueryContext(context.Background(), `SELECT id, account_digest, library_id, scene_id,
		started_at, last_activity_at, ended_at, watched_ms, furthest_position_ms, last_position_ms, duration_ms,
		completed, intent, executor, executor_device, width, height, bitrate, client_ip, user_agent, device_label
		FROM bloem_play_log ORDER BY started_at, id`)
	if err != nil {
		t.Fatalf("query play log: %v", err)
	}
	defer rows.Close()
	var out []playRow
	for rows.Next() {
		var row playRow
		var ended sql.NullTime
		if err := rows.Scan(&row.ID, &row.AccountDigest, &row.LibraryID, &row.SceneID, &row.StartedAt,
			&row.LastActivityAt, &ended, &row.WatchedMS, &row.FurthestMS, &row.LastPosMS, &row.Duration,
			&row.Completed, &row.Intent, &row.Executor, &row.ExecutorDevice, &row.Width, &row.Height,
			&row.Bitrate, &row.ClientIP, &row.UserAgent, &row.DeviceLabel); err != nil {
			t.Fatalf("scan play log: %v", err)
		}
		if ended.Valid {
			value := ended.Time
			row.EndedAt = &value
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate play log: %v", err)
	}
	return out
}

func onePlayRow(t *testing.T, store *Store) playRow {
	t.Helper()
	rows := playRows(t, store)
	if len(rows) != 1 {
		t.Fatalf("play log has %d rows, want 1: %+v", len(rows), rows)
	}
	return rows[0]
}

func countLinks(t *testing.T, store *Store, playID string) int {
	t.Helper()
	var count int
	if err := store.db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM bloem_play_log_sessions WHERE play_id = $1`, playID).Scan(&count); err != nil {
		t.Fatalf("count session links: %v", err)
	}
	return count
}

func event(session, kind string, positionMS int64, at time.Time) ActivityEvent {
	return ActivityEvent{SessionID: session, AccountDigest: testAccount, LibraryID: testLibrary,
		SceneID: testScene, Kind: kind, PositionMS: positionMS, DurationMS: testDuration, Rate: 1,
		OccurredAt: at}
}

func record(t *testing.T, store *Store, events ...ActivityEvent) {
	t.Helper()
	for _, e := range events {
		if err := store.RecordActivity(context.Background(), e); err != nil {
			t.Fatalf("RecordActivity(%s %s @%d): %v", e.SessionID, e.Kind, e.PositionMS, err)
		}
	}
}

func TestStartedThenProgressAddsWatchTime(t *testing.T) {
	store := newTestStore(t)
	record(t, store,
		event("s1", "started", 0, t0),
		event("s1", "progress", 15_000, t0.Add(15*time.Second)))
	row := onePlayRow(t, store)
	if row.WatchedMS != 15_000 || row.FurthestMS != 15_000 || row.LastPosMS != 15_000 {
		t.Fatalf("watched/furthest/last = %d/%d/%d, want 15000/15000/15000",
			row.WatchedMS, row.FurthestMS, row.LastPosMS)
	}
	if !row.StartedAt.Equal(t0) || !row.LastActivityAt.Equal(t0.Add(15*time.Second)) {
		t.Fatalf("started/last activity = %v/%v", row.StartedAt, row.LastActivityAt)
	}
	if row.AccountDigest != testAccount || row.LibraryID != testLibrary || row.SceneID != testScene ||
		row.Duration != testDuration || row.EndedAt != nil || row.Completed {
		t.Fatalf("unexpected row %+v", row)
	}
	if links := countLinks(t, store, row.ID); links != 1 {
		t.Fatalf("session links = %d, want 1", links)
	}
}

func TestSeekForwardAddsNoWatchTime(t *testing.T) {
	store := newTestStore(t)
	record(t, store,
		event("s1", "started", 0, t0),
		event("s1", "progress", 15_000, t0.Add(15*time.Second)))
	before := onePlayRow(t, store).WatchedMS
	record(t, store, event("s1", "progress", 615_000, t0.Add(30*time.Second)))
	after := onePlayRow(t, store)
	if grew := after.WatchedMS - before; grew > 20_000 || grew < 0 {
		t.Fatalf("watched_ms grew by %d across a 600 s seek in 15 s, want 0..20000", grew)
	}
	if after.FurthestMS != 615_000 {
		t.Fatalf("furthest = %d, want 615000", after.FurthestMS)
	}
	// A seek backwards adds nothing and keeps the furthest position.
	record(t, store, event("s1", "progress", 100_000, t0.Add(45*time.Second)))
	back := onePlayRow(t, store)
	if back.WatchedMS != after.WatchedMS || back.FurthestMS != 615_000 || back.LastPosMS != 100_000 {
		t.Fatalf("after seek back watched/furthest/last = %d/%d/%d", back.WatchedMS, back.FurthestMS, back.LastPosMS)
	}
}

func TestPausedTimeAddsNothing(t *testing.T) {
	store := newTestStore(t)
	record(t, store,
		event("s1", "started", 0, t0),
		// Ten minutes of wall time, position unchanged: paused.
		event("s1", "progress", 0, t0.Add(10*time.Minute)))
	if watched := onePlayRow(t, store).WatchedMS; watched != 0 {
		t.Fatalf("watched_ms = %d after a pause, want 0", watched)
	}
}

func TestReplayedEventDoesNotAddWatchTime(t *testing.T) {
	store := newTestStore(t)
	progress := event("s1", "progress", 15_000, t0.Add(15*time.Second))
	record(t, store, event("s1", "started", 0, t0), progress)
	first := onePlayRow(t, store)
	record(t, store, progress)
	second := onePlayRow(t, store)
	if second.WatchedMS != first.WatchedMS || !second.LastActivityAt.Equal(first.LastActivityAt) {
		t.Fatalf("replay changed the row: watched %d -> %d, last activity %v -> %v",
			first.WatchedMS, second.WatchedMS, first.LastActivityAt, second.LastActivityAt)
	}
}

func TestOutOfOrderEventIsIgnored(t *testing.T) {
	store := newTestStore(t)
	record(t, store,
		event("s1", "started", 0, t0),
		event("s1", "progress", 15_000, t0.Add(15*time.Second)),
		event("s1", "progress", 30_000, t0.Add(30*time.Second)))
	before := onePlayRow(t, store)
	// The 15 s report arrives again, late.
	record(t, store, event("s1", "progress", 15_000, t0.Add(15*time.Second)))
	// Then the next report: its delta is from 30000, not from the stale 15000.
	record(t, store, event("s1", "progress", 45_000, t0.Add(45*time.Second)))
	after := onePlayRow(t, store)
	if before.WatchedMS != 30_000 || after.WatchedMS != 45_000 {
		t.Fatalf("watched before/after = %d/%d, want 30000/45000", before.WatchedMS, after.WatchedMS)
	}
}

func TestNewSessionWithin30MinutesJoinsViewing(t *testing.T) {
	store := newTestStore(t)
	aLast := t0.Add(60 * time.Second)
	record(t, store,
		event("A", "started", 0, t0),
		event("A", "progress", 60_000, aLast),
		event("A", "stopped", 60_000, aLast))
	bStart := aLast.Add(10 * time.Minute)
	record(t, store,
		event("B", "started", 60_000, bStart),
		event("B", "progress", 90_000, bStart.Add(30*time.Second)))
	row := onePlayRow(t, store)
	if row.WatchedMS != 90_000 {
		t.Fatalf("watched_ms = %d, want 60000 (A) + 30000 (B)", row.WatchedMS)
	}
	if !row.StartedAt.Equal(t0) || row.EndedAt != nil {
		t.Fatalf("started/ended = %v/%v, want %v/nil", row.StartedAt, row.EndedAt, t0)
	}
	if links := countLinks(t, store, row.ID); links != 2 {
		t.Fatalf("session links = %d, want 2", links)
	}
}

func TestSessionAfter30MinutesStartsNewViewing(t *testing.T) {
	store := newTestStore(t)
	aLast := t0.Add(60 * time.Second)
	record(t, store,
		event("A", "started", 0, t0),
		event("A", "progress", 60_000, aLast))
	bStart := aLast.Add(31 * time.Minute)
	record(t, store,
		event("B", "started", 60_000, bStart),
		event("B", "progress", 90_000, bStart.Add(30*time.Second)))
	rows := playRows(t, store)
	if len(rows) != 2 {
		t.Fatalf("play log has %d rows, want 2", len(rows))
	}
	if rows[0].WatchedMS != 60_000 || rows[1].WatchedMS != 30_000 {
		t.Fatalf("watched = %d/%d, want 60000/30000", rows[0].WatchedMS, rows[1].WatchedMS)
	}
}

func TestOtherAccountOrSceneStartsNewViewing(t *testing.T) {
	store := newTestStore(t)
	record(t, store, event("A", "started", 0, t0))
	other := event("B", "started", 0, t0.Add(time.Minute))
	other.AccountDigest = "account-digest-b"
	scene := event("C", "started", 0, t0.Add(time.Minute))
	scene.SceneID = "scene-2"
	record(t, store, other, scene)
	if rows := playRows(t, store); len(rows) != 3 {
		t.Fatalf("play log has %d rows, want 3", len(rows))
	}
}

func TestCompletedAtNinetyPercent(t *testing.T) {
	for _, tt := range []struct {
		furthest int64
		want     bool
	}{{90_000, true}, {89_999, false}} {
		t.Run(fmt.Sprint(tt.furthest), func(t *testing.T) {
			store := newTestStore(t)
			start := event("s1", "started", 0, t0)
			start.DurationMS = 100_000
			progress := event("s1", "progress", tt.furthest, t0.Add(90*time.Second))
			progress.DurationMS = 100_000
			record(t, store, start, progress)
			row := onePlayRow(t, store)
			if row.Completed != tt.want || row.FurthestMS != tt.furthest || row.Duration != 100_000 {
				t.Fatalf("completed/furthest/duration = %v/%d/%d, want %v/%d/100000",
					row.Completed, row.FurthestMS, row.Duration, tt.want, tt.furthest)
			}
		})
	}
}

func TestStoppedSetsEndedAtAndLaterEventClearsIt(t *testing.T) {
	store := newTestStore(t)
	stopAt := t0.Add(20 * time.Second)
	record(t, store,
		event("s1", "started", 0, t0),
		event("s1", "progress", 15_000, t0.Add(15*time.Second)),
		event("s1", "stopped", 20_000, stopAt))
	row := onePlayRow(t, store)
	if row.EndedAt == nil || !row.EndedAt.Equal(stopAt) {
		t.Fatalf("ended_at = %v, want %v", row.EndedAt, stopAt)
	}
	if row.WatchedMS != 20_000 {
		t.Fatalf("watched_ms = %d, want 20000 (stopped counts)", row.WatchedMS)
	}
	// The same session starts again (upstream allows stopped -> started).
	record(t, store, event("s1", "started", 20_000, stopAt.Add(time.Minute)))
	row = onePlayRow(t, store)
	if row.EndedAt != nil {
		t.Fatalf("ended_at = %v after a later event, want nil", row.EndedAt)
	}
	if row.WatchedMS != 20_000 {
		t.Fatalf("watched_ms = %d, want 20000 (started after stopped adds nothing)", row.WatchedMS)
	}
}

func TestEndSessionSetsEndedAtOnce(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	record(t, store, event("s1", "started", 0, t0))
	if err := store.EndSession(ctx, "s1"); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
	row := onePlayRow(t, store)
	if row.EndedAt == nil || !row.EndedAt.Equal(store.now()) {
		t.Fatalf("ended_at = %v, want %v", row.EndedAt, store.now())
	}
	first := *row.EndedAt
	store.now = func() time.Time { return first.Add(time.Hour) }
	if err := store.EndSession(ctx, "s1"); err != nil {
		t.Fatalf("second EndSession: %v", err)
	}
	if row := onePlayRow(t, store); !row.EndedAt.Equal(first) {
		t.Fatalf("second EndSession moved ended_at to %v", row.EndedAt)
	}
	if err := store.EndSession(ctx, "unknown-session"); err != nil {
		t.Fatalf("EndSession(unknown): %v", err)
	}
}

// The web player revokes the session it replaces (seek, source change, idle)
// while the viewing goes on in the new one: revoking a superseded session
// leaves the viewing open; revoking its newest session (admin Stop, policy,
// the owner's last revoke) ends it.
func TestEndSessionEndsViewingOnlyForNewestSession(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	record(t, store,
		event("a", "started", 0, t0),
		event("a", "progress", 15_000, t0.Add(15*time.Second)),
		event("b", "started", 15_000, t0.Add(20*time.Second)),
		event("b", "progress", 30_000, t0.Add(35*time.Second)))
	if err := store.EndSession(ctx, "a"); err != nil {
		t.Fatalf("EndSession(a): %v", err)
	}
	if row := onePlayRow(t, store); row.EndedAt != nil {
		t.Fatalf("revoking superseded session a ended the viewing at %v", row.EndedAt)
	}
	if err := store.EndSession(ctx, "b"); err != nil {
		t.Fatalf("EndSession(b): %v", err)
	}
	if row := onePlayRow(t, store); row.EndedAt == nil || !row.EndedAt.Equal(store.now()) {
		t.Fatalf("revoking newest session b: ended_at = %v, want %v", row.EndedAt, store.now())
	}
}

func TestSessionContextCopiedToPlayRow(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	if err := store.RecordSessionStart(ctx, SessionStart{SessionID: "s1", AccountDigest: testAccount,
		LibraryID: testLibrary, SceneID: testScene, ClientIP: "203.0.113.9", UserAgent: firefoxLinux,
		Intent: "transcode", Executor: "qsv", ExecutorDevice: "/dev/dri/renderD128", Width: 1920,
		Height: 1080, Bitrate: 8_000_000}); err != nil {
		t.Fatalf("RecordSessionStart: %v", err)
	}
	var label string
	if err := store.db.QueryRowContext(ctx, `SELECT device_label FROM bloem_playback_session_context
		WHERE session_id = 's1'`).Scan(&label); err != nil || label != "Firefox on Linux" {
		t.Fatalf("context device_label = %q, %v", label, err)
	}
	record(t, store, event("s1", "started", 0, t0))
	row := onePlayRow(t, store)
	if row.ClientIP != "203.0.113.9" || row.UserAgent != firefoxLinux || row.DeviceLabel != "Firefox on Linux" ||
		row.Intent != "transcode" || row.Executor != "qsv" || row.ExecutorDevice != "/dev/dri/renderD128" ||
		row.Width != 1920 || row.Height != 1080 || row.Bitrate != 8_000_000 {
		t.Fatalf("play row did not copy the session context: %+v", row)
	}

	// A joining session without context (native app, untrusted peer) keeps
	// the row's IP and device; one with context updates the delivery.
	record(t, store, event("s2", "started", 0, t0.Add(time.Minute)))
	if row := onePlayRow(t, store); row.ClientIP != "203.0.113.9" || row.Intent != "transcode" {
		t.Fatalf("context-less session blanked the row: %+v", row)
	}
	if err := store.RecordSessionStart(ctx, SessionStart{SessionID: "s3", AccountDigest: testAccount,
		LibraryID: testLibrary, SceneID: testScene, Intent: "direct", Width: 3840, Height: 2160}); err != nil {
		t.Fatalf("RecordSessionStart s3: %v", err)
	}
	record(t, store, event("s3", "started", 0, t0.Add(2*time.Minute)))
	row = onePlayRow(t, store)
	if row.Intent != "direct" || row.Executor != "" || row.Width != 3840 || row.ClientIP != "203.0.113.9" ||
		row.DeviceLabel != "Firefox on Linux" {
		t.Fatalf("joining session with context: %+v", row)
	}
}

// After a GPU→software fallback upstream's session names the new executor;
// the hook forwards it on each event and the newest event's wins over the
// plan-time context copy.
func TestActivityExecutorOverridesContext(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	if err := store.RecordSessionStart(ctx, SessionStart{SessionID: "s1", AccountDigest: testAccount,
		LibraryID: testLibrary, SceneID: testScene, Intent: "transcode", Executor: "qsv",
		ExecutorDevice: "/dev/dri/renderD128", Width: 1920, Height: 1080}); err != nil {
		t.Fatalf("RecordSessionStart: %v", err)
	}
	started := event("s1", "started", 0, t0)
	started.Executor, started.ExecutorDevice = "qsv", "/dev/dri/renderD128"
	record(t, store, started)
	fallback := event("s1", "progress", 15_000, t0.Add(15*time.Second))
	fallback.Executor = "software"
	record(t, store, fallback)
	row := onePlayRow(t, store)
	if row.Executor != "software" || row.ExecutorDevice != "" {
		t.Fatalf("executor/device = %q/%q, want software/\"\"", row.Executor, row.ExecutorDevice)
	}
	if row.Intent != "transcode" || row.Width != 1920 {
		t.Fatalf("other delivery fields changed: %+v", row)
	}

	// An older event carrying another executor does not overwrite the newest.
	late := event("s2", "started", 0, t0.Add(10*time.Second))
	late.Executor, late.ExecutorDevice = "vaapi", "/dev/dri/renderD129"
	record(t, store, late)
	if row := onePlayRow(t, store); row.Executor != "software" || row.ExecutorDevice != "" {
		t.Fatalf("older event overwrote executor: %q/%q", row.Executor, row.ExecutorDevice)
	}
	// A newer event with neither an executor nor a context keeps it.
	record(t, store, event("s2", "progress", 30_000, t0.Add(30*time.Second)))
	if row := onePlayRow(t, store); row.Executor != "software" || row.ExecutorDevice != "" {
		t.Fatalf("event without executor changed it: %q/%q", row.Executor, row.ExecutorDevice)
	}
}

func TestRecordSessionStartUpserts(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	start := SessionStart{SessionID: "s1", AccountDigest: testAccount, LibraryID: testLibrary,
		SceneID: testScene, Intent: "direct"}
	if err := store.RecordSessionStart(ctx, start); err != nil {
		t.Fatalf("first RecordSessionStart: %v", err)
	}
	start.Intent = "transcode"
	if err := store.RecordSessionStart(ctx, start); err != nil {
		t.Fatalf("second RecordSessionStart: %v", err)
	}
	var count int
	var intent string
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*), MAX(intent) FROM bloem_playback_session_context`).
		Scan(&count, &intent); err != nil {
		t.Fatalf("read context: %v", err)
	}
	if count != 1 || intent != "transcode" {
		t.Fatalf("context rows/intent = %d/%q, want 1/transcode", count, intent)
	}
}

func TestUpsertProfileReplacesFields(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	if err := store.UpsertProfile(ctx, Profile{AccountDigest: testAccount, DisplayName: "Old Name",
		Email: "old@example.com", PreferredUsername: "old"}); err != nil {
		t.Fatalf("first UpsertProfile: %v", err)
	}
	long := strings.Repeat("é", 250)
	if err := store.UpsertProfile(ctx, Profile{AccountDigest: testAccount, DisplayName: "  New Name  ",
		Email: "new@example.com", PreferredUsername: long}); err != nil {
		t.Fatalf("second UpsertProfile: %v", err)
	}
	var count int
	var name, email, username string
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) OVER (), display_name, email, preferred_username
		FROM bloem_account_profiles WHERE account_digest = $1`, testAccount).
		Scan(&count, &name, &email, &username); err != nil {
		t.Fatalf("read profile: %v", err)
	}
	if count != 1 || name != "New Name" || email != "new@example.com" {
		t.Fatalf("profile = %d %q %q", count, name, email)
	}
	if username != strings.Repeat("é", 200) {
		t.Fatalf("preferred_username has %d runes, want 200", len([]rune(username)))
	}
	if err := store.UpsertProfile(ctx, Profile{AccountDigest: "  "}); err == nil {
		t.Fatal("UpsertProfile without an account digest succeeded")
	}
}

func TestUpsertProfileKeepsStoredValuesForEmptyFields(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	if err := store.UpsertProfile(ctx, Profile{AccountDigest: testAccount, DisplayName: "Jim",
		Email: "jim@example.com", PreferredUsername: "jim"}); err != nil {
		t.Fatalf("first UpsertProfile: %v", err)
	}
	if err := store.UpsertProfile(ctx, Profile{AccountDigest: testAccount, DisplayName: "Jim C",
		Email: " ", PreferredUsername: ""}); err != nil {
		t.Fatalf("second UpsertProfile: %v", err)
	}
	var name, email, username string
	if err := store.db.QueryRowContext(ctx, `SELECT display_name, email, preferred_username
		FROM bloem_account_profiles WHERE account_digest = $1`, testAccount).Scan(&name, &email, &username); err != nil {
		t.Fatalf("read profile: %v", err)
	}
	if name != "Jim C" || email != "jim@example.com" || username != "jim" {
		t.Fatalf("profile = %q %q %q, want the new name and the stored email and username", name, email, username)
	}
}

func TestRecordActivityRejectsInvalidEvents(t *testing.T) {
	store := newTestStore(t)
	for name, e := range map[string]ActivityEvent{
		"no session": event("", "started", 0, t0),
		"bad kind":   event("s1", "paused", 0, t0),
	} {
		if err := store.RecordActivity(context.Background(), e); err == nil {
			t.Errorf("%s: RecordActivity succeeded", name)
		}
	}
	if rows := playRows(t, store); len(rows) != 0 {
		t.Fatalf("invalid events wrote %d rows", len(rows))
	}
}

// Two sessions of the same viewing (and a burst on each) reporting at once
// must land on one row with every increment counted.
func TestConcurrentSessionsShareOneViewing(t *testing.T) {
	store := newTestStore(t)
	const sessions = 6
	var wg sync.WaitGroup
	errs := make(chan error, sessions)
	for i := range sessions {
		wg.Go(func() {
			session := fmt.Sprintf("c%d", i)
			ctx := context.Background()
			if err := store.RecordActivity(ctx, event(session, "started", 0, t0)); err != nil {
				errs <- err
				return
			}
			if err := store.RecordActivity(ctx, event(session, "progress", 10_000, t0.Add(10*time.Second))); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent RecordActivity: %v", err)
	}
	row := onePlayRow(t, store)
	if row.WatchedMS != sessions*10_000 {
		t.Fatalf("watched_ms = %d, want %d", row.WatchedMS, sessions*10_000)
	}
	if links := countLinks(t, store, row.ID); links != sessions {
		t.Fatalf("session links = %d, want %d", links, sessions)
	}
}
