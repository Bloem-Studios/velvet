package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/playback"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// bloemActivityFake records what the playback hooks hand the play log. It
// fails every call with err when set, panics when panics is set, and keeps
// the deadline each call's context carried.
type bloemActivityFake struct {
	mu        sync.Mutex
	err       error
	panics    bool
	starts    []activity.SessionStart
	events    []activity.ActivityEvent
	ended     []string
	deadlines []time.Duration
}

func (fake *bloemActivityFake) note(ctx context.Context) error {
	if deadline, ok := ctx.Deadline(); ok {
		fake.deadlines = append(fake.deadlines, time.Until(deadline))
	} else {
		fake.deadlines = append(fake.deadlines, -1)
	}
	if fake.panics {
		panic("bloem activity fake panics")
	}
	return fake.err
}

func (fake *bloemActivityFake) RecordSessionStart(ctx context.Context, start activity.SessionStart) error {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.starts = append(fake.starts, start)
	return fake.note(ctx)
}

func (fake *bloemActivityFake) RecordActivity(ctx context.Context, event activity.ActivityEvent) error {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.events = append(fake.events, event)
	return fake.note(ctx)
}

func (fake *bloemActivityFake) EndSession(ctx context.Context, sessionID string) error {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.ended = append(fake.ended, sessionID)
	return fake.note(ctx)
}

func (fake *bloemActivityFake) UpsertProfile(context.Context, activity.Profile) error {
	return fake.err
}

func (fake *bloemActivityFake) ListLive(context.Context) ([]activity.LiveSession, error) {
	return nil, fake.err
}

func (fake *bloemActivityFake) ListHistory(context.Context, activity.HistoryFilter) (activity.HistoryPage, error) {
	return activity.HistoryPage{}, fake.err
}

func (fake *bloemActivityFake) ListAccounts(context.Context) ([]activity.Account, error) {
	return nil, fake.err
}

func (fake *bloemActivityFake) Insights(context.Context, activity.InsightsQuery) (activity.Insights, error) {
	return activity.Insights{}, fake.err
}

func (fake *bloemActivityFake) PersonDetail(context.Context, string) (activity.PersonDetail, error) {
	return activity.PersonDetail{}, fake.err
}

// useBloemActivity installs a as the play log for one test.
func useBloemActivity(t *testing.T, a httpapi.BloemActivity) {
	t.Helper()
	httpapi.SetBloemActivity(a)
	t.Cleanup(func() { httpapi.SetBloemActivity(nil) })
}

// bloemPlanner returns one fixed plan with a session, as the playback
// service does when it has a session store.
type bloemPlanner struct{ plan playback.Plan }

func (planner bloemPlanner) Resolve(context.Context, string, playback.Request) (playback.Plan, error) {
	return planner.plan, nil
}

// bloemReplayingSessions behaves as storage.RecordPlaybackActivity does: a
// new event is stamped with the time it is written (clock, default now), and
// a repeated event id is answered with the stored activity.
type bloemReplayingSessions struct {
	*playbackSessionStoreStub
	clock func() time.Time
}

func (store *bloemReplayingSessions) RecordPlaybackActivity(ctx context.Context, id, owner string,
	allowAny bool, input storage.PlaybackActivityInput) (storage.PlaybackActivity, error) {
	if store.activity.EventID == input.EventID {
		return store.activity, nil
	}
	recorded, err := store.playbackSessionStoreStub.RecordPlaybackActivity(ctx, id, owner, allowAny, input)
	if err != nil {
		return recorded, err
	}
	occurred := time.Now().UTC()
	if store.clock != nil {
		occurred = store.clock()
	}
	store.activity.OccurredAt = &occurred
	return store.activity, nil
}

const (
	bloemGatewayPeer = "192.0.2.10"
	bloemFirefoxUA   = "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0"
	bloemSessionID   = "8f0c3b52-3a1e-4c55-9a4a-1d1d7f3a2b10"
	bloemPlanBody    = `{"capabilities":{"containers":["mp4"],"videoCodecs":["h264"],"audioCodecs":["aac"],
		"projections":["rectilinear"],"stereoLayouts":["mono"],"vrViewModes":[],"preferredSourceIds":[],
		"allowRemux":true,"allowTranscode":true}}`
	bloemStartedBody = `{"eventId":"11111111-1111-4111-8111-111111111111","sequence":1,"kind":"started",` +
		`"positionMs":1200,"durationMs":600000,"playbackRate":1.5,"reason":"play"}`
)

