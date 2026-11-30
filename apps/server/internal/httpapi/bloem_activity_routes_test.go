package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// bloemAdminFake is the play log the admin routes read. It records every
// filter, profile and ended session it is handed, and fails every call with
// err when set.
type bloemAdminFake struct {
	mu              sync.Mutex
	err             error
	live            []activity.LiveSession
	page            activity.HistoryPage
	accounts        []activity.Account
	filters         []activity.HistoryFilter
	profiles        []activity.Profile
	ended           []string
	listCalls       int
	insights        activity.Insights
	insightsQueries []activity.InsightsQuery
	person          activity.PersonDetail
	personDigests   []string
}

func (fake *bloemAdminFake) RecordSessionStart(context.Context, activity.SessionStart) error {
	return fake.err
}

func (fake *bloemAdminFake) RecordActivity(context.Context, activity.ActivityEvent) error {
	return fake.err
}

func (fake *bloemAdminFake) EndSession(_ context.Context, sessionID string) error {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.ended = append(fake.ended, sessionID)
	return fake.err
}

func (fake *bloemAdminFake) UpsertProfile(_ context.Context, profile activity.Profile) error {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.profiles = append(fake.profiles, profile)
	return fake.err
}

func (fake *bloemAdminFake) ListLive(context.Context) ([]activity.LiveSession, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.listCalls++
	return fake.live, fake.err
}

func (fake *bloemAdminFake) ListHistory(_ context.Context, filter activity.HistoryFilter) (activity.HistoryPage, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.listCalls++
	fake.filters = append(fake.filters, filter)
	if fake.err != nil {
		return activity.HistoryPage{}, fake.err
	}
	if filter.Cursor == "not-a-cursor" {
		return activity.HistoryPage{}, activity.ErrInvalidCursor
	}
	return fake.page, nil
}

func (fake *bloemAdminFake) ListAccounts(context.Context) ([]activity.Account, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.listCalls++
	return fake.accounts, fake.err
}

func (fake *bloemAdminFake) Insights(_ context.Context, query activity.InsightsQuery) (activity.Insights, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.listCalls++
	fake.insightsQueries = append(fake.insightsQueries, query)
	return fake.insights, fake.err
}

func (fake *bloemAdminFake) PersonDetail(_ context.Context, accountDigest string) (activity.PersonDetail, error) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.listCalls++
	fake.personDigests = append(fake.personDigests, accountDigest)
	return fake.person, fake.err
}

// bloemCountingAudit accepts every audit write and counts them.
type bloemCountingAudit struct {
	mu      sync.Mutex
	actions []string
}

func (audit *bloemCountingAudit) RecordAuthorizationAuditEvent(_ context.Context,
	params storage.RecordAuthorizationAuditEventParams) (storage.AuthorizationAuditEvent, error) {
	audit.mu.Lock()
	defer audit.mu.Unlock()
	audit.actions = append(audit.actions, params.Action)
	return storage.AuthorizationAuditEvent{}, nil
}

func (audit *bloemCountingAudit) ListAuthorizationAuditEvents(context.Context,
	int) ([]storage.AuthorizationAuditEvent, error) {
	return nil, nil
}

func (audit *bloemCountingAudit) count() int {
	audit.mu.Lock()
	defer audit.mu.Unlock()
	return len(audit.actions)
}

var (
	bloemAdmin = httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Issuer: "https://issuer.example",
		Subject: "admin-1", Roles: []string{"admin"}}
	bloemReaderToken = httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: "bootstrap-device",
		Scopes: []string{"catalog:read"}}
	bloemUserDevice = httpapi.Principal{Kind: httpapi.PrincipalUserDevice, Issuer: "https://issuer.example",
		Subject: "viewer-1", Roles: []string{"user"}, CredentialID: "credential-1"}
)

// bloemAdminRig is a handler serving one principal, with a playback session
// store that holds one ready session owned by bloemViewer.
type bloemAdminRig struct {
	routes   http.Handler
	sessions *playbackSessionStoreStub
	cancel   *playbackCancellationStub
	audit    *bloemCountingAudit
}

