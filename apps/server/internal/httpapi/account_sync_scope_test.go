package httpapi_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Account sync is Account Scope checked. A read answers an
// out-of-scope item as an Unavailable Entry, and an apply naming a new
// out-of-scope item is refused before the plugin is invoked.

var syncRevision = "v1:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 64)

func syncRead(target map[string]any) map[string]any { return map[string]any{"target": target} }

func syncApply(target map[string]any, value any) map[string]any {
	return map[string]any{"target": target, "operationId": "operation-1", "expectedRevision": syncRevision, "value": value, "clearGeneration": 0}
}

func syncJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAccountSyncReadAnswersOutOfScopeItemsAsUnavailable(t *testing.T) {
	fixture := newAccountScopeFixture(t)
	routes, recorder := fixture.recordedRoutes(t)
	at := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	read := func(target map[string]any, value any) map[string]any {
		recorder.results[userdata.OpSyncGet] = userdata.Result{Sync: &userdata.SyncResult{Status: "read", Revision: syncRevision, Value: syncJSON(t, value)}}
		return performJSONRequest(t, routes, http.MethodPost, "/api/v1/account-sync/read", syncRead(target), http.StatusOK)
	}
	// The record keeps the one timestamp the plugin stored for the target.
	unavailable := func(id, timestamp string) map[string]any {
		return map[string]any{"id": id, "unavailable": true, timestamp: "2026-11-08T12:00:00Z"}
	}
	for _, testCase := range []struct {
		name         string
		target       map[string]any
		inValue      any
		outTarget    map[string]any
		outValue     any
		outAnswer    map[string]any
		catalogWords []string
	}{
		{name: "resume", target: map[string]any{"kind": "resume", "id": fixture.sceneIn.ID, "libraryId": fixture.listed.ID},
			inValue:   userdata.Resume{LibraryID: fixture.listed.ID, SceneID: fixture.sceneIn.ID, PositionMS: 5, DurationMS: 100, UpdatedAt: at},
			outTarget: map[string]any{"kind": "resume", "id": fixture.sceneOut.ID, "libraryId": fixture.hidden.ID},
			outValue:  userdata.Resume{LibraryID: fixture.hidden.ID, SceneID: fixture.sceneOut.ID, PositionMS: 5, DurationMS: 100, UpdatedAt: at},
			outAnswer: unavailable(fixture.sceneOut.ID, "updatedAt"), catalogWords: []string{fixture.hidden.ID, "positionMs", "durationMs"}},
		{name: "scene favorite naming another library's scene",
			target:    map[string]any{"kind": "scene_favorite", "id": fixture.sceneIn.ID, "libraryId": fixture.listed.ID},
			inValue:   userdata.Favorite{LibraryID: fixture.listed.ID, SceneID: fixture.sceneIn.ID, CreatedAt: at},
			outTarget: map[string]any{"kind": "scene_favorite", "id": fixture.sceneOut.ID, "libraryId": fixture.listed.ID},
			outValue:  userdata.Favorite{LibraryID: fixture.listed.ID, SceneID: fixture.sceneOut.ID, CreatedAt: at}, outAnswer: unavailable(fixture.sceneOut.ID, "createdAt"), catalogWords: []string{fixture.listed.ID}},
		{name: "history", target: map[string]any{"kind": "history", "id": fixture.sceneIn.ID},
			inValue:   userdata.HistoryEntry{SceneID: fixture.sceneIn.ID, ViewedAt: at, Title: "Listed title"},
			outTarget: map[string]any{"kind": "history", "id": fixture.sceneOut.ID},
			outValue:  userdata.HistoryEntry{SceneID: fixture.sceneOut.ID, ViewedAt: at, Title: "Hidden title", ThumbnailURL: "/hidden.jpg"},
			outAnswer: unavailable(fixture.sceneOut.ID, "viewedAt"), catalogWords: []string{"Hidden title", "hidden.jpg"}},
		{name: "entity favorite", target: map[string]any{"kind": "entity_favorite", "entityKind": "performers", "id": fixture.performerIn.ID},
			inValue:   userdata.EntityFavorite{ID: fixture.performerIn.ID, Name: "Listed performer", CreatedAt: at},
			outTarget: map[string]any{"kind": "entity_favorite", "entityKind": "performers", "id": fixture.performerOut.ID},
			outValue:  userdata.EntityFavorite{ID: fixture.performerOut.ID, Name: "Hidden performer", ImageURL: "/p.jpg", CreatedAt: at},
			outAnswer: unavailable(fixture.performerOut.ID, "createdAt"), catalogWords: []string{"Hidden performer", "p.jpg"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			kept := read(testCase.target, testCase.inValue)
			value, _ := kept["value"].(map[string]any)
			if kept["status"] != "read" || kept["revision"] != syncRevision || value == nil || value["unavailable"] != nil {
				t.Fatalf("an in-scope item is answered as before: %#v", kept)
			}
			hidden := read(testCase.outTarget, testCase.outValue)
			if hidden["status"] != "read" || hidden["revision"] != syncRevision || !reflect.DeepEqual(hidden["value"], any(testCase.outAnswer)) {
				t.Fatalf("an out-of-scope item is answered as an Unavailable Entry: %#v", hidden)
			}
			encoded := string(syncJSON(t, hidden))
			for _, word := range testCase.catalogWords {
				if strings.Contains(encoded, word) {
					t.Fatalf("the Unavailable Entry leaks %q: %s", word, encoded)
				}
			}
		})
	}

	t.Run("playlist", func(t *testing.T) {
		playlist := userdata.Playlist{ID: "p1", Name: "Mixed", CreatedAt: at, UpdatedAt: at, Items: []userdata.PlaylistItem{
			{ID: "hidden-item", SceneID: fixture.sceneOut.ID, AddedAt: at}, {ID: "listed-item", SceneID: fixture.sceneIn.ID, AddedAt: at}}}
		body := read(map[string]any{"kind": "playlist", "id": "p1"}, playlist)
		items := body["value"].(map[string]any)["items"].([]any)
		first, second := items[0].(map[string]any), items[1].(map[string]any)
		if len(items) != 2 || first["id"] != "hidden-item" || first["unavailable"] != true || first["sceneId"] != nil || first["addedAt"] == nil ||
			second["id"] != "listed-item" || second["sceneId"] != fixture.sceneIn.ID || second["unavailable"] != nil {
			t.Fatalf("the playlist answers like a playlist read, in order: %#v", items)
		}
	})

	t.Run("nothing stored stays absent and settings are untouched", func(t *testing.T) {
		recorder.results[userdata.OpSyncGet] = userdata.Result{Sync: &userdata.SyncResult{Status: "read", Revision: syncRevision, Value: []byte("null")}}
		body := performJSONRequest(t, routes, http.MethodPost, "/api/v1/account-sync/read",
			syncRead(map[string]any{"kind": "history", "id": fixture.sceneOut.ID}), http.StatusOK)
		if body["value"] != nil {
			t.Fatalf("an absent record stays absent: %#v", body)
		}
		recorder.requests = nil
		setting := read(map[string]any{"kind": "setting", "id": "visual"}, userdata.Setting{Value: json.RawMessage(`{"scene":"` + fixture.sceneOut.ID + `"}`), UpdatedAt: at})
		if setting["value"].(map[string]any)["value"].(map[string]any)["scene"] != fixture.sceneOut.ID {
			t.Fatalf("settings are never filtered: %#v", setting)
		}
	})
}