var bloemViewer = httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Issuer: "https://issuer.example",
	Subject: "viewer-1", Roles: []string{"user"}}

func bloemPlan() playback.Plan {
	return playback.Plan{SceneID: "scene-1", EditionID: "edition-main", Intent: playback.IntentTranscode,
		Rendition: playback.Rendition{ID: "rendition-flat", Width: 1920, Height: 1080, Bitrate: 8_000_000},
		Executor:  playback.ExecutorPlan{Preferred: "vaapi", HardwareCapabilityKey: "vaapi-transcode"},
		SessionID: bloemSessionID, MasterManifestURL: "/api/v1/playback-sessions/" + bloemSessionID + "/master.m3u8"}
}

// bloemHandler builds a handler for bloemViewer whose planner returns plan,
// with a gateway peer configured and store as its playback sessions.
func bloemHandler(t *testing.T, plan playback.Plan, store httpapi.PlaybackSessionStore) http.Handler {
	t.Helper()
	return httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity:         identityResolverStub{principal: bloemViewer},
		Scenes:           canonicalSceneStoreStub{graph: playbackSceneGraphFixture()},
		PlaybackPlanner:  bloemPlanner{plan: plan},
		PlaybackSessions: store,
		WebGatewayPeers:  []string{bloemGatewayPeer},
	}).Routes()
}

func bloemSessionStore() *playbackSessionStoreStub {
	return &playbackSessionStoreStub{session: storage.PlaybackSession{ID: bloemSessionID, LibraryID: "library-1",
		SceneID: "scene-1", Status: "ready", Intent: "transcode", Executor: "vaapi",
		ExecutorDevice: "/dev/dri/renderD128", Bitrate: 8_000_000, RenditionWidth: 1920, RenditionHeight: 1080,
		OwnerSubjectDigest: httpapi.PrincipalIdentityDigest(bloemViewer)}}
}

func bloemPlanRequest(routes http.Handler, remote string, headers map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/v1/scenes/scene-1/playback-plans",
		strings.NewReader(bloemPlanBody))
	request.RemoteAddr = remote
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, request)
	return response
}

func bloemActivityRequest(routes http.Handler, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, httptest.NewRequest(http.MethodPost,
		"/api/v1/playback-sessions/"+bloemSessionID+"/activity", strings.NewReader(body)))
	return response
}

func TestBloemPlaybackPlanRecordsSessionStartWithGatewayHeaders(t *testing.T) {
	fake := &bloemActivityFake{}
	useBloemActivity(t, fake)
	routes := bloemHandler(t, bloemPlan(), bloemSessionStore())

	response := bloemPlanRequest(routes, bloemGatewayPeer+":40000", map[string]string{
		httpapi.BloemClientIPHeader: "203.0.113.9", httpapi.BloemClientUAHeader: bloemFirefoxUA})
	if response.Code != http.StatusOK {
		t.Fatalf("plan: %d %s", response.Code, response.Body.String())
	}
	want := activity.SessionStart{SessionID: bloemSessionID,
		AccountDigest: httpapi.PrincipalIdentityDigest(bloemViewer), LibraryID: "library-1", SceneID: "scene-1",
		ClientIP: "203.0.113.9", UserAgent: bloemFirefoxUA, Intent: "transcode", Executor: "vaapi",
		ExecutorDevice: "/dev/dri/renderD128", Width: 1920, Height: 1080, Bitrate: 8_000_000}
	if len(fake.starts) != 1 || fake.starts[0] != want {
		t.Fatalf("session starts = %#v, want %#v", fake.starts, want)
	}
	if fake.deadlines[0] <= 0 || fake.deadlines[0] > 2*time.Second {
		t.Fatalf("hook deadline = %v, want within 2s", fake.deadlines[0])
	}
}

