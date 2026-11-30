package httpapi_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

const bloemPersonPath = "/api/v1/bloem/admin/activity/accounts/"

var bloemPersonDigest = strings.Repeat("0123456789abcdef", 4)

func TestBloemPersonRefusesViewers(t *testing.T) {
	for name, principal := range map[string]httpapi.Principal{
		"oidc viewer": bloemViewer, "catalog reader token": bloemReaderToken, "user device": bloemUserDevice,
	} {
		t.Run(name, func(t *testing.T) {
			fake := &bloemAdminFake{}
			useBloemActivity(t, fake)
			// The viewer's own digest is refused too: the person view is for
			// administrators.
			for _, digest := range []string{bloemPersonDigest, httpapi.PrincipalIdentityDigest(principal)} {
				response := newBloemAdminRig(t, principal).do(http.MethodGet, bloemPersonPath+digest, "")
				if response.Code != http.StatusForbidden || bloemErrorCode(t, response) != "command_forbidden" {
					t.Fatalf("person = %d %s, want 403 command_forbidden", response.Code, response.Body.String())
				}
			}
			if fake.listCalls != 0 {
				t.Fatalf("a refused caller reached the play log %d times", fake.listCalls)
			}
		})
	}
}

func TestBloemPersonValidatesDigest(t *testing.T) {
	fake := &bloemAdminFake{}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)
	for _, digest := range []string{
		"abc", bloemPersonDigest[:63], bloemPersonDigest + "0", strings.ToUpper(bloemPersonDigest),
		strings.Repeat("g", 64), bloemPersonDigest[:62] + "%20", "%20" + bloemPersonDigest[1:],
		bloemPersonDigest[:63] + "%00",
	} {
		response := rig.do(http.MethodGet, bloemPersonPath+digest, "")
		if response.Code != http.StatusBadRequest || bloemErrorCode(t, response) != "invalid_request" {
			t.Errorf("%s = %d %s, want 400 invalid_request", digest, response.Code, response.Body.String())
		}
	}
	if len(fake.personDigests) != 0 {
		t.Fatalf("a rejected digest reached the store: %v", fake.personDigests)
	}

	response := rig.do(http.MethodGet, bloemPersonPath+bloemPersonDigest, "")
	if response.Code != http.StatusOK {
		t.Fatalf("valid digest: %d %s", response.Code, response.Body.String())
	}
	if len(fake.personDigests) != 1 || fake.personDigests[0] != bloemPersonDigest {
		t.Fatalf("store got %v, want [%s]", fake.personDigests, bloemPersonDigest)
	}

	fake.err = activity.ErrPersonNotFound
	response = rig.do(http.MethodGet, bloemPersonPath+bloemPersonDigest, "")
	if response.Code != http.StatusNotFound || bloemErrorCode(t, response) != "person_not_found" {
		t.Fatalf("unknown person: %d %s, want 404 person_not_found", response.Code, response.Body.String())
	}
}