func newBloemAdminRig(t *testing.T, principal httpapi.Principal) bloemAdminRig {
	t.Helper()
	rig := bloemAdminRig{sessions: bloemSessionStore(), cancel: &playbackCancellationStub{},
		audit: &bloemCountingAudit{}}
	rig.routes = httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity:             identityResolverStub{principal: principal},
		Audit:                rig.audit,
		PlaybackSessions:     rig.sessions,
		PlaybackCancellation: rig.cancel,
	}).Routes()
	return rig
}

func (rig bloemAdminRig) do(method, target, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	rig.routes.ServeHTTP(response, request)
	return response
}

func bloemErrorCode(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body %q: %v", response.Body.String(), err)
	}
	return body.Error.Code
}

// bloemJSON compares a response body with want as JSON values.
func bloemJSON(t *testing.T, response *httptest.ResponseRecorder, want string) {
	t.Helper()
	var got, expected any
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q: %v", response.Body.String(), err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatalf("want %q: %v", want, err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("body = %s\nwant   %s", response.Body.String(), want)
	}
}

const (
	bloemLivePath     = "/api/v1/bloem/admin/activity/live"
	bloemHistoryPath  = "/api/v1/bloem/admin/activity/history"
	bloemAccountsPath = "/api/v1/bloem/admin/activity/accounts"
	bloemProfilePath  = "/api/v1/bloem/account-profile"
	bloemProfileBody  = `{"displayName":"Ada Lovelace","email":"ada@example.test","preferredUsername":"ada"}`
)

func TestBloemAdminActivityEndpointsRefuseViewers(t *testing.T) {
	for name, principal := range map[string]httpapi.Principal{
		"oidc viewer": bloemViewer, "catalog reader token": bloemReaderToken, "user device": bloemUserDevice,
	} {
		t.Run(name, func(t *testing.T) {
			fake := &bloemAdminFake{}
			useBloemActivity(t, fake)
			rig := newBloemAdminRig(t, principal)
			for _, call := range []struct{ method, target string }{
				{http.MethodGet, bloemLivePath},
				{http.MethodGet, bloemHistoryPath + "?limit=10"},
				{http.MethodGet, bloemAccountsPath},
				{http.MethodDelete, bloemLivePath + "/" + bloemSessionID},
			} {
				response := rig.do(call.method, call.target, "")
				if response.Code != http.StatusForbidden || bloemErrorCode(t, response) != "command_forbidden" {
					t.Errorf("%s %s = %d %s, want 403 command_forbidden", call.method, call.target,
						response.Code, response.Body.String())
				}
			}
			if fake.listCalls != 0 || len(fake.ended) != 0 {
				t.Fatalf("a refused caller reached the play log: lists=%d ended=%v", fake.listCalls, fake.ended)
			}
			if rig.sessions.revoked || rig.cancel.cancelled != "" {
				t.Fatalf("a refused caller stopped a session")
			}
		})
	}
}

