package activity

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// viewing is one play log row written straight to the table, so a test
// controls every column the insights read.
type viewing struct {
	account, library, scene string
	start, last             time.Time
	ended                   *time.Time
	watched, duration       int64
	completed               bool
	intent, executor        string
	device, ip              string
}

func insertViewings(t *testing.T, store *Store, viewings ...viewing) {
	t.Helper()
	for _, v := range viewings {
		if v.account == "" {
			v.account = digest("a")
		}
		if v.library == "" {
			v.library = testLibrary
		}
		if v.scene == "" {
			v.scene = testScene
		}
		if v.last.IsZero() {
			v.last = v.start
		}
		if v.intent == "" {
			v.intent = "direct"
		}
		var ended any
		if v.ended != nil {
			ended = *v.ended
		}
		if _, err := store.db.ExecContext(context.Background(), `INSERT INTO bloem_play_log (id, account_digest,
			library_id, scene_id, started_at, last_activity_at, ended_at, watched_ms, duration_ms, completed,
			intent, executor, device_label, client_ip) VALUES (gen_random_uuid()::text, $1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11, $12, $13)`,
			v.account, v.library, v.scene, v.start, v.last, ended, v.watched, v.duration, v.completed, v.intent,
			v.executor, v.device, v.ip); err != nil {
			t.Fatalf("insert viewing %+v: %v", v, err)
		}
	}
}

func insights(t *testing.T, store *Store, query InsightsQuery) Insights {
	t.Helper()
	got, err := store.Insights(context.Background(), query)
	if err != nil {
		t.Fatalf("Insights(%+v): %v", query, err)
	}
	return got
}

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	location, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("load location %s: %v", name, err)
	}
	return location
}

// dayString renders Days as "date:plays/watched" for comparison.
func dayString(days []InsightsDay) string {
	var parts []string
	for _, day := range days {
		parts = append(parts, fmt.Sprintf("%s:%d/%d", day.Date, day.Plays, day.WatchedMS))
	}
	return strings.Join(parts, " ")
}

// hourPlays lists the hours with plays as "hour:plays", and fails when an
// entry's Hour is not its index.
func hourPlays(t *testing.T, hours [24]InsightsHour) string {
	t.Helper()
	var parts []string
	for i, hour := range hours {
		if hour.Hour != i {
			t.Fatalf("Hours[%d].Hour = %d", i, hour.Hour)
		}
		if hour.Plays != 0 {
			parts = append(parts, fmt.Sprintf("%d:%d", hour.Hour, hour.Plays))
		}
	}
	return strings.Join(parts, " ")
}

func TestInsightsCountsPlaysWatchTimeAndCompletion(t *testing.T) {
	store := newTestStore(t)
	from, to := t0.Add(-24*time.Hour), t0.Add(24*time.Hour)
	ended := t0.Add(40 * time.Minute)
	insertViewings(t, store,
		// In range: completed, partial, and one without a known duration.
		viewing{account: digest("a"), start: t0, last: t0.Add(30 * time.Minute), ended: &ended, watched: 90_000,
			duration: 100_000, completed: true},
		viewing{account: digest("a"), start: t0.Add(time.Hour), watched: 10_000, duration: 100_000},
		viewing{account: digest("b"), start: t0.Add(2 * time.Hour), watched: 5_000},
		// Started before the range and still going inside it: it overlaps, so it counts.
		viewing{account: digest("c"), start: from.Add(-time.Hour), last: from.Add(time.Hour), watched: 20_000,
			duration: 100_000},
		// Outside: ended before from, started at to (exclusive), started after to.
		viewing{account: digest("d"), start: from.Add(-2 * time.Hour), last: from.Add(-time.Second),
			watched: 1_000_000, duration: 100_000, completed: true},
		viewing{account: digest("e"), start: to, watched: 1_000_000, duration: 100_000, completed: true},
		viewing{account: digest("e"), start: to.Add(time.Hour), watched: 1_000_000},
	)

	// A viewing written through the activity path counts the same way.
	record(t, store,
		ActivityEvent{SessionID: "s1", AccountDigest: digest("b"), LibraryID: testLibrary, SceneID: testScene,
			Kind: "started", DurationMS: 100_000, Rate: 1, OccurredAt: t0.Add(3 * time.Hour)},
		ActivityEvent{SessionID: "s1", AccountDigest: digest("b"), LibraryID: testLibrary, SceneID: testScene,
			Kind: "progress", PositionMS: 95_000, DurationMS: 100_000, Rate: 1,
			OccurredAt: t0.Add(3*time.Hour + 95*time.Second)})

	got := insights(t, store, InsightsQuery{From: from, To: to})
	if got.Plays != 5 || got.Viewers != 3 {
		t.Fatalf("plays/viewers = %d/%d, want 5/3", got.Plays, got.Viewers)
	}
	if got.WatchedMS != 90_000+10_000+5_000+20_000+95_000 {
		t.Fatalf("watched = %d, want %d", got.WatchedMS, 90_000+10_000+5_000+20_000+95_000)
	}
	// Completed ÷ viewings with a known duration: 2 of 4 (b's first has none).
	if got.CompletionRate != 0.5 {
		t.Fatalf("completion rate = %v, want 0.5", got.CompletionRate)
	}
}

