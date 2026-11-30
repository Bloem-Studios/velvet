package httpapi_test

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

const (
	bloemInsightsPath = "/api/v1/bloem/admin/activity/insights"
	bloemInsightsWeek = bloemInsightsPath + "?from=2026-11-23T00:00:00Z&to=2026-11-30T00:00:00Z"
)

func TestBloemInsightsRefusesViewers(t *testing.T) {
	for name, principal := range map[string]httpapi.Principal{
		"oidc viewer": bloemViewer, "catalog reader token": bloemReaderToken, "user device": bloemUserDevice,
	} {
		t.Run(name, func(t *testing.T) {
			fake := &bloemAdminFake{}
			useBloemActivity(t, fake)
			response := newBloemAdminRig(t, principal).do(http.MethodGet, bloemInsightsWeek, "")
			if response.Code != http.StatusForbidden || bloemErrorCode(t, response) != "command_forbidden" {
				t.Fatalf("insights = %d %s, want 403 command_forbidden", response.Code, response.Body.String())
			}
			if fake.listCalls != 0 {
				t.Fatalf("a refused caller reached the play log %d times", fake.listCalls)
			}
		})
	}
}

func TestBloemInsightsValidatesParams(t *testing.T) {
	fake := &bloemAdminFake{}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	week := "from=2026-11-23T00:00:00Z&to=2026-11-30T00:00:00Z"
	for _, query := range []string{
		"", "from=2026-11-23T00:00:00Z", "to=2026-11-30T00:00:00Z", "from=&to=2026-11-30T00:00:00Z",
		"from=yesterday&to=2026-11-30T00:00:00Z", "from=2026-11-23T00:00:00Z&to=soon",
		"from=2026-11-30T00:00:00Z&to=2026-11-30T00:00:00Z", "from=2026-11-30T00:00:00Z&to=2026-11-23T00:00:00Z",
		// 401 days.
		"from=2025-10-25T00:00:00Z&to=2026-11-30T00:00:00Z",
		week + "&tz=Mars/Olympus_Mons", week + "&tz=Local", week + "&tz=../../etc/passwd", week + "&tz=utc%2B1",
		week + "&from=2026-11-24T00:00:00Z", week + "&tz=UTC&tz=Europe/Amsterdam",
	} {
		response := rig.do(http.MethodGet, bloemInsightsPath+"?"+query, "")
		if response.Code != http.StatusBadRequest || bloemErrorCode(t, response) != "invalid_request" {
			t.Errorf("?%s = %d %s, want 400 invalid_request", query, response.Code, response.Body.String())
		}
	}
	if len(fake.insightsQueries) != 0 {
		t.Fatalf("a rejected request reached the store: %+v", fake.insightsQueries)
	}

	// Valid: the instants reach the store in UTC, tz defaults to UTC, and an
	// empty parameter is no parameter.
	response := rig.do(http.MethodGet, bloemInsightsPath+"?from=2026-11-23T00:00:00%2B01:00"+
		"&to=2026-11-30T00:00:00%2B01:00&libraryId=library-1&tz=Europe/Amsterdam", "")
	if response.Code != http.StatusOK {
		t.Fatalf("valid request: %d %s", response.Code, response.Body.String())
	}
	query := fake.insightsQueries[0]
	from := time.Date(2026, 11, 22, 23, 0, 0, 0, time.UTC)
	if !query.From.Equal(from) || query.From.Location() != time.UTC || !query.To.Equal(from.AddDate(0, 0, 7)) ||
		query.LibraryID != "library-1" || query.Location == nil || query.Location.String() != "Europe/Amsterdam" {
		t.Fatalf("query = %+v", query)
	}
	for i, target := range []string{week, week + "&tz=&libraryId=",
		// Exactly 400 days, also across daylight saving changes in the zone.
		"from=2025-10-26T00:00:00Z&to=2026-11-30T00:00:00Z",
		"from=2025-10-20T00:00:00%2B02:00&to=2026-11-24T00:00:00%2B01:00&tz=Europe/Amsterdam",
	} {
		response := rig.do(http.MethodGet, bloemInsightsPath+"?"+target, "")
		if response.Code != http.StatusOK {
			t.Fatalf("?%s = %d %s, want 200", target, response.Code, response.Body.String())
		}
		query := fake.insightsQueries[i+1]
		if i < 2 && (query.LibraryID != "" || query.Location != time.UTC) {
			t.Fatalf("?%s reached the store as %+v, want no library and UTC", target, query)
		}
	}
}