func TestAccountSyncApplyRefusesNewOutOfScopeItems(t *testing.T) {
	fixture := newAccountScopeFixture(t)
	routes, recorder := fixture.recordedRoutes(t)
	recorder.results[userdata.OpSyncApply] = userdata.Result{Sync: &userdata.SyncResult{Status: "applied", Revision: syncRevision}}
	apply := func(target map[string]any, value any, status int) map[string]any {
		recorder.requests = nil
		return performJSONRequest(t, routes, http.MethodPost, "/api/v1/account-sync/apply", syncApply(target, value), status)
	}
	applied := func() bool {
		for _, request := range recorder.requests {
			if request.Operation == userdata.OpSyncApply {
				return true
			}
		}
		return false
	}
	playlist := func(sceneID string) map[string]any {
		return map[string]any{"name": "Mixed", "items": []map[string]any{{"id": "new-item", "sceneId": sceneID}}}
	}
	for _, testCase := range []struct {
		name                     string
		in, out, gone            map[string]any
		inValue, outValue, goneV any
		code                     string
		removal                  any
	}{
		{name: "resume", code: "library_not_found", inValue: map[string]any{"positionMs": 1000, "durationMs": 60000},
			in:   map[string]any{"kind": "resume", "id": fixture.sceneIn.ID, "libraryId": fixture.listed.ID},
			out:  map[string]any{"kind": "resume", "id": fixture.sceneOut.ID, "libraryId": fixture.hidden.ID},
			gone: map[string]any{"kind": "resume", "id": fixture.sceneOut.ID, "libraryId": missingID}},
		{name: "scene favorite", code: "scene_not_found", inValue: map[string]any{"favorite": true}, removal: map[string]any{"favorite": false},
			in:   map[string]any{"kind": "scene_favorite", "id": fixture.sceneIn.ID, "libraryId": fixture.listed.ID},
			out:  map[string]any{"kind": "scene_favorite", "id": fixture.sceneOut.ID, "libraryId": fixture.listed.ID},
			gone: map[string]any{"kind": "scene_favorite", "id": missingID, "libraryId": fixture.listed.ID}},
		{name: "history", code: "scene_not_found", inValue: map[string]any{"plays": 1, "watchedSeconds": 12},
			in:   map[string]any{"kind": "history", "id": fixture.sceneIn.ID},
			out:  map[string]any{"kind": "history", "id": fixture.sceneOut.ID},
			gone: map[string]any{"kind": "history", "id": missingID}},
		{name: "entity favorite", code: "catalog_entity_not_found", inValue: map[string]any{"name": "Performer"},
			in:   map[string]any{"kind": "entity_favorite", "entityKind": "performers", "id": fixture.performerIn.ID},
			out:  map[string]any{"kind": "entity_favorite", "entityKind": "performers", "id": fixture.performerOut.ID},
			gone: map[string]any{"kind": "entity_favorite", "entityKind": "performers", "id": missingID}},
		{name: "playlist", code: "scene_not_found", inValue: playlist(fixture.sceneIn.ID), outValue: playlist(fixture.sceneOut.ID), goneV: playlist(missingID),
			in: map[string]any{"kind": "playlist", "id": "p1"}, out: map[string]any{"kind": "playlist", "id": "p1"}, gone: map[string]any{"kind": "playlist", "id": "p1"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			outValue, goneValue := testCase.outValue, testCase.goneV
			if outValue == nil {
				outValue, goneValue = testCase.inValue, testCase.inValue
			}
			apply(testCase.in, testCase.inValue, http.StatusOK)
			if !applied() {
				t.Fatalf("an in-scope apply reaches the plugin: %v", recorder.operations())
			}
			refused := apply(testCase.out, outValue, http.StatusNotFound)
			if applied() {
				t.Fatalf("a refused apply must not reach the plugin: %v", recorder.operations())
			}
			missing := apply(testCase.gone, goneValue, http.StatusNotFound)
			expectIndistinguishable(t, testCase.name, refused, missing, testCase.code)
			// A removal names only the caller's own record.
			apply(testCase.out, testCase.removal, http.StatusOK)
			if !applied() {
				t.Fatalf("a removal is not scope-checked: %v", recorder.operations())
			}
		})
	}
}