func TestInsightsPeakConcurrent(t *testing.T) {
	store := newTestStore(t)
	ten := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	stopped := ten.Add(time.Hour)
	insertViewings(t, store,
		viewing{account: digest("a"), start: ten, last: ten.Add(30 * time.Minute)},
		// Its last report is before the first viewing's start ends, but it was
		// stopped later: the span runs to ended_at.
		viewing{account: digest("b"), start: ten.Add(20 * time.Minute), last: ten.Add(25 * time.Minute),
			ended: &stopped},
		viewing{account: digest("c"), start: ten.Add(2 * time.Hour), last: ten.Add(2*time.Hour + 10*time.Minute)},
	)
	got := insights(t, store, InsightsQuery{From: ten.Add(-time.Hour), To: ten.Add(4 * time.Hour)})
	if got.PeakConcurrent != 2 || got.PeakAt == nil || !got.PeakAt.Equal(ten.Add(20*time.Minute)) {
		t.Fatalf("peak = %d at %v, want 2 at %v", got.PeakConcurrent, got.PeakAt, ten.Add(20*time.Minute))
	}

	// b's span [10:20, 11:00] meets a third viewing at 10:50: 2 again, but the
	// earliest moment of the peak is reported.
	insertViewings(t, store, viewing{account: digest("d"), start: ten.Add(50 * time.Minute),
		last: ten.Add(55 * time.Minute)})
	got = insights(t, store, InsightsQuery{From: ten.Add(-time.Hour), To: ten.Add(4 * time.Hour)})
	if got.PeakConcurrent != 2 || got.PeakAt == nil || !got.PeakAt.Equal(ten.Add(20*time.Minute)) {
		t.Fatalf("peak = %d at %v, want 2 at %v", got.PeakConcurrent, got.PeakAt, ten.Add(20*time.Minute))
	}

	// Viewings already running when the range starts peak at its start.
	got = insights(t, store, InsightsQuery{From: ten.Add(22 * time.Minute), To: ten.Add(4 * time.Hour)})
	if got.PeakConcurrent != 2 || got.PeakAt == nil || !got.PeakAt.Equal(ten.Add(22*time.Minute)) {
		t.Fatalf("peak from 10:22 = %d at %v, want 2 at 10:22", got.PeakConcurrent, got.PeakAt)
	}

	// One viewing with a single report (no length) is one stream.
	got = insights(t, store, InsightsQuery{From: ten.Add(150 * time.Minute), To: ten.Add(4 * time.Hour)})
	if got.Plays != 0 {
		t.Fatalf("plays after 12:30 = %d, want 0", got.Plays)
	}
	insertViewings(t, store, viewing{account: digest("e"), start: ten.Add(3 * time.Hour)})
	got = insights(t, store, InsightsQuery{From: ten.Add(150 * time.Minute), To: ten.Add(4 * time.Hour)})
	if got.PeakConcurrent != 1 || got.PeakAt == nil || !got.PeakAt.Equal(ten.Add(3*time.Hour)) {
		t.Fatalf("single report peak = %d at %v, want 1 at 13:00", got.PeakConcurrent, got.PeakAt)
	}
}

