package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type metadataInterestStub struct {
	scenes   []string
	entities [][]string
}

func (stub *metadataInterestStub) RecordSceneMetadataInterest(_ context.Context, sceneID string, _ time.Time) error {
	stub.scenes = append(stub.scenes, sceneID)
	return nil
}

func (stub *metadataInterestStub) RecordMetadataInterest(_ context.Context, entityIDs []string, _ time.Time) error {
	stub.entities = append(stub.entities, entityIDs)
	return nil
}

// interestEntityCatalogStub serves entity graphs on top of the scene catalog stub.
type interestEntityCatalogStub struct {
	canonicalSceneStoreStub
	graphs map[string]storage.CatalogEntityGraph
}

func (stub interestEntityCatalogStub) GetCatalogEntityGraph(_ context.Context, id string) (storage.CatalogEntityGraph, error) {
	graph, ok := stub.graphs[id]
	if !ok {
		return storage.CatalogEntityGraph{}, storage.ErrCatalogEntityNotFound
	}
	return graph, nil
}

func TestStartingPlaybackRecordsInterestInTheScene(t *testing.T) {
	principal := httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "user-owner", Roles: []string{"user"}}
	store := &playbackSessionStoreStub{session: storage.PlaybackSession{ID: "session-owned", Status: "ready",
		SceneID: "scene-1", OwnerSubjectDigest: httpapi.PrincipalIdentityDigest(principal)}}
	interest := &metadataInterestStub{}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		PlaybackSessions: store,
		MetadataInterest: interest,
		Identity:         identityResolverStub{principal: principal},
	})
	post := func(body string) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodPost,
			"/api/v1/playback-sessions/session-owned/activity", strings.NewReader(body)))
		if response.Code != http.StatusOK {
			t.Fatalf("record activity: code=%d body=%s", response.Code, response.Body.String())
		}
	}
	post(`{"eventId":"11111111-1111-4111-8111-111111111111","sequence":1,"kind":"started","positionMs":0,"durationMs":10000,"playbackRate":1,"reason":"play"}`)
	if len(interest.scenes) != 1 || interest.scenes[0] != "scene-1" {
		t.Fatalf("start interest = %v", interest.scenes)
	}
	post(`{"eventId":"22222222-2222-4222-8222-222222222222","sequence":2,"kind":"progress","positionMs":5000,"durationMs":10000,"playbackRate":1,"reason":"tick"}`)
	if len(interest.scenes) != 1 || len(interest.entities) != 0 {
		t.Fatalf("progress recorded interest: scenes=%v entities=%v", interest.scenes, interest.entities)
	}
}

func TestOpeningAPerformerRecordsInterestInIt(t *testing.T) {
	const libraryID = "library-1"
	catalog := interestEntityCatalogStub{graphs: map[string]storage.CatalogEntityGraph{
		"performer-1": {Entity: storage.CatalogEntity{ID: "performer-1", LibraryID: libraryID,
			Kind: storage.CatalogEntityPerformer, Name: "Rilla Rook"}},
		"studio-1": {Entity: storage.CatalogEntity{ID: "studio-1", LibraryID: libraryID,
			Kind: storage.CatalogEntityStudio, Name: "Studio"}},
	}}
	interest := &metadataInterestStub{}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Catalog:          catalogread.New(catalog),
		MetadataInterest: interest,
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "user-reader", Roles: []string{"user"},
		}},
	})
	get := func(entityID string) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet,
			"/api/v1/libraries/"+libraryID+"/entities/"+entityID, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("get %s: code=%d body=%s", entityID, response.Code, response.Body.String())
		}
	}
	get("performer-1")
	if len(interest.entities) != 1 || len(interest.entities[0]) != 1 || interest.entities[0][0] != "performer-1" {
		t.Fatalf("performer interest = %v", interest.entities)
	}
	get("studio-1")
	if len(interest.entities) != 1 || len(interest.scenes) != 0 {
		t.Fatalf("studio recorded interest: entities=%v scenes=%v", interest.entities, interest.scenes)
	}
}
