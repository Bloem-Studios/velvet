package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/playback"
)

func TestPlaybackPlanUUIDSelectorsPreserveSelectionAndRejections(t *testing.T) {
	const editionID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	const presentationID = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	const renditionID = "cccccccc-dddd-4eee-8fff-aaaaaaaaaaaa"
	graph := playbackSceneGraphFixture()
	graph.Editions[0].Edition.ID = editionID
	graph.Editions[0].Presentations = graph.Editions[0].Presentations[:1]
	flat := &graph.Editions[0].Presentations[0]
	flat.Presentation.ID = presentationID
	flat.Presentation.EditionID = editionID
	flat.Renditions = flat.Renditions[1:]
	flat.Renditions[0].Rendition.ID = renditionID
	flat.Renditions[0].Rendition.PresentationID = presentationID

	store := canonicalSceneStoreStub{graph: graph}
	identity := identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "fixture-user", Roles: []string{"user"},
	}}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity:        &identity,
		Scenes:          store,
		PlaybackPlanner: playback.New(store, playbackCapabilityStub{}),
	})
	for _, test := range []struct {
		name, edition, presentation, rendition string
		status                                 int
	}{
		{"lowercase", editionID, presentationID, renditionID, http.StatusOK},
		{"uppercase edition", strings.ToUpper(editionID), presentationID, renditionID, http.StatusOK},
		{"uppercase presentation", editionID, strings.ToUpper(presentationID), renditionID, http.StatusOK},
		{"uppercase rendition", editionID, presentationID, strings.ToUpper(renditionID), http.StatusOK},
		{"uppercase all", strings.ToUpper(editionID), strings.ToUpper(presentationID), strings.ToUpper(renditionID), http.StatusOK},
		{"mixed case", "aAaAaAaA-BbBb-4cCc-8dDd-EeEeEeEeEeEe", "bBbBbBbB-CcCc-4dDd-8eEe-FfFfFfFfFfFf", "cCcCcCcC-DdDd-4eEe-8fFf-AaAaAaAaAaAa", http.StatusOK},
		{"omitted", "", "", "", http.StatusOK},
		{"different edition", "DDDDDDDD-AAAA-4BBB-8CCC-EEEEEEEEEEEE", presentationID, renditionID, http.StatusConflict},
		{"different presentation", editionID, "DDDDDDDD-AAAA-4BBB-8CCC-EEEEEEEEEEEE", renditionID, http.StatusConflict},
		{"different rendition", editionID, presentationID, "DDDDDDDD-AAAA-4BBB-8CCC-EEEEEEEEEEEE", http.StatusConflict},
		{"wrong hierarchy identity", presentationID, presentationID, renditionID, http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := postPlaybackSelectors(t, handler, test.edition, test.presentation, test.rendition)
			if response.Code != test.status {
				t.Fatalf("got %d, want %d: %s", response.Code, test.status, response.Body.String())
			}
			if test.status == http.StatusConflict {
				if !strings.Contains(response.Body.String(), `"code":"no_playable_rendition"`) {
					t.Fatalf("unexpected rejection: %s", response.Body.String())
				}
				return
			}
			var plan struct {
				EditionID    string `json:"editionId"`
				Presentation struct {
					ID string `json:"id"`
				} `json:"presentation"`
				Rendition struct {
					ID string `json:"id"`
				} `json:"rendition"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &plan); err != nil {
				t.Fatal(err)
			}
			if plan.EditionID != editionID || plan.Presentation.ID != presentationID || plan.Rendition.ID != renditionID {
				t.Fatalf("plan selected different canonical identities: %+v", plan)
			}
		})
	}
	identity = identityResolverStub{err: httpapi.ErrUnauthenticated}
	response := postPlaybackSelectors(t, handler, strings.ToUpper(editionID), strings.ToUpper(presentationID), strings.ToUpper(renditionID))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated uppercase selection: %d %s", response.Code, response.Body.String())
	}
}

func TestPlaybackPlanPreservesNonUUIDSelectorCase(t *testing.T) {
	graph := playbackSceneGraphFixture()
	graph.Editions[0].Edition.ID = "Legacy-Edition"
	graph.Editions[0].Presentations = graph.Editions[0].Presentations[:1]
	flat := &graph.Editions[0].Presentations[0]
	// Correct length and separators, but non-hex characters: this is not a UUID.
	flat.Presentation.ID = "ZZZZZZZZ-CCCC-4DDD-8EEE-FFFFFFFFFFFF"
	flat.Presentation.EditionID = "Legacy-Edition"
	flat.Renditions = flat.Renditions[1:]
	flat.Renditions[0].Rendition.ID = "Legacy-Rendition"
	flat.Renditions[0].Rendition.PresentationID = flat.Presentation.ID
	store := canonicalSceneStoreStub{graph: graph}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "fixture-user", Roles: []string{"user"},
		}},
		Scenes:          store,
		PlaybackPlanner: playback.New(store, playbackCapabilityStub{}),
	})
	response := postPlaybackSelectors(t, handler, "Legacy-Edition", flat.Presentation.ID, "Legacy-Rendition")
	if response.Code != http.StatusOK {
		t.Fatalf("exact legacy selectors rejected: %d %s", response.Code, response.Body.String())
	}
	response = postPlaybackSelectors(t, handler, "legacy-edition", strings.ToLower(flat.Presentation.ID), "legacy-rendition")
	if response.Code != http.StatusConflict {
		t.Fatalf("non-UUID selectors were case-folded: %d %s", response.Code, response.Body.String())
	}
}

func postPlaybackSelectors(t *testing.T, handler *httpapi.Handler, edition, presentation, rendition string) *httptest.ResponseRecorder {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(`{
		"xrMode":"theater",
		"capabilities":{
			"devicePresentationClass":"spatial_vr",
			"containers":["hls","mp4","mov"],"videoCodecs":["h264"],"audioCodecs":["aac"],
			"maxWidth":1920,"maxHeight":1080,"maxBitrate":20000000,
			"projections":["rectilinear"],"stereoLayouts":["mono"],
			"vrViewModes":["immersive","viewport_2d"],"preferredSourceIds":[],
			"allowRemux":true,"allowTranscode":true
		}
	}`), &body); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"editionId": edition, "presentationId": presentation, "renditionId": rendition} {
		if value != "" {
			body[key] = value
		}
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/scenes/scene-1/playback-plans", strings.NewReader(string(encoded)))
	request.Header.Set("Velvet-API-Version", "v1")
	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, request)
	return response
}
