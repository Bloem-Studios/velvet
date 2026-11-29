package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/releases"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// These tests characterize the public release-following answers that moving
// release following into the userdata catalog must keep: error codes and
// messages per failure class, and the JSON shape of a snapshot.

// scriptedReleases answers every release call with snapshot and err.
type scriptedReleases struct {
	snapshot releases.Snapshot
	err      error
	subjects []string
	roles    []string
}

func (b *scriptedReleases) InvokeReleaseFollowing(_ context.Context, subject, role string, _ releases.Command) (releases.Snapshot, error) {
	b.subjects = append(b.subjects, subject)
	b.roles = append(b.roles, role)
	return b.snapshot, b.err
}
func (b *scriptedReleases) PerformerReleaseSourceReady(context.Context) bool { return true }
func (b *scriptedReleases) FetchPerformerReleases(context.Context, string) (releases.Result, error) {
	return releases.Result{}, releases.ErrUnavailable
}
func (b *scriptedReleases) TakeDueReleaseCheck(context.Context, time.Time) (*releases.Job, error) {
	return nil, nil
}
func (b *scriptedReleases) CompleteReleaseCheck(context.Context, time.Time, *releases.Job, releases.Result) error {
	return nil
}

func releaseRoutes(t *testing.T, backend *scriptedReleases, principal httpapi.Principal) http.Handler {
	t.Helper()
	db, _, _ := createHTTPCatalogFixture(t)
	// The characterized snapshots name the synthetic library-a.
	scope := syntheticScope{library: "library-a"}
	return httpapi.NewTestHandler(t, httpapi.Dependencies{Scenes: db, Entities: db, Libraries: scope, AccountScope: scope, HomeRails: &userDataForwarder{},
		Releases: releases.New(backend, backend, ""), Identity: identityResolverStub{principal: principal}, Audit: db}).Routes()
}

func apiErrorMessage(body map[string]any) string {
	errObj, _ := body["error"].(map[string]any)
	message, _ := errObj["message"].(string)
	return message
}

// releaseInvalid is the sentinel release following reports for a request
// Core refuses before choosing a provider: the userdata catalog's, since
// release following moved there.
var releaseInvalid = userdata.ErrInvalid

func TestReleaseFollowingErrorsAreCharacterized(t *testing.T) {
	const (
		unavailable = "Release following could not be read or saved. Your storage choice is unchanged."
		upgrade     = "Update Velvet User Data in Plugins to use release following."
	)
	for _, item := range []struct {
		name    string
		err     error
		status  int
		code    string
		message string
	}{
		{"unavailable", userdata.ErrUnavailable, http.StatusServiceUnavailable, "release_following_unavailable", unavailable},
		{"upgrade required", userdata.ErrUpgradeRequired, http.StatusServiceUnavailable, "release_following_unavailable", upgrade},
		{"rejected", errors.Join(userdata.ErrUnavailable, userdata.ErrRejected), http.StatusServiceUnavailable, "release_following_unavailable", unavailable},
		{"invalid", releaseInvalid, http.StatusBadRequest, "invalid_request", "The release following request is invalid."},
		{"unclassified", errors.New("boom"), http.StatusServiceUnavailable, "release_following_unavailable", unavailable},
	} {
		routes := releaseRoutes(t, &scriptedReleases{err: item.err}, alicePrincipal)
		for _, call := range []struct {
			method string
			body   any
		}{
			{http.MethodGet, nil},
			{http.MethodPut, map[string]any{"operation": "unfollow", "followId": "performer-1"}},
		} {
			body := performJSONRequest(t, routes, call.method, withGeneration("/api/v1/account/release-following"), call.body, item.status)
			if apiErrorCode(body) != item.code || apiErrorMessage(body) != item.message {
				t.Fatalf("%s %s: %#v", item.name, call.method, body)
			}
		}
	}
}