func TestBloemPlaybackPlanKeepsGatewayIPv6PrefixAndCapsUserAgent(t *testing.T) {
	fake := &bloemActivityFake{}
	useBloemActivity(t, fake)
	routes := bloemHandler(t, bloemPlan(), bloemSessionStore())

	long := strings.Repeat("a", 600)
	response := bloemPlanRequest(routes, bloemGatewayPeer+":40000", map[string]string{
		httpapi.BloemClientIPHeader: "2001:db8:1:2::/64", httpapi.BloemClientUAHeader: long})
	if response.Code != http.StatusOK || len(fake.starts) != 1 {
		t.Fatalf("plan: %d starts=%d", response.Code, len(fake.starts))
	}
	if got := fake.starts[0]; got.ClientIP != "2001:db8:1:2::/64" || got.UserAgent != long[:512] {
		t.Fatalf("ip=%q ua length=%d", got.ClientIP, len(got.UserAgent))
	}

	for _, invalid := range []string{"not-an-ip", "203.0.113.9, 198.51.100.1", "203.0.113.9:443"} {
		fake.starts = nil
		bloemPlanRequest(routes, bloemGatewayPeer+":40000", map[string]string{
			httpapi.BloemClientIPHeader: invalid, httpapi.BloemClientUAHeader: bloemFirefoxUA})
		if len(fake.starts) != 1 || fake.starts[0].ClientIP != "" || fake.starts[0].UserAgent != bloemFirefoxUA {
			t.Fatalf("%q: starts = %#v", invalid, fake.starts)
		}
	}
}

func TestBloemClientHeadersIgnoredFromNonGatewayPeer(t *testing.T) {
	fake := &bloemActivityFake{}
	useBloemActivity(t, fake)
	routes := bloemHandler(t, bloemPlan(), bloemSessionStore())

	response := bloemPlanRequest(routes, "198.51.100.7:40000", map[string]string{
		httpapi.BloemClientIPHeader: "203.0.113.9", httpapi.BloemClientUAHeader: bloemFirefoxUA})
	if response.Code != http.StatusOK {
		t.Fatalf("plan: %d %s", response.Code, response.Body.String())
	}
	if len(fake.starts) != 1 || fake.starts[0].ClientIP != "" || fake.starts[0].UserAgent != "" ||
		fake.starts[0].SessionID != bloemSessionID {
		t.Fatalf("session starts = %#v", fake.starts)
	}

	// No gateway configured at all: nothing is trusted either.
	fake.starts = nil
	noPeers := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity:         identityResolverStub{principal: bloemViewer},
		Scenes:           canonicalSceneStoreStub{graph: playbackSceneGraphFixture()},
		PlaybackPlanner:  bloemPlanner{plan: bloemPlan()},
		PlaybackSessions: bloemSessionStore(),
	}).Routes()
	bloemPlanRequest(noPeers, bloemGatewayPeer+":40000", map[string]string{
		httpapi.BloemClientIPHeader: "203.0.113.9", httpapi.BloemClientUAHeader: bloemFirefoxUA})
	if len(fake.starts) != 1 || fake.starts[0].ClientIP != "" || fake.starts[0].UserAgent != "" {
		t.Fatalf("without gateway peers: session starts = %#v", fake.starts)
	}
}

func TestBloemPlaybackPlanWithoutSessionRecordsNothing(t *testing.T) {
	fake := &bloemActivityFake{}
	useBloemActivity(t, fake)
	plan := bloemPlan()
	plan.SessionID, plan.MasterManifestURL = "", ""
	response := bloemPlanRequest(bloemHandler(t, plan, bloemSessionStore()), bloemGatewayPeer+":40000", nil)
	if response.Code != http.StatusOK || len(fake.starts) != 0 {
		t.Fatalf("plan without session: code=%d starts=%#v", response.Code, fake.starts)
	}
}