func TestInsightsBucketsInRequestedTimeZone(t *testing.T) {
	store := newTestStore(t)
	late := time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC)
	insertViewings(t, store, viewing{start: late, last: late.Add(15 * time.Minute), watched: 900_000})
	amsterdam := mustLocation(t, "Europe/Amsterdam")

	// 23:30 UTC is 00:30 on 1 December in Amsterdam.
	got := insights(t, store, InsightsQuery{Location: amsterdam,
		From: time.Date(2026, 11, 30, 0, 0, 0, 0, amsterdam), To: time.Date(2026, 12, 2, 0, 0, 0, 0, amsterdam)})
	if days := dayString(got.Days); days != "2026-11-30:0/0 2026-12-01:1/900000" {
		t.Fatalf("Amsterdam days = %s", days)
	}
	if hours := hourPlays(t, got.Hours); hours != "0:1" {
		t.Fatalf("Amsterdam hours = %s, want 0:1", hours)
	}

	// The same viewing in UTC (no Location) is on 30 November at 23:00.
	got = insights(t, store, InsightsQuery{From: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC),
		To: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)})
	if days := dayString(got.Days); days != "2026-11-30:1/900000 2026-12-01:0/0" {
		t.Fatalf("UTC days = %s", days)
	}
	if hours := hourPlays(t, got.Hours); hours != "23:1" {
		t.Fatalf("UTC hours = %s, want 23:1", hours)
	}

	// A range that does not start at midnight still lists its first day, and
	// a viewing that started before the range counts on the range's first day.
	got = insights(t, store, InsightsQuery{Location: amsterdam, From: late.Add(10 * time.Minute),
		To: time.Date(2026, 12, 1, 12, 0, 0, 0, amsterdam)})
	if days := dayString(got.Days); days != "2026-12-01:1/900000" {
		t.Fatalf("partial-day range days = %s", days)
	}

	// Summer time ends in Amsterdam on 25 October 2026 (03:00 CEST → 02:00
	// CET): that day has 25 hours, listed once, and 02:30 happens twice.
	dst := newTestStore(t)
	insertViewings(t, dst,
		viewing{start: time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)},  // 02:30 CEST
		viewing{start: time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC)},  // 02:30 CET
		viewing{start: time.Date(2026, 10, 25, 22, 59, 0, 0, time.UTC)}, // 23:59 CET
		viewing{start: time.Date(2026, 10, 25, 23, 0, 0, 0, time.UTC)},  // 00:00 on the 26th
	)
	got = insights(t, dst, InsightsQuery{Location: amsterdam,
		From: time.Date(2026, 10, 24, 0, 0, 0, 0, amsterdam), To: time.Date(2026, 10, 27, 0, 0, 0, 0, amsterdam)})
	if days := dayString(got.Days); days != "2026-10-24:0/0 2026-10-25:3/0 2026-10-26:1/0" {
		t.Fatalf("DST days = %s", days)
	}
	if hours := hourPlays(t, got.Hours); hours != "0:1 2:2 23:1" {
		t.Fatalf("DST hours = %s, want 0:1 2:2 23:1", hours)
	}
}

