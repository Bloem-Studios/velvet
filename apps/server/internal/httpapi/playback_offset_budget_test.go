package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/playback"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

// limitedClientPolicies is the default policy with a playback bitrate limit.
type limitedClientPolicies struct {
	httpapi.ClientPolicyStore
	maxBitrate int64
}

func (policies limitedClientPolicies) ResolveClientPolicy(_ context.Context,
	policyContext storage.ClientPolicyContext) (storage.EffectiveClientPolicy, error) {
	policy := storage.DefaultClientPolicy(policyContext.Environment, time.Now())
	policy.Rules.MaxPlaybackBitrate = policies.maxBitrate
	return policy, nil
}

// surroundSessionStore is a scene store whose blobs are inspected as 7.1
// E-AC-3 and which records the session it creates.
type surroundSessionStore struct {
	canonicalSceneStoreStub
	created *storage.CreatePlaybackSessionParams
}

func (surroundSessionStore) BlobAudioStreams(context.Context, string) ([]storage.AudioStream, bool, error) {
	return []storage.AudioStream{{Codec: "eac3", Channels: 8, ChannelLayout: "7.1"}}, true, nil
}

func (store surroundSessionStore) CreatePlaybackSession(_ context.Context,
	params storage.CreatePlaybackSessionParams) (storage.PlaybackSession, error) {
	*store.created = params
	return storage.PlaybackSession{ID: "00000000-0000-4000-8000-000000000042"}, nil
}

func (surroundSessionStore) FailPlaybackSession(context.Context, string) error { return nil }

type startedDelivery struct{}

func (startedDelivery) Start(context.Context, string) error { return nil }

// TestOffsetAudioFitsThePolicyBitrateLimit: a policy limit
// below the client's own limit is the effective limit. An offset session's
// AAC (7.1, 512 kb/s by its ladder) is capped at a quarter of it, and the
// video gets the rest, so audio and video together stay within the policy.
func TestOffsetAudioFitsThePolicyBitrateLimit(t *testing.T) {
	graph := playbackSceneGraphFixture()
	for presentation := range graph.Editions[0].Presentations {
		for rendition := range graph.Editions[0].Presentations[presentation].Renditions {
			value := &graph.Editions[0].Presentations[presentation].Renditions[rendition].Rendition
			value.VideoCodec, value.AudioCodec, value.DurationMS = "hevc", "eac3", 3_600_000
		}
	}
	var created storage.CreatePlaybackSessionParams
	store := surroundSessionStore{canonicalSceneStoreStub: canonicalSceneStoreStub{graph: graph}, created: &created}
	planner := playback.New(store, playbackCapabilityStub{})
	planner.SetDelivery(startedDelivery{})
	identity := identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "fixture-user", Roles: []string{"user"},
	}}
	const policyLimit = 1_000_000
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: &identity, Scenes: store.canonicalSceneStoreStub,
		PlaybackPlanner: planner, ClientPolicies: limitedClientPolicies{maxBitrate: policyLimit}})
	body := `{"xrMode":"theater","startPositionMs":600000,"capabilities":{
		"devicePresentationClass":"theater_only","containers":["hls","mp4"],"videoCodecs":["h264"],
		"audioCodecs":["eac3","aac"],"maxWidth":1920,"maxHeight":1080,"maxBitrate":10000000,
		"projections":["rectilinear"],"stereoLayouts":["mono"],"vrViewModes":["viewport_2d"],
		"preferredSourceIds":[],"allowRemux":true,"allowTranscode":true}}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/scenes/scene-1/playback-plans", strings.NewReader(body))
	request.Header.Set("Velvet-API-Version", "v1")
	response := httptest.NewRecorder()
	handler.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("plan: %d %s", response.Code, response.Body.String())
	}
	var streams transcode.Plan
	if err := json.Unmarshal([]byte(created.StreamPlanJSON), &streams); err != nil {
		t.Fatal(err)
	}
	if created.StartPositionMS != 600_000 || streams.Audio.OutputCodec != "aac" || streams.ExpectedAudioChannels != 8 {
		t.Fatalf("session start %d, audio %+v, %d channels; want an offset 7.1 AAC conversion",
			created.StartPositionMS, streams.Audio, streams.ExpectedAudioChannels)
	}
	if streams.ExpectedAudioBitrate > policyLimit/4 ||
		streams.ExpectedBitrate+streams.ExpectedAudioBitrate > policyLimit {
		t.Fatalf("video %d + audio %d b/s; want audio at most %d and the total within the %d policy limit",
			streams.ExpectedBitrate, streams.ExpectedAudioBitrate, policyLimit/4, policyLimit)
	}
}