func TestBloemAdminLiveReturnsItems(t *testing.T) {
	started := time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)
	fake := &bloemAdminFake{live: []activity.LiveSession{{SessionID: bloemSessionID, AccountDigest: "digest-1",
		DisplayName: "Ada Lovelace", Email: "ada@example.test", LibraryID: "library-1", LibraryName: "Movies",
		SceneID: "scene-1", SceneTitle: "Night Train", Kind: "progress", Intent: "transcode", Executor: "vaapi",
		ExecutorDevice: "/dev/dri/renderD128", ClientIP: "203.0.113.9", DeviceLabel: "Firefox on Linux",
		PositionMS: 61_000, DurationMS: 600_000, Width: 1920, Height: 1080, Bitrate: 8_000_000,
		StartedAt: started, LastActivityAt: started.Add(90 * time.Second)}}}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)

	response := rig.do(http.MethodGet, bloemLivePath, "")
	if response.Code != http.StatusOK {
		t.Fatalf("live: %d %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := response.Header().Get("Velvet-API-Version"); got != "v1" {
		t.Fatalf("Velvet-API-Version = %q, want v1", got)
	}
	bloemJSON(t, response, `{"items":[{"sessionId":"`+bloemSessionID+`","accountDigest":"digest-1",
		"displayName":"Ada Lovelace","email":"ada@example.test","libraryId":"library-1","libraryName":"Movies",
		"sceneId":"scene-1","sceneTitle":"Night Train","kind":"progress","intent":"transcode","executor":"vaapi",
		"executorDevice":"/dev/dri/renderD128","clientIp":"203.0.113.9","deviceLabel":"Firefox on Linux",
		"positionMs":61000,"durationMs":600000,"width":1920,"height":1080,"bitrate":8000000,
		"startedAt":"2026-11-30T20:00:00Z","lastActivityAt":"2026-11-30T20:01:30Z"}]}`)

	fake.live = nil
	bloemJSON(t, rig.do(http.MethodGet, bloemLivePath, ""), `{"items":[]}`)

	// Now Playing polls every 5 s: reads are not audited.
	if count := rig.audit.count(); count != 0 {
		t.Fatalf("live reads wrote %d audit events, want 0", count)
	}
}

func TestBloemAdminHistoryPassesFilters(t *testing.T) {
	last := time.Date(2026, 11, 29, 21, 30, 0, 0, time.UTC)
	ended := last.Add(time.Minute)
	fake := &bloemAdminFake{page: activity.HistoryPage{NextCursor: "next-page", Items: []activity.HistoryEntry{{
		ID: "play-1", AccountDigest: "digest-1", DisplayName: "Ada Lovelace", Email: "ada@example.test",
		LibraryID: "library-1", LibraryName: "Movies", SceneID: "scene-1", SceneTitle: "Night Train",
		Intent: "direct", Executor: "cpu", ExecutorDevice: "", ClientIP: "2001:db8:1:2::/64",
		DeviceLabel: "Safari on iPhone", StartedAt: last.Add(-time.Hour), LastActivityAt: last, EndedAt: &ended,
		WatchedMS: 3_000_000, FurthestPositionMS: 3_400_000, DurationMS: 3_600_000, Completed: true,
		Width: 3840, Height: 2160, Bitrate: 25_000_000, SessionCount: 3}}}}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)

	response := rig.do(http.MethodGet, bloemHistoryPath+"?accountDigest=digest-1&libraryId=library-1"+
		"&sceneId=scene-1&q=night%20tr&intent=direct&from=2026-11-01&to=2026-11-30T00:00:00%2B01:00"+
		"&completed=false&cursor=abc&limit=25", "")
	if response.Code != http.StatusOK {
		t.Fatalf("history: %d %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 29, 23, 0, 0, 0, time.UTC)
	completed := false
	want := activity.HistoryFilter{AccountDigest: "digest-1", LibraryID: "library-1", SceneID: "scene-1",
		Query: "night tr", Intent: "direct", From: &from, To: &to, Completed: &completed, Cursor: "abc", Limit: 25}
	if len(fake.filters) != 1 {
		t.Fatalf("filters = %#v, want one", fake.filters)
	}
	got := fake.filters[0]
	if got.From == nil || !got.From.Equal(from) || got.To == nil || !got.To.Equal(to) ||
		got.Completed == nil || *got.Completed != false {
		t.Fatalf("filter times/completed = %v %v %v, want %v %v false", got.From, got.To, got.Completed, from, to)
	}
	got.From, got.To, got.Completed = want.From, want.To, want.Completed
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filter = %#v\nwant     %#v", got, want)
	}
	bloemJSON(t, response, `{"nextCursor":"next-page","items":[{"id":"play-1","accountDigest":"digest-1",
		"displayName":"Ada Lovelace","email":"ada@example.test","libraryId":"library-1","libraryName":"Movies",
		"sceneId":"scene-1","sceneTitle":"Night Train","intent":"direct","executor":"cpu","executorDevice":"",
		"clientIp":"2001:db8:1:2::/64","deviceLabel":"Safari on iPhone","startedAt":"2026-11-29T20:30:00Z",
		"lastActivityAt":"2026-11-29T21:30:00Z","endedAt":"2026-11-29T21:31:00Z","watchedMs":3000000,
		"furthestPositionMs":3400000,"durationMs":3600000,"completed":true,"width":3840,"height":2160,
		"bitrate":25000000,"sessionCount":3}]}`)

	// No parameters: no filter, the store's default page size; the last
	// page answers nextCursor null and an open viewing endedAt null.
	fake.filters = nil
	fake.page = activity.HistoryPage{Items: []activity.HistoryEntry{{ID: "play-2", StartedAt: last,
		LastActivityAt: last}}}
	response = rig.do(http.MethodGet, bloemHistoryPath, "")
	if response.Code != http.StatusOK {
		t.Fatalf("history without filters: %d %s", response.Code, response.Body.String())
	}
	if !reflect.DeepEqual(fake.filters, []activity.HistoryFilter{{}}) {
		t.Fatalf("filters = %#v, want one empty filter", fake.filters)
	}
	bloemJSON(t, response, `{"nextCursor":null,"items":[{"id":"play-2","accountDigest":"","displayName":"",
		"email":"","libraryId":"","libraryName":"","sceneId":"","sceneTitle":"","intent":"","executor":"",
		"executorDevice":"","clientIp":"","deviceLabel":"","startedAt":"2026-11-29T21:30:00Z",
		"lastActivityAt":"2026-11-29T21:30:00Z","endedAt":null,"watchedMs":0,"furthestPositionMs":0,
		"durationMs":0,"completed":false,"width":0,"height":0,"bitrate":0,"sessionCount":0}]}`)

	fake.page = activity.HistoryPage{}
	bloemJSON(t, rig.do(http.MethodGet, bloemHistoryPath+"?completed=true", ""), `{"items":[],"nextCursor":null}`)
	if last := fake.filters[len(fake.filters)-1]; last.Completed == nil || !*last.Completed {
		t.Fatalf("completed=true reached the store as %v", last.Completed)
	}
}