func TestAccountSyncApplyRestoresEchoedUnavailableEntries(t *testing.T) {
	fixture := newAccountScopeFixture(t)
	routes, recorder := fixture.recordedRoutes(t)
	at := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	stored := &userdata.Playlist{ID: "p1", Name: "Mixed", CreatedAt: at, UpdatedAt: at, Items: []userdata.PlaylistItem{
		{ID: "hidden-item", SceneID: fixture.sceneOut.ID, AddedAt: at}, {ID: "listed-item", SceneID: fixture.sceneIn.ID, AddedAt: at}}}
	recorder.results[userdata.OpGetPlaylist] = userdata.Result{Playlist: stored}
	recorder.results[userdata.OpSyncApply] = userdata.Result{Sync: &userdata.SyncResult{Status: "applied", Revision: syncRevision}}
	target := map[string]any{"kind": "playlist", "id": "p1"}
	apply := func(name string, items []map[string]any, status int) map[string]any {
		recorder.requests = nil
		return performJSONRequest(t, routes, http.MethodPost, "/api/v1/account-sync/apply", syncApply(target, map[string]any{"name": name, "items": items}), status)
	}
	applied := func() bool {
		for _, request := range recorder.requests {
			if request.Operation == userdata.OpSyncApply {
				return true
			}
		}
		return false
	}

	apply("Reordered", []map[string]any{{"id": "listed-item", "sceneId": fixture.sceneIn.ID}, {"id": "hidden-item"}}, http.StatusOK)
	if ops := recorder.operations(); len(ops) != 2 || ops[0] != userdata.OpGetPlaylist || ops[1] != userdata.OpSyncApply {
		t.Fatalf("an echoed entry reads the playlist once, then applies: %v", ops)
	}
	forwarded := recorder.requests[1]
	var value userdata.PlaylistInput
	if err := json.Unmarshal(forwarded.Sync.Value, &value); err != nil {
		t.Fatal(err)
	}
	want := []userdata.PlaylistItemInput{{ID: "listed-item", SceneID: fixture.sceneIn.ID}, {ID: "hidden-item", SceneID: fixture.sceneOut.ID}}
	if !reflect.DeepEqual(value.Items, want) || value.Name != "Reordered" || forwarded.PlaylistID != "" {
		t.Fatalf("the plugin receives every entry with its scene, in order: %#v %s", forwarded, forwarded.Sync.Value)
	}

	// The same entry sent with its stored scene is also accepted.
	apply("Same", []map[string]any{{"id": "hidden-item", "sceneId": fixture.sceneOut.ID}, {"id": "listed-item", "sceneId": fixture.sceneIn.ID}}, http.StatusOK)
	if !applied() {
		t.Fatalf("an unchanged stored entry is accepted: %v", recorder.operations())
	}
	// A stored id cannot carry a newly named out-of-scope scene.
	body := apply("Swap", []map[string]any{{"id": "listed-item", "sceneId": fixture.sceneOut.ID}}, http.StatusNotFound)
	if apiErrorCode(body) != "scene_not_found" || applied() {
		t.Fatalf("%#v %v", body, recorder.operations())
	}
	// An id-only entry the playlist does not hold is malformed.
	body = apply("Bad", []map[string]any{{"id": "never-stored"}}, http.StatusBadRequest)
	if apiErrorCode(body) != "invalid_request" || applied() {
		t.Fatalf("%#v %v", body, recorder.operations())
	}
}

