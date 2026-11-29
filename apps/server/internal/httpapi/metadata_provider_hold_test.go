package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const clearHoldRoute = "DELETE /api/v1/libraries/{libraryId}/metadata/providers/{providerId}/hold"

// An administrator clears a held provider, which then runs at once; the
// provider view shows the hold until then. A non-administrator is denied,
// and every attempt is audited without provider data.
func TestAdministratorClearsAProviderHoldSoItRunsNow(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "stashdb", Name: "StashDB", Version: "1",
		Adapter: storage.MetadataProviderAdapterStashBox, ContentProfile: storage.MetadataContentProfileAdult,
		Endpoint: "https://metadata.example/graphql", AllowedFields: []string{"external_alias"},
		SecretReference: "provider-secret-reference",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.UpdateMetadataProviderPolicy(ctx, provider.ID, storage.UpdateMetadataProviderPolicyParams{
		OutboundEnabled: true, RefreshIntervalHours: 24, ContentProfile: storage.MetadataContentProfileAdult,
	}, "operator"); err != nil {
		t.Fatal(err)
	}
	holdEnd := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	if _, err := database.ExtendMetadataProviderHold(ctx, provider.ID, holdEnd); err != nil {
		t.Fatal(err)
	}
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	handlerFor := func(principal httpapi.Principal) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: principal}, Audit: database, Metadata: database,
			Jobs: service, JobRecords: database, Entities: database, Scenes: database,
		}).Routes()
	}
	admin := handlerFor(httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin",
		Roles: []string{"admin"}})
	user := handlerFor(httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}})
	providers := "/api/v1/libraries/" + library.ID + "/metadata/providers"
	hold := providers + "/" + provider.ID + "/hold"

	listed := performJSONRequest(t, admin, http.MethodGet, providers, nil, http.StatusOK)
	items, _ := listed["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["holdUntil"] != holdEnd.Format(time.RFC3339) {
		t.Fatalf("the provider view shows the active hold: %#v", listed)
	}

	performJSONRequest(t, user, http.MethodDelete, hold, nil, http.StatusForbidden)
	if held, err := database.MetadataProviderHold(ctx, provider.ID); err != nil || !held.Equal(holdEnd) {
		t.Fatalf("a denied clear keeps the hold: %v %v", held, err)
	}

	cleared := performJSONRequest(t, admin, http.MethodDelete, hold, nil, http.StatusOK)
	if cleared["id"] != provider.ID || cleared["holdUntil"] != nil {
		t.Fatalf("the cleared provider has no hold: %#v", cleared)
	}
	performJSONRequest(t, admin, http.MethodPost, providers+"/"+provider.ID+"/runs",
		map[string]any{"entityId": scene.ID, "idempotencyKey": "after-clear"}, http.StatusAccepted)

	events, err := database.ListAuthorizationAuditEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	outcomes := []string{}
	for _, event := range events {
		if event.Action != clearHoldRoute {
			continue
		}
		outcomes = append(outcomes, event.ActorRole+":"+event.Outcome)
		recorded := fmt.Sprintf("%+v", event)
		for _, private := range []string{provider.ID, provider.Endpoint, "provider-secret-reference",
			"metadata-admin", "viewer", holdEnd.Format(time.RFC3339)} {
			if strings.Contains(recorded, private) {
				t.Fatalf("the audit event carries %q: %s", private, recorded)
			}
		}
	}
	// Newest first: the admin's attempt and success, then the user's denial.
	if strings.Join(outcomes, ",") != "admin:succeeded,admin:attempted,user:denied" {
		t.Fatalf("clear-hold audit = %v", outcomes)
	}
}