func TestReleaseFollowingAnswerShapesAreCharacterized(t *testing.T) {
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	for _, item := range []struct {
		name     string
		snapshot releases.Snapshot
		want     string
	}{
		{"empty", releases.Snapshot{Follows: []releases.Follow{}, Items: []releases.Item{}}, `{"follows":[],"items":[]}`},
		{"choices and rows", releases.Snapshot{Choices: map[string]string{"Video1": "wanted"},
			Follows: []releases.Follow{{ID: "performer-1", LibraryID: "library-a", PerformerID: "performer-1", Name: "Alice",
				SourceActorID: "ActorA", CreatedAt: at, NextCheckAt: at, Status: "active"}},
			Items: []releases.Item{{Entry: releases.Entry{ExternalID: "Video1", Code: "ABC-001", Title: "Release", Date: "2026-10-06"},
				FollowIDs: []string{"performer-1"}, State: "wanted", DiscoveredAt: at}}},
			`{"choices":{"Video1":"wanted"},"follows":[{"id":"performer-1","libraryId":"library-a","performerId":"performer-1","name":"Alice","sourceActorId":"ActorA","createdAt":"2026-11-06T12:00:00Z","nextCheckAt":"2026-11-06T12:00:00Z","status":"active"}],"items":[{"externalId":"Video1","code":"ABC-001","title":"Release","date":"2026-10-06","followIds":["performer-1"],"state":"wanted","discoveredAt":"2026-11-06T12:00:00Z"}]}`},
	} {
		routes := releaseRoutes(t, &scriptedReleases{snapshot: item.snapshot}, alicePrincipal)
		body := performJSONRequest(t, routes, http.MethodGet, "/api/v1/account/release-following", nil, http.StatusOK)
		encoded, _ := json.Marshal(body)
		var want map[string]any
		_ = json.Unmarshal([]byte(item.want), &want)
		expected, _ := json.Marshal(want)
		if string(encoded) != string(expected) {
			t.Fatalf("%s:\n got %s\nwant %s", item.name, encoded, expected)
		}
	}
}

// Release following and Home Rails derive the same issuer-qualified account
// subject and role for a principal.
func TestReleaseFollowingActorMatchesHomeRails(t *testing.T) {
	admin := alicePrincipal
	admin.Roles = []string{"user", "admin"}
	for _, principal := range []httpapi.Principal{alicePrincipal, admin} {
		backend := &scriptedReleases{snapshot: releases.Snapshot{Follows: []releases.Follow{}, Items: []releases.Item{}}}
		performJSONRequest(t, releaseRoutes(t, backend, principal), http.MethodGet, "/api/v1/account/release-following", nil, http.StatusOK)
		role := "user"
		if len(principal.Roles) > 1 {
			role = "admin"
		}
		if len(backend.subjects) != 1 || backend.subjects[0] != extensions.ActorSubject(true, principal.Issuer, principal.Subject) || backend.roles[0] != role {
			t.Fatalf("release actor %v %v for %#v", backend.subjects, backend.roles, principal)
		}
	}
}

// Release following is gated by its own resource, not by Home Rails: while
// Home Rails answers unavailable (as it does behind the legacy handoff
// gate, which covers only the Home Rails import) release following is still
// invoked, and a missing provider is reported as release following
// unavailable.
func TestReleaseFollowingIgnoresTheHomeRailsGate(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	backend := &scriptedReleases{snapshot: releases.Snapshot{Follows: []releases.Follow{}, Items: []releases.Item{}}}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Scenes: db, Entities: db, Libraries: db, AccountScope: db,
		HomeRails: &userDataForwarder{availableErr: userdata.ErrUnavailable},
		Releases:  releases.New(backend, backend, ""), Identity: identityResolverStub{principal: alicePrincipal}, Audit: db}).Routes()
	performJSONRequest(t, routes, http.MethodGet, "/api/v1/account/release-following", nil, http.StatusOK)
	performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/account/release-following"),
		map[string]any{"operation": "unfollow", "followId": "performer-1"}, http.StatusNoContent)
	if len(backend.subjects) != 2 {
		t.Fatalf("release following not invoked behind the Home Rails gate: %v", backend.subjects)
	}
	backend.err = userdata.ErrUnavailable
	body := performJSONRequest(t, routes, http.MethodGet, "/api/v1/account/release-following", nil, http.StatusServiceUnavailable)
	if apiErrorCode(body) != "release_following_unavailable" {
		t.Fatalf("%#v", body)
	}
	device := httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: "device-1", Roles: []string{"user"}}
	oidc := httpapi.NewTestHandler(t, httpapi.Dependencies{Scenes: db, Entities: db, Libraries: db, AccountScope: db, HomeRails: &userDataForwarder{},
		Releases: releases.New(backend, backend, ""), Identity: identityResolverStub{principal: device}, Audit: db,
		Authentication: httpapi.AuthenticationCapabilities{OIDCConfigured: true, OIDCIssuer: "https://issuer.example"}}).Routes()
	if body := performJSONRequest(t, oidc, http.MethodGet, "/api/v1/account/release-following", nil, http.StatusForbidden); apiErrorCode(body) != "command_forbidden" {
		t.Fatalf("a device token under OIDC reached release following: %#v", body)
	}
}