// from and to take an RFC 3339 timestamp (any offset, sent to the store in
// UTC) or a calendar date YYYY-MM-DD, which is that day's 00:00 UTC. to is
// exclusive.
func TestBloemAdminHistoryDateRule(t *testing.T) {
	fake := &bloemAdminFake{}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	for raw, want := range map[string]time.Time{
		"2026-11-30":                time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC),
		"2026-11-30T08:15:00Z":      time.Date(2026, 11, 30, 8, 15, 0, 0, time.UTC),
		"2026-11-30T00:00:00-05:00": time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC),
		"2026-11-30T08:15:00.5Z":    time.Date(2026, 11, 30, 8, 15, 0, 500_000_000, time.UTC),
	} {
		fake.filters = nil
		query := strings.NewReplacer("+", "%2B").Replace(raw)
		response := rig.do(http.MethodGet, bloemHistoryPath+"?from="+query, "")
		if response.Code != http.StatusOK || len(fake.filters) != 1 || fake.filters[0].From == nil {
			t.Fatalf("from=%s: %d %s", raw, response.Code, response.Body.String())
		}
		if got := *fake.filters[0].From; !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("from=%s reached the store as %v, want %v", raw, got, want)
		}
	}
}

func TestBloemAdminHistoryRejectsBadParameters(t *testing.T) {
	fake := &bloemAdminFake{}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	for _, query := range []string{
		"limit=500", "limit=0", "limit=-1", "limit=201", "limit=ten", "limit=1.5",
		"completed=maybe", "completed=1", "completed=TRUE",
		"from=yesterday", "from=2026-13-01", "to=30/11/2026", "from=2026-11-30T08:15:00",
		"from=2026-11-30&to=2026-11-30", "from=2026-11-30&to=2026-11-01",
		"intent=stream",
		"cursor=not-a-cursor",
		"limit=10&limit=20",
	} {
		response := rig.do(http.MethodGet, bloemHistoryPath+"?"+query, "")
		if response.Code != http.StatusBadRequest || bloemErrorCode(t, response) != "invalid_request" {
			t.Errorf("?%s = %d %s, want 400 invalid_request", query, response.Code, response.Body.String())
		}
	}
	// An empty parameter is no parameter (a cleared form field).
	for _, query := range []string{"limit=1", "limit=200", "intent=remux", "intent=transcode",
		"limit=&completed=&from=&to=&intent=&q=&cursor=&accountDigest="} {
		if response := rig.do(http.MethodGet, bloemHistoryPath+"?"+query, ""); response.Code != http.StatusOK {
			t.Errorf("?%s = %d %s, want 200", query, response.Code, response.Body.String())
		}
	}
}