func TestBloemActivityHookForwardsReplaysUnchanged(t *testing.T) {
	fake := &bloemActivityFake{}
	useBloemActivity(t, fake)
	store := &bloemReplayingSessions{playbackSessionStoreStub: bloemSessionStore()}
	routes := bloemHandler(t, bloemPlan(), store)

	first := bloemActivityRequest(routes, bloemStartedBody)
	occurred := *store.activity.OccurredAt
	replay := bloemActivityRequest(routes, bloemStartedBody)
	if first.Code != http.StatusOK || replay.Code != http.StatusOK || first.Body.String() != replay.Body.String() {
		t.Fatalf("activity: first=%d %s replay=%d %s", first.Code, first.Body.String(), replay.Code,
			replay.Body.String())
	}
	// The replay is forwarded with the original's time, kind and position,
	// which the play log recognises as already applied.
	want := activity.ActivityEvent{SessionID: bloemSessionID, AccountDigest: httpapi.PrincipalIdentityDigest(bloemViewer),
		LibraryID: "library-1", SceneID: "scene-1", Kind: "started", PositionMS: 1200, DurationMS: 600000,
		Rate: 1.5, OccurredAt: occurred, Executor: "vaapi", ExecutorDevice: "/dev/dri/renderD128"}
	if len(fake.events) != 2 || fake.events[0] != want || fake.events[1] != want {
		t.Fatalf("events = %#v, want two identical %#v", fake.events, want)
	}

	progress := `{"eventId":"22222222-2222-4222-8222-222222222222","sequence":2,"kind":"progress",` +
		`"positionMs":16200,"durationMs":600000,"playbackRate":1,"reason":"tick"}`
	if response := bloemActivityRequest(routes, progress); response.Code != http.StatusOK {
		t.Fatalf("progress: %d %s", response.Code, response.Body.String())
	}
	if len(fake.events) != 3 || fake.events[2].Kind != "progress" || fake.events[2].PositionMS != 16200 {
		t.Fatalf("events after progress = %#v", fake.events)
	}
}

// Each report forwards the executor the session row names at that moment,
// so a GPU→software fallback reaches the play log.
func TestBloemActivityHookForwardsCurrentExecutor(t *testing.T) {
	fake := &bloemActivityFake{}
	useBloemActivity(t, fake)
	store := &bloemReplayingSessions{playbackSessionStoreStub: bloemSessionStore()}
	routes := bloemHandler(t, bloemPlan(), store)

	if response := bloemActivityRequest(routes, bloemStartedBody); response.Code != http.StatusOK {
		t.Fatalf("started: %d %s", response.Code, response.Body.String())
	}
	store.session.Executor, store.session.ExecutorDevice = "software", ""
	progress := `{"eventId":"22222222-2222-4222-8222-222222222222","sequence":2,"kind":"progress",` +
		`"positionMs":16200,"durationMs":600000,"playbackRate":1,"reason":"tick"}`
	if response := bloemActivityRequest(routes, progress); response.Code != http.StatusOK {
		t.Fatalf("progress: %d %s", response.Code, response.Body.String())
	}
	if len(fake.events) != 2 {
		t.Fatalf("events = %#v, want 2", fake.events)
	}
	if got := fake.events[0]; got.Executor != "vaapi" || got.ExecutorDevice != "/dev/dri/renderD128" {
		t.Fatalf("started executor/device = %q/%q, want vaapi//dev/dri/renderD128", got.Executor, got.ExecutorDevice)
	}
	if got := fake.events[1]; got.Executor != "software" || got.ExecutorDevice != "" {
		t.Fatalf("progress executor/device = %q/%q, want software/\"\"", got.Executor, got.ExecutorDevice)
	}
}

// bloemBitrateCapPolicies is the default policy with a playback bitrate cap
// below every session's, so any session is revoked by policy.
type bloemBitrateCapPolicies struct{ httpapi.ClientPolicyStore }

func (bloemBitrateCapPolicies) ResolveClientPolicy(_ context.Context,
	policyContext storage.ClientPolicyContext) (storage.EffectiveClientPolicy, error) {
	policy := storage.DefaultClientPolicy(policyContext.Environment, time.Now())
	policy.Rules.MaxPlaybackBitrate = 1
	return policy, nil
}