func TestAccountSyncConflictValueIsAccountScopeFiltered(t *testing.T) {
	fixture := newAccountScopeFixture(t)
	routes, recorder := fixture.recordedRoutes(t)
	at := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	recorder.results[userdata.OpSyncApply] = userdata.Result{Sync: &userdata.SyncResult{Status: "conflict", Revision: syncRevision,
		Value: syncJSON(t, userdata.HistoryEntry{SceneID: fixture.sceneOut.ID, ViewedAt: at, Title: "Hidden title"})}}
	// A removal is allowed for an out-of-scope scene, and its conflict value must not leak.
	body := performJSONRequest(t, routes, http.MethodPost, "/api/v1/account-sync/apply",
		syncApply(map[string]any{"kind": "history", "id": fixture.sceneOut.ID}, nil), http.StatusOK)
	value, _ := body["value"].(map[string]any)
	if body["status"] != "conflict" || value["unavailable"] != true || value["title"] != nil || value["viewedAt"] != "2026-11-08T12:00:00Z" || len(value) != 3 {
		t.Fatalf("a conflict value is filtered like a read: %#v", body)
	}
}

func TestAccountSyncScopeLookupFailureFailsTheAnswer(t *testing.T) {
	fixture := newAccountScopeFixture(t)
	dependencies := fixture.dependencies()
	dependencies.AccountScope = failingScopeLookups{}
	dependencies.HomeRails = &userDataForwarder{result: userdata.Result{Sync: &userdata.SyncResult{Status: "read", Revision: syncRevision,
		Value: syncJSON(t, userdata.HistoryEntry{SceneID: fixture.sceneOut.ID, ViewedAt: time.Now().UTC()})}}}
	routes := httpapi.NewTestHandler(t, dependencies).Routes()
	performJSONRequest(t, routes, http.MethodPost, "/api/v1/account-sync/read",
		syncRead(map[string]any{"kind": "history", "id": fixture.sceneOut.ID}), http.StatusInternalServerError)
}
