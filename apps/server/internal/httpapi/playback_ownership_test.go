package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/playback"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Encoding is outside this ownership test; session creation and all ownership
// decisions use the real planner, HTTP routes and PostgreSQL repository.
type ownershipDeliveryStarter struct{}

func (ownershipDeliveryStarter) Start(context.Context, string) error { return nil }

func TestPlaybackOwnershipRejectsLegacySubjectsAcrossAllSessionRoutes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	database, library, scene := createHTTPCatalogFixture(t)
	root := t.TempDir()
	resources := []storage.CreatePlaybackResourceParams{
		{ID: "master", Kind: "master", StorageKey: "master.m3u8", ContentType: "application/vnd.apple.mpegurl"},
		{ID: "segment", Kind: "segment", SequenceNumber: 1, StorageKey: "segment.m4s", ContentType: "video/iso.segment"},
	}
	for index, body := range []string{"#EXTM3U\n", "owner-boundary-segment"} {
		digest := sha256.Sum256([]byte(body))
		resources[index].ChecksumSHA256 = hex.EncodeToString(digest[:])
		resources[index].SizeBytes = int64(len(body))
		if err := os.WriteFile(filepath.Join(root, resources[index].StorageKey), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	planner := playback.New(database, playbackCapabilityStub{})
	planner.SetDelivery(ownershipDeliveryStarter{})
	oidc := httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Issuer: "https://issuer.example",
		Subject: "protocol-service", Roles: []string{"user"}}
	device := httpapi.Principal{Kind: httpapi.PrincipalDeviceToken, Subject: oidc.Subject, Scopes: []string{"catalog:read"}}
	routesFor := func(principal httpapi.Principal) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{Scenes: database, PlaybackSessions: database,
			PlaybackPlanner: planner, GeneratedAssetRoot: root, ClientPolicies: database, Audit: database,
			Identity: identityResolverStub{principal: principal}}).Routes()
	}
	graph, err := database.GetCanonicalSceneGraph(ctx, scene.ID)
	if err != nil {
		t.Fatal(err)
	}
	edition := graph.Editions[0]
	presentation := edition.Presentations[0]
	rendition := presentation.Renditions[0]
	legacyDigest := storage.SubjectDigest(oidc.Subject)
	segmentID := func(id string) string {
		digest := sha256.Sum256([]byte(id))
		return hex.EncodeToString(digest[:16])
	}
	publish := func(t *testing.T, id string) {
		t.Helper()
		if _, err := database.ClaimPlaybackSession(ctx, id); err != nil {
			t.Fatal(err)
		}
		publication := append([]storage.CreatePlaybackResourceParams(nil), resources...)
		publication[0].ID, publication[1].ID = id, segmentID(id)
		if _, err := database.CompletePlaybackSession(ctx, id, publication); err != nil {
			t.Fatal(err)
		}
	}
	for _, actor := range []struct {
		name      string
		principal httpapi.Principal
		other     httpapi.Principal
	}{
		{"oidc", oidc, device},
		{"device", device, oidc},
	} {
		t.Run(actor.name, func(t *testing.T) {
			legacy, err := database.CreatePlaybackSession(ctx, storage.CreatePlaybackSessionParams{
				LibraryID: library.ID, SceneID: scene.ID, EditionID: edition.Edition.ID,
				PresentationID: presentation.Presentation.ID, RenditionID: rendition.Rendition.ID,
				BlobID: rendition.Rendition.BlobID, SelectedLocationID: rendition.Availability.AvailableLocations[0].ID,
				OwnerSubjectDigest: legacyDigest, Intent: "direct", Lifetime: 6 * time.Hour,
			})
			if err != nil {
				t.Fatal(err)
			}
			publish(t, legacy.ID)
			routes := routesFor(actor.principal)
			plan := performJSONRequest(t, routes, http.MethodPost, "/api/v1/scenes/"+scene.ID+"/playback-plans",
				map[string]any{"capabilities": map[string]any{
					"devicePresentationClass": "theater_only", "containers": []string{"mp4"},
					"videoCodecs": []string{"hevc"}, "audioCodecs": []string{"ac3"},
					"maxWidth": 1920, "maxHeight": 1080, "maxBitrate": 20_000_000,
					"projections": []string{"rectilinear"}, "stereoLayouts": []string{"mono"},
					"vrViewModes": []string{}, "preferredSourceIds": []string{},
					"allowRemux": true, "allowTranscode": true,
				}}, http.StatusOK)
			id, ok := plan["sessionId"].(string)
			if !ok || id == "" {
				t.Fatalf("fresh plan did not create a session: %#v", plan)
			}
			fresh, err := database.GetPlaybackSession(ctx, id, httpapi.PrincipalIdentityDigest(actor.principal), false)
			if err != nil || fresh.OwnerSubjectDigest == legacyDigest || fresh.ExpiresAt.Sub(fresh.CreatedAt) != 6*time.Hour {
				t.Fatalf("fresh session is not qualified with six-hour expiry: %+v, %v", fresh, err)
			}
			publish(t, id)
			for _, access := range []struct {
				name, id string
				routes   http.Handler
				allowed  bool
			}{
				{"legacy", legacy.ID, routes, false},
				{"qualified-other-kind", id, routesFor(actor.other), false},
				{"qualified-owner", id, routes, true},
			} {
				t.Run(access.name, func(t *testing.T) {
					base := "/api/v1/playback-sessions/" + access.id
					for _, operation := range []struct{ method, suffix, body string }{
						{http.MethodGet, "", ""},
						{http.MethodGet, "/master.m3u8", ""},
						{http.MethodHead, "/master.m3u8", ""},
						{http.MethodGet, "/resources/" + segmentID(access.id), ""},
						{http.MethodHead, "/resources/" + segmentID(access.id), ""},
						{http.MethodPost, "/activity", `{"eventId":"11111111-1111-4111-8111-111111111111","sequence":1,"kind":"started","positionMs":1200,"durationMs":10000,"playbackRate":1,"reason":"play"}`},
						{http.MethodDelete, "", ""},
					} {
						response := httptest.NewRecorder()
						request := httptest.NewRequest(operation.method, base+operation.suffix, strings.NewReader(operation.body)).WithContext(ctx)
						access.routes.ServeHTTP(response, request)
						want := http.StatusNotFound
						if access.allowed {
							want = http.StatusOK
							if operation.method == http.MethodDelete {
								want = http.StatusNoContent
							}
						}
						if response.Code != want {
							t.Errorf("%s %s: want %d, got %d: %s", operation.method, operation.suffix, want, response.Code, response.Body.String())
						}
						if !access.allowed && !strings.Contains(response.Body.String(), `"code":"playback_not_found"`) {
							t.Errorf("denial was not an ownership not-found: %s", response.Body.String())
						}
						if access.allowed && operation.method == http.MethodGet && strings.HasPrefix(operation.suffix, "/resources/") && response.Body.String() != "owner-boundary-segment" {
							t.Errorf("qualified owner did not receive fixture bytes: %q", response.Body.String())
						}
					}
				})
			}
			if _, err := database.GetPlaybackSession(ctx, id, fresh.OwnerSubjectDigest, false); !errors.Is(err, storage.ErrPlaybackSessionNotFound) {
				t.Errorf("qualified owner revoke was not persisted: %v", err)
			}
			if session, err := database.GetPlaybackSession(ctx, legacy.ID, legacyDigest, false); err != nil || session.Status != "ready" {
				t.Errorf("legacy row was revoked: %+v, %v", session, err)
			}
			if activity, err := database.GetPlaybackActivity(ctx, legacy.ID, legacyDigest, false); err != nil || activity.Sequence != 0 {
				t.Errorf("legacy activity was changed: %+v, %v", activity, err)
			}
		})
	}
}