func TestBloemPersonReturnsJSON(t *testing.T) {
	first := time.Date(2026, 2, 3, 19, 0, 0, 0, time.UTC)
	last := time.Date(2026, 11, 30, 20, 30, 0, 0, time.UTC)
	ended := last.Add(time.Minute)
	fake := &bloemAdminFake{person: activity.PersonDetail{AccountDigest: bloemPersonDigest,
		DisplayName: "Ada Lovelace", Email: "ada@example.test", Plays: 12, WatchedMS: 9_000_000,
		CompletionRate: 0.25, FirstPlayedAt: &first, LastPlayedAt: &last,
		Live: []activity.LiveSession{{SessionID: "session-1", AccountDigest: bloemPersonDigest,
			DisplayName: "Ada Lovelace", Email: "ada@example.test", LibraryID: "library-1", LibraryName: "Movies",
			SceneID: "scene-1", SceneTitle: "Night Train", Kind: "progress", Intent: "transcode", Executor: "vaapi",
			ExecutorDevice: "/dev/dri/renderD128", ClientIP: "203.0.113.9", DeviceLabel: "Firefox on Linux",
			PositionMS: 15_000, DurationMS: 60_000, Width: 1280, Height: 720, Bitrate: 6_000_000,
			StartedAt: last, LastActivityAt: last.Add(15 * time.Second)}},
		Recent: []activity.HistoryEntry{{ID: "play-1", AccountDigest: bloemPersonDigest, DisplayName: "Ada Lovelace",
			Email: "ada@example.test", LibraryID: "library-1", LibraryName: "Movies", SceneID: "scene-1",
			SceneTitle: "Night Train", Intent: "direct", ClientIP: "203.0.113.9", DeviceLabel: "Firefox on Linux",
			StartedAt: last.Add(-time.Hour), LastActivityAt: last, EndedAt: &ended, WatchedMS: 3_000_000,
			FurthestPositionMS: 3_000_000, DurationMS: 3_600_000, Width: 1920, Height: 1080, Bitrate: 8_000_000,
			SessionCount: 2}},
		Devices: []activity.PersonDevice{{Label: "Firefox on Linux", Plays: 12, FirstSeen: first,
			LastSeen: last}},
		Addresses: []activity.PersonAddress{{IP: "2001:db8:1::/64", Plays: 3, FirstSeen: first, LastSeen: last}},
	}}
	useBloemActivity(t, fake)
	rig := newBloemAdminRig(t, bloemAdmin)

	response := rig.do(http.MethodGet, bloemPersonPath+bloemPersonDigest, "")
	if response.Code != http.StatusOK {
		t.Fatalf("person: %d %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	bloemJSON(t, response, `{"accountDigest":"`+bloemPersonDigest+`","displayName":"Ada Lovelace",
		"email":"ada@example.test","plays":12,"watchedMs":9000000,"completionRate":0.25,
		"firstPlayedAt":"2026-02-03T19:00:00Z","lastPlayedAt":"2026-11-30T20:30:00Z",
		"live":[{"sessionId":"session-1","accountDigest":"`+bloemPersonDigest+`","displayName":"Ada Lovelace",
			"email":"ada@example.test","libraryId":"library-1","libraryName":"Movies","sceneId":"scene-1",
			"sceneTitle":"Night Train","kind":"progress","intent":"transcode","executor":"vaapi",
			"executorDevice":"/dev/dri/renderD128","clientIp":"203.0.113.9","deviceLabel":"Firefox on Linux",
			"positionMs":15000,"durationMs":60000,"width":1280,"height":720,"bitrate":6000000,
			"startedAt":"2026-11-30T20:30:00Z","lastActivityAt":"2026-11-30T20:30:15Z"}],
		"recent":[{"id":"play-1","accountDigest":"`+bloemPersonDigest+`","displayName":"Ada Lovelace",
			"email":"ada@example.test","libraryId":"library-1","libraryName":"Movies","sceneId":"scene-1",
			"sceneTitle":"Night Train","intent":"direct","executor":"","executorDevice":"","clientIp":"203.0.113.9",
			"deviceLabel":"Firefox on Linux","startedAt":"2026-11-30T19:30:00Z","lastActivityAt":"2026-11-30T20:30:00Z",
			"endedAt":"2026-11-30T20:31:00Z","watchedMs":3000000,"furthestPositionMs":3000000,"durationMs":3600000,
			"completed":false,"width":1920,"height":1080,"bitrate":8000000,"sessionCount":2}],
		"devices":[{"label":"Firefox on Linux","plays":12,"firstSeen":"2026-02-03T19:00:00Z",
			"lastSeen":"2026-11-30T20:30:00Z"}],
		"addresses":[{"ip":"2001:db8:1::/64","plays":3,"firstSeen":"2026-02-03T19:00:00Z",
			"lastSeen":"2026-11-30T20:30:00Z"}]}`)

	// A profile without viewings: null times and empty arrays.
	fake.person = activity.PersonDetail{AccountDigest: bloemPersonDigest, DisplayName: "Ada Lovelace"}
	bloemJSON(t, rig.do(http.MethodGet, bloemPersonPath+bloemPersonDigest, ""), `{"accountDigest":"`+
		bloemPersonDigest+`","displayName":"Ada Lovelace","email":"","plays":0,"watchedMs":0,"completionRate":0,
		"firstPlayedAt":null,"lastPlayedAt":null,"live":[],"recent":[],"devices":[],"addresses":[]}`)

	if count := rig.audit.count(); count != 0 {
		t.Fatalf("person reads wrote %d audit events, want 0", count)
	}

	fake.err = errors.New("play log down")
	response = rig.do(http.MethodGet, bloemPersonPath+bloemPersonDigest, "")
	if response.Code != http.StatusInternalServerError || bloemErrorCode(t, response) != "internal_error" {
		t.Fatalf("failing store: %d %s, want 500 internal_error", response.Code, response.Body.String())
	}

	httpapi.SetBloemActivity(nil)
	response = rig.do(http.MethodGet, bloemPersonPath+bloemPersonDigest, "")
	if response.Code != http.StatusServiceUnavailable || bloemErrorCode(t, response) != "service_unavailable" {
		t.Fatalf("no play log: %d %s, want 503 service_unavailable", response.Code, response.Body.String())
	}
}