func TestBloemPolicyRevokeEndsPlayLogSession(t *testing.T) {
	fake := &bloemActivityFake{}
	useBloemActivity(t, fake)
	store := bloemSessionStore()
	cancellation := &playbackCancellationStub{}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity:             identityResolverStub{principal: bloemViewer},
		ClientPolicies:       bloemBitrateCapPolicies{},
		PlaybackSessions:     store,
		PlaybackCancellation: cancellation,
	}).Routes()

	response := bloemActivityRequest(routes, bloemStartedBody)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "playback_revoked_by_policy") ||
		!store.revoked || cancellation.cancelled != bloemSessionID {
		t.Fatalf("policy revoke: code=%d body=%s revoked=%t cancelled=%q", response.Code, response.Body.String(),
			store.revoked, cancellation.cancelled)
	}
	if len(fake.ended) != 1 || fake.ended[0] != bloemSessionID || len(fake.events) != 0 {
		t.Fatalf("play log after policy revoke: ended=%#v events=%#v", fake.ended, fake.events)
	}
}

func TestBloemPlaybackSucceedsWhenBloemStoreFails(t *testing.T) {
	type run struct {
		planCode, activityCode, revokeCode int
		planBody, activityBody             string
	}
	// Every run's event is stamped with the same time, so the activity
	// bodies can be compared byte for byte.
	stamp := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	exercise := func(t *testing.T) run {
		store := &bloemReplayingSessions{playbackSessionStoreStub: bloemSessionStore(),
			clock: func() time.Time { return stamp }}
		routes := bloemHandler(t, bloemPlan(), store)
		plan := bloemPlanRequest(routes, bloemGatewayPeer+":40000", map[string]string{
			httpapi.BloemClientIPHeader: "203.0.113.9", httpapi.BloemClientUAHeader: bloemFirefoxUA})
		recorded := bloemActivityRequest(routes, bloemStartedBody)
		revoked := httptest.NewRecorder()
		routes.ServeHTTP(revoked, httptest.NewRequest(http.MethodDelete,
			"/api/v1/playback-sessions/"+bloemSessionID, nil))
		return run{planCode: plan.Code, activityCode: recorded.Code, revokeCode: revoked.Code,
			planBody: plan.Body.String(), activityBody: recorded.Body.String()}
	}

	httpapi.SetBloemActivity(nil)
	baseline := exercise(t)
	if baseline.planCode != http.StatusOK || baseline.activityCode != http.StatusOK ||
		baseline.revokeCode != http.StatusNoContent {
		t.Fatalf("baseline run failed: %#v", baseline)
	}

	for name, fake := range map[string]*bloemActivityFake{
		"errors": {err: errors.New("relation bloem_play_log does not exist")},
		"panics": {panics: true},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			useBloemActivity(t, fake)

			got := exercise(t)
			if got != baseline {
				t.Fatalf("responses changed with a failing play log:\n got %#v\nwant %#v", got, baseline)
			}
			if len(fake.starts) != 1 || len(fake.events) != 1 || len(fake.ended) != 1 {
				t.Fatalf("hooks not all called: starts=%d events=%d ended=%d", len(fake.starts),
					len(fake.events), len(fake.ended))
			}
			text := logs.String()
			if strings.Count(text, `"session_id":"`+bloemSessionID+`"`) != 3 {
				t.Fatalf("want three warnings naming the session: %s", text)
			}
			for _, private := range []string{"203.0.113.9", "Firefox", "viewer-1", bloemViewer.Issuer} {
				if strings.Contains(text, private) {
					t.Fatalf("log contains %q: %s", private, text)
				}
			}
		})
	}
}

func TestBloemRevokeEndsPlayLogSession(t *testing.T) {
	fake := &bloemActivityFake{}
	useBloemActivity(t, fake)
	store := bloemSessionStore()
	routes := bloemHandler(t, bloemPlan(), store)

	revoked := httptest.NewRecorder()
	routes.ServeHTTP(revoked, httptest.NewRequest(http.MethodDelete, "/api/v1/playback-sessions/"+bloemSessionID, nil))
	if revoked.Code != http.StatusNoContent || len(fake.ended) != 1 || fake.ended[0] != bloemSessionID {
		t.Fatalf("revoke: code=%d ended=%#v", revoked.Code, fake.ended)
	}

	// A revoke that fails (already revoked) ends nothing more.
	again := httptest.NewRecorder()
	routes.ServeHTTP(again, httptest.NewRequest(http.MethodDelete, "/api/v1/playback-sessions/"+bloemSessionID, nil))
	if again.Code != http.StatusNotFound || len(fake.ended) != 1 {
		t.Fatalf("second revoke: code=%d ended=%#v", again.Code, fake.ended)
	}
}