func TestInsightsTopTitlesAndPeopleOrder(t *testing.T) {
	ctx := context.Background()
	titles := []string{"T0", "T1", "T2", "T3", "T4", "T5", "T6", "T7", "T8", "T9", "T10"}
	f := newLiveFixture(t, "Films", titles...)
	store := f.store
	scene := func(i int) string { return f.scenes[i].scene.ID }
	at := t0
	next := func() time.Time { at = at.Add(time.Minute); return at }
	title := func(i int, watched int64) viewing {
		return viewing{account: digest("z"), library: f.library.ID, scene: scene(i), start: next(), watched: watched}
	}
	// Titles by plays, ties by watch time: T0 (3), T2 (2, 50 s), T1 (2, 10 s),
	// then T3…T9 with one play each and falling watch time; T10 is 11th.
	insertViewings(t, store, title(0, 1), title(0, 1), title(0, 1), title(1, 5_000), title(1, 5_000),
		title(2, 25_000), title(2, 25_000))
	for i := 3; i <= 10; i++ {
		insertViewings(t, store, title(i, int64(12_000-1_000*i)))
	}
	got := insights(t, store, InsightsQuery{From: t0, To: t0.Add(24 * time.Hour)})
	var order []string
	for _, item := range got.TopTitles {
		order = append(order, fmt.Sprintf("%s:%d/%d", item.SceneTitle, item.Plays, item.WatchedMS))
		if item.SceneID == "" || item.LibraryID != f.library.ID || item.LibraryName != "Films" {
			t.Fatalf("title %+v lacks its ids or library name", item)
		}
	}
	if want := "T0:3/3 T2:2/50000 T1:2/10000 T3:1/9000 T4:1/8000 T5:1/7000 T6:1/6000 T7:1/5000 T8:1/4000 " +
		"T9:1/3000"; strings.Join(order, " ") != want {
		t.Fatalf("top titles = %s\nwant         %s", strings.Join(order, " "), want)
	}

	// People by watch time, ties by plays: c (300 s), a (2 plays, 100 s) before
	// b (1 play, 100 s), then d…j; k is 11th.
	people := newTestStore(t)
	person := func(letter string, watched int64) viewing {
		return viewing{account: digest(letter), start: next(), watched: watched}
	}
	insertViewings(t, people, person("a", 60_000), person("a", 40_000), person("b", 100_000),
		person("c", 300_000))
	for i, letter := range strings.Split("defghijk", "") {
		insertViewings(t, people, person(letter, int64(9_000-1_000*i)))
	}
	if err := people.UpsertProfile(ctx, Profile{AccountDigest: digest("a"), DisplayName: "Ada",
		Email: "ada@example.com"}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	got = insights(t, people, InsightsQuery{From: t0, To: t0.Add(24 * time.Hour)})
	order = nil
	for _, item := range got.TopPeople {
		order = append(order, fmt.Sprintf("%s:%d/%d", item.AccountDigest[:1], item.Plays, item.WatchedMS))
	}
	if want := "c:1/300000 a:2/100000 b:1/100000 d:1/9000 e:1/8000 f:1/7000 g:1/6000 h:1/5000 i:1/4000 " +
		"j:1/3000"; strings.Join(order, " ") != want {
		t.Fatalf("top people = %s\nwant         %s", strings.Join(order, " "), want)
	}
	if ada := got.TopPeople[1]; ada.DisplayName != "Ada" || ada.Email != "ada@example.com" {
		t.Fatalf("profiled person = %+v, want Ada's name and email", ada)
	}
	// No profile: the digest alone, names empty.
	if b := got.TopPeople[2]; b.AccountDigest != digest("b") || b.DisplayName != "" || b.Email != "" {
		t.Fatalf("unprofiled person = %+v", b)
	}
}

func TestInsightsDeliverySplit(t *testing.T) {
	store := newTestStore(t)
	var viewings []viewing
	for i, delivery := range []struct{ intent, executor string }{
		{"direct", "none"}, {"direct", ""}, {"remux", "none"},
		{"transcode", "vaapi"}, {"transcode", "nvenc"}, {"transcode", "qsv"}, {"transcode", "software"},
	} {
		viewings = append(viewings, viewing{start: t0.Add(time.Duration(i) * time.Minute), intent: delivery.intent,
			executor: delivery.executor})
	}
	insertViewings(t, store, viewings...)
	got := insights(t, store, InsightsQuery{From: t0, To: t0.Add(time.Hour)})
	want := InsightsDelivery{Direct: 2, Remux: 1, Transcode: 4, TranscodeGPU: 3, TranscodeSoftware: 1}
	if got.Delivery != want {
		t.Fatalf("delivery = %+v, want %+v", got.Delivery, want)
	}
}

// A transcode with no recorded executor is neither GPU nor software: the
// difference (transcode - gpu - software) is the unknown share.
func TestInsightsDeliveryUnknownExecutor(t *testing.T) {
	store := newTestStore(t)
	insertViewings(t, store,
		viewing{start: t0, intent: "transcode", executor: ""},
		viewing{start: t0.Add(time.Minute), intent: "transcode", executor: "vaapi"},
		viewing{start: t0.Add(2 * time.Minute), intent: "transcode", executor: "software"},
	)
	got := insights(t, store, InsightsQuery{From: t0, To: t0.Add(time.Hour)})
	want := InsightsDelivery{Transcode: 3, TranscodeGPU: 1, TranscodeSoftware: 1}
	if got.Delivery != want {
		t.Fatalf("delivery = %+v, want %+v", got.Delivery, want)
	}
}

func TestInsightsLibraryFilter(t *testing.T) {
	f := newLiveFixture(t, "Films", "Night Train", "Day Boat")
	lib2, scenes2 := seedLibrary(t, f.database, "Documentaries", "Oceans")
	store := f.store
	insertViewings(t, store,
		viewing{account: digest("a"), library: f.library.ID, scene: f.scenes[0].scene.ID, start: t0, watched: 1_000},
		viewing{account: digest("b"), library: f.library.ID, scene: f.scenes[1].scene.ID, start: t0, watched: 2_000},
		viewing{account: digest("c"), library: lib2.ID, scene: scenes2[0].scene.ID, start: t0, watched: 4_000,
			intent: "remux"},
	)
	all := insights(t, store, InsightsQuery{From: t0, To: t0.Add(time.Hour)})
	if len(all.Libraries) != 2 || all.Libraries[0] != (InsightsLibrary{LibraryID: f.library.ID, LibraryName: "Films",
		Plays: 2, WatchedMS: 3_000}) || all.Libraries[1] != (InsightsLibrary{LibraryID: lib2.ID,
		LibraryName: "Documentaries", Plays: 1, WatchedMS: 4_000}) {
		t.Fatalf("libraries = %+v", all.Libraries)
	}

	got := insights(t, store, InsightsQuery{From: t0, To: t0.Add(time.Hour), LibraryID: lib2.ID})
	if got.Plays != 1 || got.Viewers != 1 || got.WatchedMS != 4_000 || got.Delivery.Remux != 1 ||
		got.Delivery.Direct != 0 {
		t.Fatalf("filtered totals = %+v", got)
	}
	if len(got.Libraries) != 1 || got.Libraries[0].LibraryID != lib2.ID {
		t.Fatalf("filtered libraries = %+v", got.Libraries)
	}
	if len(got.TopTitles) != 1 || got.TopTitles[0].SceneTitle != "Oceans" ||
		got.TopTitles[0].LibraryName != "Documentaries" {
		t.Fatalf("filtered titles = %+v", got.TopTitles)
	}
	if len(got.TopPeople) != 1 || got.TopPeople[0].AccountDigest != digest("c") {
		t.Fatalf("filtered people = %+v", got.TopPeople)
	}
	if days := dayString(got.Days); days != "2026-11-30:1/4000" {
		t.Fatalf("filtered days = %s", days)
	}
}

func TestInsightsEmptyRange(t *testing.T) {
	store := newTestStore(t)
	// Data exists, but not in the range.
	insertViewings(t, store, viewing{start: t0, watched: 10_000, duration: 100_000, completed: true})
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	got := insights(t, store, InsightsQuery{From: from, To: from.AddDate(0, 0, 7)})
	if got.Plays != 0 || got.Viewers != 0 || got.WatchedMS != 0 || got.PeakConcurrent != 0 || got.PeakAt != nil {
		t.Fatalf("empty totals = %+v", got)
	}
	if got.CompletionRate != 0 || math.IsNaN(got.CompletionRate) || math.IsInf(got.CompletionRate, 0) {
		t.Fatalf("empty completion rate = %v, want 0", got.CompletionRate)
	}
	if days := dayString(got.Days); days != "2026-01-01:0/0 2026-01-02:0/0 2026-01-03:0/0 2026-01-04:0/0 "+
		"2026-01-05:0/0 2026-01-06:0/0 2026-01-07:0/0" {
		t.Fatalf("empty days = %s", days)
	}
	if hours := hourPlays(t, got.Hours); hours != "" {
		t.Fatalf("empty hours = %s", hours)
	}
	if got.TopTitles == nil || got.TopPeople == nil || got.Libraries == nil || len(got.TopTitles) != 0 ||
		len(got.TopPeople) != 0 || len(got.Libraries) != 0 {
		t.Fatalf("empty lists = %#v %#v %#v, want empty non-nil", got.TopTitles, got.TopPeople, got.Libraries)
	}
	if got.Delivery != (InsightsDelivery{}) {
		t.Fatalf("empty delivery = %+v", got.Delivery)
	}

	// Viewings whose duration is unknown have no completion rate either.
	insertViewings(t, store, viewing{start: from.Add(time.Hour), watched: 1_000})
	got = insights(t, store, InsightsQuery{From: from, To: from.AddDate(0, 0, 7)})
	if got.Plays != 1 || got.CompletionRate != 0 {
		t.Fatalf("plays/rate = %d/%v, want 1/0", got.Plays, got.CompletionRate)
	}

	// A reversed or empty range is an error, not an empty answer.
	for _, query := range []InsightsQuery{{From: from, To: from}, {From: from, To: from.Add(-time.Hour)}} {
		if _, err := store.Insights(context.Background(), query); err == nil {
			t.Fatalf("Insights(%v..%v) succeeded, want an error", query.From, query.To)
		}
	}
}

// A zone PostgreSQL does not know is ErrUnknownInsightsTimeZone, with or
// without viewings in the range.
func TestInsightsUnknownTimeZone(t *testing.T) {
	store := newTestStore(t)
	nowhere := time.FixedZone("Nowhere/Atlantis", 3600)
	for _, withData := range []bool{false, true} {
		if withData {
			insertViewings(t, store, viewing{start: t0})
		}
		_, err := store.Insights(context.Background(), InsightsQuery{From: t0, To: t0.Add(time.Hour),
			Location: nowhere})
		if !errors.Is(err, ErrUnknownInsightsTimeZone) {
			t.Fatalf("with data %v: err = %v, want ErrUnknownInsightsTimeZone", withData, err)
		}
	}
}
