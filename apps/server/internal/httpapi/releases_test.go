package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/releases"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

type releaseBackend struct {
	subject   string
	command   releases.Command
	calls     int
	invokeErr error
	disabled  bool
	success   bool
}

func (b *releaseBackend) InvokeReleaseFollowing(_ context.Context, subject, role string, c releases.Command) (releases.Snapshot, error) {
	b.subject = subject
	b.command = c
	// Like the catalog over release-following.v2, every answer carries the
	// account's clear generations.
	return releases.Snapshot{Follows: []releases.Follow{}, Items: []releases.Item{}, ClearGenerations: forwarderGenerations()}, b.invokeErr
}
func (b *releaseBackend) PerformerReleaseSourceReady(context.Context) bool { return !b.disabled }
func (b *releaseBackend) FetchPerformerReleases(context.Context, string) (releases.Result, error) {
	b.calls++
	if b.success {
		return releases.Result{Outcome: "ok", Items: []releases.Entry{{ExternalID: "Video1", Code: "ABC-001", Title: "Release", Date: "2026-10-06"}}}, nil
	}
	return releases.Result{Outcome: "failed", Items: []releases.Entry{}, Failure: &releases.Failure{Code: "permission_denied", RetryAfterSeconds: 21600}}, nil
}
func (b *releaseBackend) TakeDueReleaseCheck(context.Context, time.Time) (*releases.Job, error) {
	return nil, nil
}
func (b *releaseBackend) CompleteReleaseCheck(context.Context, time.Time, *releases.Job, releases.Result) error {
	return nil
}
func TestReleaseFollowingHTTPBindsAccountAndHonorsProviderCooldown(t *testing.T) {
	db, library, _ := createHTTPCatalogFixture(t)
	performer, err := db.CreateCatalogEntity(context.Background(), storage.CreateCatalogEntityParams{LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: "Alice"})
	if err != nil {
		t.Fatal(err)
	}
	backend := &releaseBackend{}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Scenes: db, Entities: db, Libraries: db, AccountScope: db, HomeRails: &userDataForwarder{}, Releases: releases.New(backend, backend, ""), Identity: identityResolverStub{principal: alicePrincipal}, Audit: db}).Routes()
	performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/account/release-following"), map[string]any{"operation": "follow", "follow": map[string]any{"libraryId": library.ID, "performerId": performer.ID, "sourceActorId": "ActorA"}}, http.StatusNoContent)
	if backend.subject != extensions.ActorSubject(true, alicePrincipal.Issuer, alicePrincipal.Subject) || backend.command.Follow.Name != "Alice" || backend.command.Follow.ID != performer.ID || backend.command.At.IsZero() {
		t.Fatal("unbound personal follow", backend)
	}
	performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/account/release-following"), map[string]any{"operation": "follow", "follow": map[string]any{"libraryId": library.ID, "performerId": performer.ID, "sourceActorId": "../../bad"}}, http.StatusBadRequest)
	performJSONRequest(t, routes, http.MethodGet, "/api/v1/account/release-following", nil, http.StatusOK)
	backend.invokeErr = userdata.ErrUpgradeRequired
	unavailable := performJSONRequest(t, routes, http.MethodGet, "/api/v1/account/release-following", nil, http.StatusServiceUnavailable)
	if apiErrorCode(unavailable) != "release_following_unavailable" {
		t.Fatal("release failure could change global account storage", unavailable)
	}
	backend.invokeErr = nil
	a := performJSONRequest(t, routes, http.MethodGet, "/api/v1/release-sources/javdb/performers/ActorA", nil, http.StatusOK)
	performJSONRequest(t, routes, http.MethodGet, "/api/v1/release-sources/javdb/performers/ActorB", nil, http.StatusOK)
	if backend.calls != 1 || a["failure"].(map[string]any)["code"] != "permission_denied" {
		t.Fatal("provider hold not honored", backend.calls, a)
	}
}

func TestReleaseSourceDisablementStopsCachedDiscovery(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	backend := &releaseBackend{success: true}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Scenes: db, Entities: db, Libraries: db, AccountScope: db, Releases: releases.New(backend, backend, ""), Identity: identityResolverStub{principal: alicePrincipal}, Audit: db}).Routes()
	path := "/api/v1/release-sources/javdb/performers/ActorA"
	performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)
	backend.disabled = true
	performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusServiceUnavailable)
	if backend.calls != 1 {
		t.Fatal("disabled source contacted", backend.calls)
	}
}