func TestBloemInsightsReturnsJSON(t *testing.T) {
	peak := time.Date(2026, 11, 29, 20, 15, 0, 0, time.UTC)
	result := activity.Insights{Plays: 3, Viewers: 2, WatchedMS: 5_400_000, CompletionRate: 0.5,
		PeakConcurrent: 2, PeakAt: &peak,
		Days: []activity.InsightsDay{{Date: "2026-11-29", Plays: 3, WatchedMS: 5_400_000},
			{Date: "2026-11-30"}},
		TopTitles: []activity.InsightsTitle{{SceneID: "scene-1", SceneTitle: "Night Train", LibraryID: "library-1",
			LibraryName: "Movies", Plays: 2, WatchedMS: 3_600_000}},
		TopPeople: []activity.InsightsPerson{{AccountDigest: "digest-1", DisplayName: "Ada Lovelace",
			Email: "ada@example.test", Plays: 2, WatchedMS: 4_000_000}, {AccountDigest: "digest-2", Plays: 1,
			WatchedMS: 1_400_000}},
		Delivery: activity.InsightsDelivery{Direct: 1, Remux: 0, Transcode: 2, TranscodeGPU: 1,
			TranscodeSoftware: 1},
		Libraries: []activity.InsightsLibrary{{LibraryID: "library-1", LibraryName: "Movies", Plays: 3,
			WatchedMS: 5_400_000}},
	}
	for i := range result.Hours {
		result.Hours[i].Hour = i
	}
	result.Hours[20].Plays = 3
	fake := &bloemAdminFake{insights: result}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)

	response := rig.do(http.MethodGet, bloemInsightsWeek, "")
	if response.Code != http.StatusOK {
		t.Fatalf("insights: %d %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := response.Header().Get("Velvet-API-Version"); got != "v1" {
		t.Fatalf("Velvet-API-Version = %q, want v1", got)
	}
	hours := func(busy int, plays int) string {
		var items []string
		for hour := range 24 {
			count := 0
			if hour == busy {
				count = plays
			}
			items = append(items, `{"hour":`+strconv.Itoa(hour)+`,"plays":`+strconv.Itoa(count)+`}`)
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	bloemJSON(t, response, `{"plays":3,"viewers":2,"watchedMs":5400000,"completionRate":0.5,"peakConcurrent":2,
		"peakAt":"2026-11-29T20:15:00Z",
		"days":[{"date":"2026-11-29","plays":3,"watchedMs":5400000},{"date":"2026-11-30","plays":0,"watchedMs":0}],
		"hours":`+hours(20, 3)+`,
		"topTitles":[{"sceneId":"scene-1","sceneTitle":"Night Train","libraryId":"library-1","libraryName":"Movies",
			"plays":2,"watchedMs":3600000}],
		"topPeople":[{"accountDigest":"digest-1","displayName":"Ada Lovelace","email":"ada@example.test","plays":2,
			"watchedMs":4000000},{"accountDigest":"digest-2","displayName":"","email":"","plays":1,"watchedMs":1400000}],
		"delivery":{"direct":1,"remux":0,"transcode":2,"transcodeGpu":1,"transcodeSoftware":1},
		"libraries":[{"libraryId":"library-1","libraryName":"Movies","plays":3,"watchedMs":5400000}]}`)

	// Nothing in the range: peakAt is null and the lists are empty arrays.
	empty := activity.Insights{Days: []activity.InsightsDay{{Date: "2026-11-23"}}}
	for i := range empty.Hours {
		empty.Hours[i].Hour = i
	}
	fake.insights = empty
	bloemJSON(t, rig.do(http.MethodGet, bloemInsightsWeek, ""), `{"plays":0,"viewers":0,"watchedMs":0,
		"completionRate":0,"peakConcurrent":0,"peakAt":null,"days":[{"date":"2026-11-23","plays":0,"watchedMs":0}],
		"hours":`+hours(-1, 0)+`,"topTitles":[],"topPeople":[],
		"delivery":{"direct":0,"remux":0,"transcode":0,"transcodeGpu":0,"transcodeSoftware":0},"libraries":[]}`)

	if count := rig.audit.count(); count != 0 {
		t.Fatalf("insights reads wrote %d audit events, want 0", count)
	}

	// A zone Go loads but the database refuses is the caller's mistake, not a 500.
	fake.err = activity.ErrUnknownInsightsTimeZone
	response = rig.do(http.MethodGet, bloemInsightsWeek+"&tz=Europe/Amsterdam", "")
	if response.Code != http.StatusBadRequest || bloemErrorCode(t, response) != "invalid_request" {
		t.Fatalf("zone unknown to the database: %d %s, want 400 invalid_request", response.Code,
			response.Body.String())
	}

	fake.err = errors.New("play log down")
	response = rig.do(http.MethodGet, bloemInsightsWeek, "")
	if response.Code != http.StatusInternalServerError || bloemErrorCode(t, response) != "internal_error" {
		t.Fatalf("failing store: %d %s, want 500 internal_error", response.Code, response.Body.String())
	}

	httpapi.SetBloemActivity(nil)
	response = rig.do(http.MethodGet, bloemInsightsWeek, "")
	if response.Code != http.StatusServiceUnavailable || bloemErrorCode(t, response) != "service_unavailable" {
		t.Fatalf("no play log: %d %s, want 503 service_unavailable", response.Code, response.Body.String())
	}
}