func TestBloemAdminAccountsReturnsItems(t *testing.T) {
	played := time.Date(2026, 11, 29, 21, 30, 0, 0, time.UTC)
	fake := &bloemAdminFake{accounts: []activity.Account{
		{AccountDigest: "digest-1", DisplayName: "Ada Lovelace", Email: "ada@example.test", LastPlayedAt: &played},
		{AccountDigest: "digest-2"},
	}}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodGet, bloemAccountsPath, "")
	if response.Code != http.StatusOK {
		t.Fatalf("accounts: %d %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	bloemJSON(t, response, `{"items":[{"accountDigest":"digest-1","displayName":"Ada Lovelace",
		"email":"ada@example.test","lastPlayedAt":"2026-11-29T21:30:00Z"},
		{"accountDigest":"digest-2","displayName":"","email":"","lastPlayedAt":null}]}`)
	fake.accounts = nil
	bloemJSON(t, rig.do(http.MethodGet, bloemAccountsPath, ""), `{"items":[]}`)
	if count := rig.audit.count(); count != 0 {
		t.Fatalf("account reads wrote %d audit events, want 0", count)
	}
}

func TestBloemAdminStopRevokesAndEnds(t *testing.T) {
	fake := &bloemAdminFake{}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)

	response := rig.do(http.MethodDelete, bloemLivePath+"/"+bloemSessionID, "")
	if response.Code != http.StatusNoContent {
		t.Fatalf("stop: %d %s", response.Code, response.Body.String())
	}
	if !rig.sessions.revoked || rig.sessions.owner != "" || !rig.sessions.allowAny {
		t.Fatalf("revoke = revoked %t owner %q allowAny %t, want revoked by any owner",
			rig.sessions.revoked, rig.sessions.owner, rig.sessions.allowAny)
	}
	if rig.cancel.cancelled != bloemSessionID {
		t.Fatalf("cancelled %q, want %q", rig.cancel.cancelled, bloemSessionID)
	}
	if !reflect.DeepEqual(fake.ended, []string{bloemSessionID}) {
		t.Fatalf("ended = %v, want [%s]", fake.ended, bloemSessionID)
	}
	if rig.audit.count() == 0 {
		t.Fatal("stop was not audited")
	}

	// The session is revoked now: a second stop finds nothing to stop.
	rig.cancel.cancelled = ""
	response = rig.do(http.MethodDelete, bloemLivePath+"/"+bloemSessionID, "")
	if response.Code != http.StatusNotFound || bloemErrorCode(t, response) != "playback_not_found" {
		t.Fatalf("second stop: %d %s, want 404 playback_not_found", response.Code, response.Body.String())
	}
	if rig.cancel.cancelled != "" || len(fake.ended) != 1 {
		t.Fatalf("a failed stop cancelled %q / ended %v", rig.cancel.cancelled, fake.ended)
	}
}

func TestBloemAdminStopSucceedsWhenPlayLogFails(t *testing.T) {
	fake := &bloemAdminFake{err: errors.New("play log down")}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	response := rig.do(http.MethodDelete, bloemLivePath+"/"+bloemSessionID, "")
	if response.Code != http.StatusNoContent || !rig.sessions.revoked || rig.cancel.cancelled != bloemSessionID {
		t.Fatalf("stop with a failing play log: %d %s revoked=%t cancelled=%q", response.Code,
			response.Body.String(), rig.sessions.revoked, rig.cancel.cancelled)
	}
}

func TestBloemAccountProfileRequiresOIDCUser(t *testing.T) {
	for name, principal := range map[string]httpapi.Principal{
		"catalog reader token": bloemReaderToken, "user device": bloemUserDevice,
		"admin token": {Kind: httpapi.PrincipalDeviceToken, Subject: "ops", Scopes: []string{"server:admin"}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &bloemAdminFake{}
			useBloemActivity(t, fake)
			response := newBloemAdminRig(t, principal).do(http.MethodPut, bloemProfilePath, bloemProfileBody)
			if response.Code != http.StatusForbidden || bloemErrorCode(t, response) != "command_forbidden" {
				t.Fatalf("profile: %d %s, want 403 command_forbidden", response.Code, response.Body.String())
			}
			if len(fake.profiles) != 0 {
				t.Fatalf("a refused caller stored %#v", fake.profiles)
			}
		})
	}

	fake := &bloemAdminFake{}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemViewer)
	response := rig.do(http.MethodPut, bloemProfilePath, bloemProfileBody)
	if response.Code != http.StatusNoContent {
		t.Fatalf("profile: %d %s", response.Code, response.Body.String())
	}
	want := activity.Profile{AccountDigest: httpapi.PrincipalIdentityDigest(bloemViewer),
		DisplayName: "Ada Lovelace", Email: "ada@example.test", PreferredUsername: "ada"}
	if !reflect.DeepEqual(fake.profiles, []activity.Profile{want}) {
		t.Fatalf("profiles = %#v, want %#v", fake.profiles, want)
	}
	if count := rig.audit.count(); count != 0 {
		t.Fatalf("profile writes wrote %d audit events, want 0", count)
	}

	for _, body := range []string{``, `{`, `[]`, `{"displayName":"Ada","role":"admin"}`, `{"email":42}`,
		bloemProfileBody + `{}`} {
		response := rig.do(http.MethodPut, bloemProfilePath, body)
		if response.Code != http.StatusBadRequest || bloemErrorCode(t, response) != "invalid_request" {
			t.Errorf("body %q = %d %s, want 400 invalid_request", body, response.Code, response.Body.String())
		}
	}
	if len(fake.profiles) != 1 {
		t.Fatalf("a rejected body was stored: %#v", fake.profiles)
	}
}

func TestBloemActivityRoutesWithoutPlayLog(t *testing.T) {
	httpapi.SetBloemActivity(nil)
	admin := newBloemAdminRig(t, bloemAdmin)
	for _, call := range []struct{ method, target, body string }{
		{http.MethodGet, bloemLivePath, ""},
		{http.MethodGet, bloemHistoryPath, ""},
		{http.MethodGet, bloemAccountsPath, ""},
		{http.MethodDelete, bloemLivePath + "/" + bloemSessionID, ""},
		{http.MethodPut, bloemProfilePath, bloemProfileBody},
	} {
		response := admin.do(call.method, call.target, call.body)
		if response.Code != http.StatusServiceUnavailable || bloemErrorCode(t, response) != "service_unavailable" {
			t.Errorf("%s %s = %d %s, want 503 service_unavailable", call.method, call.target,
				response.Code, response.Body.String())
		}
	}
	if admin.sessions.revoked || admin.cancel.cancelled != "" {
		t.Fatal("stop without a play log revoked the session")
	}
}

func TestBloemActivityRoutesReportStoreFailures(t *testing.T) {
	fake := &bloemAdminFake{err: errors.New("play log down")}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	for _, call := range []struct{ method, target, body string }{
		{http.MethodGet, bloemLivePath, ""},
		{http.MethodGet, bloemHistoryPath, ""},
		{http.MethodGet, bloemAccountsPath, ""},
		{http.MethodPut, bloemProfilePath, bloemProfileBody},
	} {
		response := rig.do(call.method, call.target, call.body)
		if response.Code != http.StatusInternalServerError || bloemErrorCode(t, response) != "internal_error" {
			t.Errorf("%s %s = %d %s, want 500 internal_error", call.method, call.target,
				response.Code, response.Body.String())
		}
	}
}
