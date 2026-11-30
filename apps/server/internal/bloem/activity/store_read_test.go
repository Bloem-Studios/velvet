package activity

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// liveFixture is Core storage and a Store on the same test database, with
// one library and two scenes that playback sessions can name.
type liveFixture struct {
	database *storage.Database
	store    *Store
	now      time.Time
	library  storage.Library
	scenes   []fixtureScene
}

type fixtureScene struct {
	scene        storage.Scene
	editionID    string
	presentation string
	rendition    string
	blobID       string
	locationID   string
}

func newLiveFixture(t *testing.T, libraryName string, titles ...string) *liveFixture {
	t.Helper()
	database, dsn := storagetest.OpenDSN(t)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db)
	// Upstream sessions are created at the real time; read them a little
	// later, at a fixed instant.
	now := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	store.now = func() time.Time { return now }
	fixture := &liveFixture{database: database, store: store, now: now}
	fixture.library, fixture.scenes = seedLibrary(t, database, libraryName, titles...)
	return fixture
}

// seedLibrary creates a library with a filesystem source and one playable
// scene per title through Core's own storage APIs.
func seedLibrary(t *testing.T, database *storage.Database, name string, titles ...string) (storage.Library,
	[]fixtureScene) {
	t.Helper()
	ctx := context.Background()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: name})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: name + " source", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatalf("create library source: %v", err)
	}
	now := time.Now().UTC()
	var files []storage.ObservedFile
	for i := range titles {
		files = append(files, storage.ObservedFile{LibraryID: library.ID, SourceID: source.ID,
			RelativePath: fmt.Sprintf("scene-%d.mp4", i), SHA256: fmt.Sprintf("%064x", len(name)*1000+i+1),
			Size: 42, ModifiedAt: now, ObservedAt: now})
	}
	if err := database.CommitObservedFiles(ctx, files); err != nil {
		t.Fatalf("commit observed files: %v", err)
	}
	locations, err := database.ListFileLocations(ctx, library.ID)
	if err != nil {
		t.Fatalf("list file locations: %v", err)
	}
	byPath := map[string]storage.FileLocation{}
	for _, location := range locations {
		byPath[location.RelativePath] = location
	}
	var scenes []fixtureScene
	for i, title := range titles {
		location := byPath[fmt.Sprintf("scene-%d.mp4", i)]
		graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
			LibraryID: library.ID, Title: title, Editions: []storage.CreateEditionParams{{Name: "Original",
				Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
					StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
					Renditions: []storage.CreateRenditionParams{{BlobID: location.BlobID, Label: "Original",
						Container: "mp4", VideoCodec: "hevc", AudioCodec: "ac3", Width: 1920, Height: 1080,
						Bitrate: 8_000_000, DurationMS: 60_000}},
				}}}},
		})
		if err != nil {
			t.Fatalf("create scene %q: %v", title, err)
		}
		edition := graph.Editions[0]
		presentation := edition.Presentations[0]
		rendition := presentation.Renditions[0]
		scenes = append(scenes, fixtureScene{scene: graph.Scene, editionID: edition.Edition.ID,
			presentation: presentation.Presentation.ID, rendition: rendition.Rendition.ID,
			blobID: rendition.Rendition.BlobID, locationID: location.ID})
	}
	return library, scenes
}

func digest(letter string) string { return strings.Repeat(letter, 64) }

func newUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("random uuid: %v", err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// session creates an upstream playback session for owner on scene i and
// reports the given activity kinds through Core's activity API.
func (f *liveFixture) session(t *testing.T, owner string, i int, kinds ...string) storage.PlaybackSession {
	t.Helper()
	ctx := context.Background()
	scene := f.scenes[i]
	created, err := f.database.CreatePlaybackSession(ctx, storage.CreatePlaybackSessionParams{
		LibraryID: f.library.ID, SceneID: scene.scene.ID, EditionID: scene.editionID,
		PresentationID: scene.presentation, RenditionID: scene.rendition, BlobID: scene.blobID,
		SelectedLocationID: scene.locationID, OwnerSubjectDigest: owner, Intent: "transcode",
		Executor: "vaapi", ExecutorDevice: "/dev/dri/renderD128", Bitrate: 6_000_000,
		RenditionWidth: 1280, RenditionHeight: 720, Lifetime: 6 * time.Hour})
	if err != nil {
		t.Fatalf("create playback session: %v", err)
	}
	for sequence, kind := range kinds {
		if _, err := f.database.RecordPlaybackActivity(ctx, created.ID, owner, false, storage.PlaybackActivityInput{
			EventID: newUUID(t), Sequence: int64(sequence + 1), Kind: kind,
			PositionMS: int64(sequence) * 15_000, DurationMS: 60_000, PlaybackRate: 1}); err != nil {
			t.Fatalf("record %s activity: %v", kind, err)
		}
	}
	return created
}

// setUpstream overwrites one column of an upstream session for states the
// API cannot reach at the real time (a stale report, an expired session).
func (f *liveFixture) setUpstream(t *testing.T, id, column string, value any) {
	t.Helper()
	if _, err := f.store.db.ExecContext(context.Background(),
		`UPDATE playback_sessions SET `+column+` = $2 WHERE id = $1`, id, value); err != nil {
		t.Fatalf("update playback session %s: %v", column, err)
	}
}

func rfc3339(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }

func liveIDs(items []LiveSession) []string {
	var ids []string
	for _, item := range items {
		ids = append(ids, item.SessionID)
	}
	return ids
}

func TestListLiveShowsOnlyRecentActiveSessions(t *testing.T) {
	ctx := context.Background()
	f := newLiveFixture(t, "Films", "The Long Night", "Short Day")
	owner := digest("a")

	active := f.session(t, owner, 0, "started", "progress")
	f.setUpstream(t, active.ID, "activity_occurred_at", rfc3339(f.now.Add(-10*time.Second)))
	stopped := f.session(t, owner, 1, "started", "progress", "stopped")
	revoked := f.session(t, owner, 1, "started", "progress")
	if err := f.database.RevokePlaybackSession(ctx, revoked.ID, "", true); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	failed := f.session(t, owner, 1, "started", "progress")
	f.setUpstream(t, failed.ID, "status", "failed")
	stale := f.session(t, owner, 1, "started", "progress")
	f.setUpstream(t, stale.ID, "activity_occurred_at", rfc3339(f.now.Add(-5*time.Minute)))
	expired := f.session(t, owner, 1, "started", "progress")
	f.setUpstream(t, expired.ID, "expires_at", rfc3339(f.now.Add(-time.Minute)))
	f.session(t, owner, 1) // planned, never reported

	if err := f.store.RecordSessionStart(ctx, SessionStart{SessionID: active.ID, AccountDigest: owner,
		LibraryID: f.library.ID, SceneID: f.scenes[0].scene.ID, ClientIP: "203.0.113.9",
		UserAgent: firefoxLinux, Intent: "direct", Executor: "none", Width: 3840, Height: 2160,
		Bitrate: 40_000_000}); err != nil {
		t.Fatalf("RecordSessionStart: %v", err)
	}
	if err := f.store.UpsertProfile(ctx, Profile{AccountDigest: owner, DisplayName: "Ada Lovelace",
		Email: "ada@example.com"}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}

	items, err := f.store.ListLive(ctx)
	if err != nil {
		t.Fatalf("ListLive: %v", err)
	}
	if len(items) != 1 || items[0].SessionID != active.ID {
		t.Fatalf("live = %v, want only %s (not stopped %s, revoked %s, failed %s, stale %s, expired %s)",
			liveIDs(items), active.ID, stopped.ID, revoked.ID, failed.ID, stale.ID, expired.ID)
	}
	got := items[0]
	want := LiveSession{SessionID: active.ID, AccountDigest: owner, DisplayName: "Ada Lovelace",
		Email: "ada@example.com", LibraryID: f.library.ID, LibraryName: "Films", SceneID: f.scenes[0].scene.ID,
		// Executor and device are upstream's, not the context's "none".
		SceneTitle: "The Long Night", Kind: "progress", Intent: "direct", Executor: "vaapi",
		ExecutorDevice: "/dev/dri/renderD128", ClientIP: "203.0.113.9", DeviceLabel: DeviceLabel(firefoxLinux),
		PositionMS: 15_000, DurationMS: 60_000,
		Width: 3840, Height: 2160, Bitrate: 40_000_000}
	gotTimes := [2]time.Time{got.StartedAt, got.LastActivityAt}
	got.StartedAt, got.LastActivityAt = time.Time{}, time.Time{}
	if got != want {
		t.Fatalf("live session\n got %+v\nwant %+v", got, want)
	}
	if !gotTimes[0].Equal(active.CreatedAt) {
		t.Fatalf("StartedAt = %v, want session created_at %v", gotTimes[0], active.CreatedAt)
	}
	if !gotTimes[1].Equal(f.now.Add(-10 * time.Second)) {
		t.Fatalf("LastActivityAt = %v, want %v", gotTimes[1], f.now.Add(-10*time.Second))
	}
}

func TestListLiveWithoutContextOrProfile(t *testing.T) {
	ctx := context.Background()
	f := newLiveFixture(t, "Series", "Pilot")
	older := f.session(t, digest("b"), 0, "started")
	f.setUpstream(t, older.ID, "activity_occurred_at", rfc3339(f.now.Add(-80*time.Second)))
	newer := f.session(t, digest("c"), 0, "started", "progress")
	f.setUpstream(t, newer.ID, "activity_occurred_at", rfc3339(f.now.Add(-2*time.Second)))

	items, err := f.store.ListLive(ctx)
	if err != nil {
		t.Fatalf("ListLive: %v", err)
	}
	if ids := liveIDs(items); len(ids) != 2 || ids[0] != newer.ID || ids[1] != older.ID {
		t.Fatalf("live = %v, want [%s %s] (newest activity first)", ids, newer.ID, older.ID)
	}
	got := items[1]
	if got.Kind != "started" || got.DisplayName != "" || got.Email != "" || got.ClientIP != "" ||
		got.DeviceLabel != "" || got.AccountDigest != digest("b") {
		t.Fatalf("context-less session = %+v", got)
	}
	// Delivery falls back to the upstream session's own columns.
	if got.Intent != "transcode" || got.Executor != "vaapi" || got.ExecutorDevice != "/dev/dri/renderD128" ||
		got.Width != 1280 || got.Height != 720 || got.Bitrate != 6_000_000 {
		t.Fatalf("upstream delivery = %+v", got)
	}
	if got.SceneTitle != "Pilot" || got.LibraryName != "Series" || got.DurationMS != 60_000 {
		t.Fatalf("joined names = %+v", got)
	}
}

// A stalled GPU encode falls back to software: upstream rewrites the
// session's executor after the context was recorded at plan time. Now
// Playing shows what serves the session now, not what was planned.
func TestListLiveFollowsUpstreamExecutorChange(t *testing.T) {
	ctx := context.Background()
	f := newLiveFixture(t, "Films", "The Long Night")
	owner := digest("a")
	session := f.session(t, owner, 0, "started", "progress")
	if err := f.store.RecordSessionStart(ctx, SessionStart{SessionID: session.ID, AccountDigest: owner,
		LibraryID: f.library.ID, SceneID: f.scenes[0].scene.ID, ClientIP: "203.0.113.9",
		UserAgent: firefoxLinux, Intent: "transcode", Executor: "vaapi", ExecutorDevice: "/dev/dri/renderD128",
		Width: 1280, Height: 720, Bitrate: 6_000_000}); err != nil {
		t.Fatalf("RecordSessionStart: %v", err)
	}
	if err := f.database.SetPlaybackSessionExecutor(ctx, session.ID, "software"); err != nil {
		t.Fatalf("SetPlaybackSessionExecutor: %v", err)
	}
	items, err := f.store.ListLive(ctx)
	if err != nil {
		t.Fatalf("ListLive: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("live = %v, want [%s]", liveIDs(items), session.ID)
	}
	got := items[0]
	if got.Executor != "software" || got.ExecutorDevice != "" {
		t.Fatalf("executor/device = %q/%q, want software/\"\" (upstream's after the fallback)",
			got.Executor, got.ExecutorDevice)
	}
	if got.ClientIP != "203.0.113.9" || got.DeviceLabel != DeviceLabel(firefoxLinux) {
		t.Fatalf("IP/device label = %q/%q, want the context's", got.ClientIP, got.DeviceLabel)
	}
}

// historyFixture records seven viewings through RecordActivity: accounts a
// and b, libraries 1 and 2, one per hour from t0, with titles, completion
// and intent varying. Viewing 3 has two sessions.
type historyRow struct {
	session, account, library, scene, intent string
	at                                       time.Time
	position                                 int64
}

func seedHistory(t *testing.T) (*Store, []historyRow, map[string]string) {
	t.Helper()
	f := newLiveFixture(t, "Films", "The Long Night", "Short Day", "Night Shift")
	ctx := context.Background()
	lib2, scenes2 := seedLibrary(t, f.database, "Documentaries", "Ocean NIGHTS", "Deserts")
	store := f.store
	store.now = func() time.Time { return t0.Add(24 * time.Hour) }
	s := func(i int) string { return f.scenes[i].scene.ID }
	d := func(i int) string { return scenes2[i].scene.ID }
	rows := []historyRow{
		{"h0", digest("a"), f.library.ID, s(0), "direct", t0, 95_000},                    // completed
		{"h1", digest("a"), f.library.ID, s(1), "transcode", t0.Add(time.Hour), 10_000},  // partial
		{"h2", digest("b"), f.library.ID, s(2), "direct", t0.Add(2 * time.Hour), 90_000}, // completed
		{"h3", digest("b"), lib2.ID, d(0), "remux", t0.Add(3 * time.Hour), 20_000},       // partial
		{"h4", digest("a"), lib2.ID, d(1), "direct", t0.Add(4 * time.Hour), 99_000},      // completed
		{"h5", digest("b"), f.library.ID, s(0), "transcode", t0.Add(5 * time.Hour), 5_000},
		{"h6", digest("a"), lib2.ID, d(0), "direct", t0.Add(6 * time.Hour), 30_000},
	}
	for _, row := range rows {
		if err := store.RecordSessionStart(ctx, SessionStart{SessionID: row.session, AccountDigest: row.account,
			LibraryID: row.library, SceneID: row.scene, Intent: row.intent}); err != nil {
			t.Fatalf("RecordSessionStart %s: %v", row.session, err)
		}
		for _, e := range []ActivityEvent{
			{Kind: "started", PositionMS: 0, OccurredAt: row.at.Add(-10 * time.Minute)},
			{Kind: "progress", PositionMS: row.position, OccurredAt: row.at},
		} {
			e.SessionID, e.AccountDigest, e.LibraryID, e.SceneID = row.session, row.account, row.library, row.scene
			e.DurationMS, e.Rate = 100_000, 1
			record(t, store, e)
		}
	}
	// A second session of viewing h3 (a retry) joins it.
	record(t, store, ActivityEvent{SessionID: "h3b", AccountDigest: digest("b"), LibraryID: lib2.ID,
		SceneID: d(0), Kind: "started", PositionMS: 20_000, DurationMS: 100_000, Rate: 1,
		OccurredAt: t0.Add(3*time.Hour + time.Minute)})
	rows[3].at = t0.Add(3*time.Hour + time.Minute)
	if err := store.UpsertProfile(ctx, Profile{AccountDigest: digest("a"), DisplayName: "Ada",
		Email: "ada@example.com"}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	ids := map[string]string{"lib1": f.library.ID, "lib2": lib2.ID}
	return store, rows, ids
}

// historyKeys names each entry by its seeded session's row (h0…h6), via the
// entry's last activity time.
func historyKeys(t *testing.T, rows []historyRow, items []HistoryEntry) []string {
	t.Helper()
	var keys []string
	for _, item := range items {
		key := "?"
		for _, row := range rows {
			if item.LastActivityAt.Equal(row.at) {
				key = row.session
			}
		}
		keys = append(keys, key)
	}
	return keys
}

func listHistory(t *testing.T, store *Store, filter HistoryFilter) HistoryPage {
	t.Helper()
	page, err := store.ListHistory(context.Background(), filter)
	if err != nil {
		t.Fatalf("ListHistory(%+v): %v", filter, err)
	}
	return page
}

func TestHistoryFiltersAndPaging(t *testing.T) {
	store, rows, ids := seedHistory(t)
	yes, no := true, false
	from, to := t0.Add(2*time.Hour), t0.Add(5*time.Hour)
	cases := []struct {
		name   string
		filter HistoryFilter
		want   string
	}{
		{"all", HistoryFilter{}, "h6 h5 h4 h3 h2 h1 h0"},
		{"account", HistoryFilter{AccountDigest: digest("a")}, "h6 h4 h1 h0"},
		{"library", HistoryFilter{LibraryID: ids["lib2"]}, "h6 h4 h3"},
		{"scene", HistoryFilter{SceneID: rows[0].scene}, "h5 h0"},
		{"query is a case-insensitive title substring", HistoryFilter{Query: "nIgHt"}, "h6 h5 h3 h2 h0"},
		{"query matches literally", HistoryFilter{Query: "%"}, ""},
		{"completed", HistoryFilter{Completed: &yes}, "h4 h2 h0"},
		{"partial", HistoryFilter{Completed: &no}, "h6 h5 h3 h1"},
		{"intent", HistoryFilter{Intent: "transcode"}, "h5 h1"},
		{"from inclusive, to exclusive", HistoryFilter{From: &from, To: &to}, "h4 h3 h2"},
		{"combined", HistoryFilter{AccountDigest: digest("b"), LibraryID: ids["lib1"], Completed: &no}, "h5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page := listHistory(t, store, tc.filter)
			if got := strings.Join(historyKeys(t, rows, page.Items), " "); got != tc.want {
				t.Fatalf("rows = %q, want %q", got, tc.want)
			}
			if page.NextCursor != "" {
				t.Fatalf("NextCursor = %q on the last page", page.NextCursor)
			}
		})
	}

	var seen []string
	var sizes []int
	filter := HistoryFilter{Limit: 3}
	for range 5 {
		page := listHistory(t, store, filter)
		sizes = append(sizes, len(page.Items))
		seen = append(seen, historyKeys(t, rows, page.Items)...)
		if page.NextCursor == "" {
			break
		}
		filter.Cursor = page.NextCursor
	}
	if fmt.Sprint(sizes) != "[3 3 1]" || strings.Join(seen, " ") != "h6 h5 h4 h3 h2 h1 h0" {
		t.Fatalf("pages of 3: sizes %v, rows %v", sizes, seen)
	}

	// Rows sharing a last activity time page by id, without loss.
	if _, err := store.db.Exec(`UPDATE bloem_play_log SET last_activity_at = $1`, t0); err != nil {
		t.Fatalf("flatten times: %v", err)
	}
	var tied []string
	filter = HistoryFilter{Limit: 2}
	for range 10 {
		page := listHistory(t, store, filter)
		for _, item := range page.Items {
			tied = append(tied, item.ID)
		}
		if page.NextCursor == "" {
			break
		}
		filter.Cursor = page.NextCursor
	}
	unique := map[string]bool{}
	for i, id := range tied {
		unique[id] = true
		if i > 0 && tied[i-1] <= id {
			t.Fatalf("tied rows not in id DESC order: %v", tied)
		}
	}
	if len(tied) != 7 || len(unique) != 7 {
		t.Fatalf("tied paging returned %d rows (%d unique): %v", len(tied), len(unique), tied)
	}
}

func TestHistoryEntryFields(t *testing.T) {
	store, rows, ids := seedHistory(t)
	page := listHistory(t, store, HistoryFilter{LibraryID: ids["lib2"], AccountDigest: digest("b")})
	if len(page.Items) != 1 {
		t.Fatalf("items = %+v", page.Items)
	}
	got := page.Items[0]
	if got.SessionCount != 2 || got.SceneTitle != "Ocean NIGHTS" || got.LibraryName != "Documentaries" ||
		got.SceneID != rows[3].scene || got.Intent != "remux" || got.DurationMS != 100_000 ||
		got.FurthestPositionMS != 20_000 || got.Completed || got.EndedAt != nil || got.DisplayName != "" ||
		!got.StartedAt.Equal(t0.Add(3*time.Hour-10*time.Minute)) || got.ID == "" {
		t.Fatalf("entry = %+v", got)
	}
	named := listHistory(t, store, HistoryFilter{SceneID: rows[4].scene}).Items
	if len(named) != 1 || named[0].DisplayName != "Ada" || named[0].Email != "ada@example.com" ||
		!named[0].Completed || named[0].SessionCount != 1 {
		t.Fatalf("named entry = %+v", named)
	}
}

func TestHistoryLimitDefaultsAndClamps(t *testing.T) {
	store := newTestStore(t)
	for i := range 205 {
		record(t, store, ActivityEvent{SessionID: fmt.Sprintf("s%03d", i), AccountDigest: testAccount,
			LibraryID: testLibrary, SceneID: fmt.Sprintf("scene-%03d", i), Kind: "started",
			DurationMS: testDuration, Rate: 1, OccurredAt: t0.Add(time.Duration(i) * time.Second)})
	}
	if page := listHistory(t, store, HistoryFilter{}); len(page.Items) != 50 || page.NextCursor == "" {
		t.Fatalf("default limit: %d items, cursor %q", len(page.Items), page.NextCursor)
	}
	if page := listHistory(t, store, HistoryFilter{Limit: 1000}); len(page.Items) != 200 || page.NextCursor == "" {
		t.Fatalf("clamped limit: %d items, cursor %q", len(page.Items), page.NextCursor)
	}
	// Play rows whose scene and library are gone still list, without names.
	if page := listHistory(t, store, HistoryFilter{Limit: 1}); page.Items[0].SceneTitle != "" ||
		page.Items[0].LibraryName != "" || page.Items[0].SceneID != "scene-204" {
		t.Fatalf("orphan row = %+v", page.Items[0])
	}
}

func TestHistoryRejectsBadCursor(t *testing.T) {
	store := newTestStore(t)
	enc := base64.RawURLEncoding.EncodeToString
	for _, cursor := range []string{
		"not base64!",
		enc([]byte("no separator")),
		enc([]byte("yesterday|row-1")),
		enc([]byte(rfc3339(t0) + "|")),
	} {
		_, err := store.ListHistory(context.Background(), HistoryFilter{Cursor: cursor})
		if !errors.Is(err, ErrInvalidCursor) {
			t.Fatalf("cursor %q: err = %v, want ErrInvalidCursor", cursor, err)
		}
	}
	if _, err := store.ListHistory(context.Background(),
		HistoryFilter{Cursor: enc([]byte(rfc3339(t0) + "|row-1"))}); err != nil {
		t.Fatalf("valid cursor: %v", err)
	}
}

func TestListAccountsIncludesUnprofiledDigests(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	for _, profile := range []Profile{
		{AccountDigest: digest("a"), DisplayName: "Zoe", Email: "zoe@example.com"},
		{AccountDigest: digest("c"), DisplayName: "Ada", Email: "ada@example.com"},
		{AccountDigest: digest("d"), DisplayName: "", Email: "anon@example.com"},
	} {
		if err := store.UpsertProfile(ctx, profile); err != nil {
			t.Fatalf("UpsertProfile: %v", err)
		}
	}
	for i, account := range []string{digest("a"), digest("b"), digest("a")} {
		record(t, store, ActivityEvent{SessionID: fmt.Sprintf("s%d", i), AccountDigest: account,
			LibraryID: testLibrary, SceneID: fmt.Sprintf("scene-%d", i), Kind: "started", DurationMS: testDuration,
			Rate: 1, OccurredAt: t0.Add(time.Duration(i) * time.Hour)})
	}
	accounts, err := store.ListAccounts(ctx)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	var got []string
	for _, account := range accounts {
		played := "never"
		if account.LastPlayedAt != nil {
			played = account.LastPlayedAt.UTC().Format("15:04")
		}
		got = append(got, fmt.Sprintf("%s/%s/%s/%s", account.AccountDigest[:1], account.DisplayName,
			account.Email, played))
	}
	want := "c/Ada/ada@example.com/never a/Zoe/zoe@example.com/22:00 d//anon@example.com/never b///21:00"
	if strings.Join(got, " ") != want {
		t.Fatalf("accounts\n got %s\nwant %s", strings.Join(got, " "), want)
	}
}

func TestPurgeRemovesOldRows(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := store.now()
	at := func(age time.Duration) time.Time { return now.Add(-age) }
	day := 24 * time.Hour
	for _, row := range []struct {
		session string
		age     time.Duration
	}{{"old", 400 * day}, {"recent", 10 * day}} {
		store.now = func() time.Time { return at(row.age) }
		if err := store.RecordSessionStart(ctx, SessionStart{SessionID: row.session, AccountDigest: testAccount,
			LibraryID: testLibrary, SceneID: row.session}); err != nil {
			t.Fatalf("RecordSessionStart: %v", err)
		}
		record(t, store, ActivityEvent{SessionID: row.session, AccountDigest: testAccount, LibraryID: testLibrary,
			SceneID: row.session, Kind: "started", DurationMS: testDuration, Rate: 1, OccurredAt: at(row.age)})
	}
	store.now = func() time.Time { return at(3 * day) }
	if err := store.RecordSessionStart(ctx, SessionStart{SessionID: "fresh", AccountDigest: testAccount,
		LibraryID: testLibrary, SceneID: "fresh"}); err != nil {
		t.Fatalf("RecordSessionStart: %v", err)
	}

	removed, err := store.Purge(ctx, at(365*day), at(7*day))
	if err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if removed != 1 {
		t.Fatalf("Purge removed %d play rows, want 1", removed)
	}
	rows := playRows(t, store)
	if len(rows) != 1 || rows[0].SceneID != "recent" {
		t.Fatalf("play log after purge = %+v", rows)
	}
	var links, contexts int
	_ = store.db.QueryRow(`SELECT COUNT(*) FROM bloem_play_log_sessions`).Scan(&links)
	_ = store.db.QueryRow(`SELECT COUNT(*) FROM bloem_playback_session_context`).Scan(&contexts)
	if links != 1 || contexts != 1 {
		t.Fatalf("after purge: %d session links (want 1), %d contexts (want only fresh)", links, contexts)
	}
}

func TestRunRetentionPurgesAtStartAndOnTick(t *testing.T) {
	store := newTestStore(t)
	now := store.now()
	day := 24 * time.Hour
	addRow := func(session string, age time.Duration) {
		record(t, store, ActivityEvent{SessionID: session, AccountDigest: testAccount, LibraryID: testLibrary,
			SceneID: session, Kind: "started", DurationMS: testDuration, Rate: 1, OccurredAt: now.Add(-age)})
	}
	addRow("old", 40*day)
	addRow("young", 20*day)

	previous := retentionInterval
	retentionInterval = 20 * time.Millisecond
	t.Cleanup(func() { retentionInterval = previous })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		RunRetention(ctx, store, 30, nil) // a nil logger must not panic
		close(done)
	}()
	waitFor(t, func() bool { return len(playRows(t, store)) == 1 }, "start-up purge")
	addRow("later", 60*day)
	waitFor(t, func() bool { return len(playRows(t, store)) == 1 }, "ticked purge")
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunRetention did not return after its context ended")
	}
	if rows := playRows(t, store); rows[0].SceneID != "young" {
		t.Fatalf("kept %+v, want the 20-day-old row", rows)
	}
}

func TestRunRetentionSurvivesStoreErrors(t *testing.T) {
	store := newTestStore(t)
	_ = store.db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	RunRetention(ctx, store, 0, nil) // returns when ctx ends; errors are logged, not fatal
}

func waitFor(t *testing.T, condition func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
