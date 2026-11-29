package accountscope_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/accountscope"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Account sync is scoped by its target: a single-record target
// answers an Unavailable Entry when its scene or entity is out of scope, a
// playlist answers its own entries as playlists do, settings are untouched.

func syncResult(value string) userdata.Result {
	return userdata.Result{Sync: &userdata.SyncResult{Status: "read", Revision: "r", Value: json.RawMessage(value)}}
}

func TestSyncAnswerFiltersByTarget(t *testing.T) {
	c := fixture()
	scope := resolve(t, c)
	for _, testCase := range []struct {
		name   string
		target userdata.SyncTarget
		value  string
		want   string
	}{
		{"resume in scope", userdata.SyncTarget{Kind: "resume", ID: "scene-in", LibraryID: "listed"}, `{"title":"t"}`, `{"title":"t"}`},
		{"resume of a hidden library", userdata.SyncTarget{Kind: "resume", ID: "scene-out", LibraryID: "hidden"}, `{"title":"t"}`, `{"id":"scene-out","unavailable":true}`},
		{"resume naming a scene of another library", userdata.SyncTarget{Kind: "scene_favorite", ID: "scene-out", LibraryID: "listed"}, `{"title":"t"}`, `{"id":"scene-out","unavailable":true}`},
		{"history out of scope", userdata.SyncTarget{Kind: "history", ID: "scene-out"}, `{"title":"t"}`, `{"id":"scene-out","unavailable":true}`},
		{"history of a deleted scene", userdata.SyncTarget{Kind: "history", ID: "scene-gone"}, `{"title":"t"}`, `{"id":"scene-gone","unavailable":true}`},
		{"entity in scope", userdata.SyncTarget{Kind: "entity_favorite", EntityKind: "performers", ID: "performer-in"}, `{"name":"n"}`, `{"name":"n"}`},
		{"entity out of scope", userdata.SyncTarget{Kind: "entity_favorite", EntityKind: "performers", ID: "performer-out"}, `{"name":"n"}`, `{"id":"performer-out","unavailable":true}`},
		{"nothing stored", userdata.SyncTarget{Kind: "history", ID: "scene-out"}, `null`, `null`},
		{"settings", userdata.SyncTarget{Kind: "setting", ID: "visual"}, `{"value":{"scene":"scene-out"}}`, `{"value":{"scene":"scene-out"}}`},
	} {
		got, err := scope.SyncAnswer(context.Background(), testCase.target, syncResult(testCase.value))
		if err != nil || string(got.Sync.Value) != testCase.want || got.Sync.Revision != "r" || got.Sync.Status != "read" {
			t.Fatalf("%s: %s %v, want %s", testCase.name, got.Sync.Value, err, testCase.want)
		}
	}
}

// An out-of-scope single record keeps the one timestamp the stored record
// carries for its target and nothing else.
func TestSyncAnswerUnavailableRecordKeepsItsTimestamp(t *testing.T) {
	scope := resolve(t, fixture())
	const at = "2026-11-08T12:00:00Z"
	for _, testCase := range []struct {
		name   string
		target userdata.SyncTarget
		value  string
		want   string
	}{
		{"resume", userdata.SyncTarget{Kind: "resume", ID: "scene-out", LibraryID: "hidden"},
			`{"libraryId":"hidden","sceneId":"scene-out","positionMs":5,"durationMs":9,"updatedAt":"` + at + `"}`,
			`{"id":"scene-out","unavailable":true,"updatedAt":"` + at + `"}`},
		{"scene favorite", userdata.SyncTarget{Kind: "scene_favorite", ID: "scene-out", LibraryID: "listed"},
			`{"libraryId":"listed","sceneId":"scene-out","createdAt":"` + at + `"}`,
			`{"id":"scene-out","unavailable":true,"createdAt":"` + at + `"}`},
		{"entity favorite", userdata.SyncTarget{Kind: "entity_favorite", EntityKind: "performers", ID: "performer-out"},
			`{"id":"performer-out","name":"Hidden","imageUrl":"/p.jpg","createdAt":"` + at + `"}`,
			`{"id":"performer-out","unavailable":true,"createdAt":"` + at + `"}`},
		{"history", userdata.SyncTarget{Kind: "history", ID: "scene-out"},
			`{"sceneId":"scene-out","viewedAt":"` + at + `","title":"Hidden","thumbnailUrl":"/t.jpg","playCount":3}`,
			`{"id":"scene-out","unavailable":true,"viewedAt":"` + at + `"}`},
		{"a timestamp of another target is not copied", userdata.SyncTarget{Kind: "history", ID: "scene-out"},
			`{"updatedAt":"` + at + `","createdAt":"` + at + `"}`,
			`{"id":"scene-out","unavailable":true}`},
	} {
		got, err := scope.SyncAnswer(context.Background(), testCase.target, syncResult(testCase.value))
		if err != nil || string(got.Sync.Value) != testCase.want {
			t.Fatalf("%s: %s %v, want %s", testCase.name, got.Sync.Value, err, testCase.want)
		}
	}
	// A record the plugin returned in scope is not rewritten.
	inScope := `{"libraryId":"listed","sceneId":"scene-in","updatedAt":"` + at + `","title":"t"}`
	got, err := scope.SyncAnswer(context.Background(), userdata.SyncTarget{Kind: "resume", ID: "scene-in", LibraryID: "listed"}, syncResult(inScope))
	if err != nil || string(got.Sync.Value) != inScope {
		t.Fatalf("in-scope record: %s %v", got.Sync.Value, err)
	}
}

func TestSyncAnswerKeepsPlaylistEntriesInPlace(t *testing.T) {
	scope := resolve(t, fixture())
	playlist := `{"id":"p","name":"n","createdAt":"2026-11-08T00:00:00Z","updatedAt":"2026-11-08T00:00:00Z","items":[` +
		`{"id":"a","sceneId":"scene-out","addedAt":"2026-11-08T00:00:00Z"},{"id":"b","sceneId":"scene-in","addedAt":"2026-11-08T00:00:00Z"}]}`
	got, err := scope.SyncAnswer(context.Background(), userdata.SyncTarget{Kind: "playlist", ID: "p"}, syncResult(playlist))
	if err != nil {
		t.Fatal(err)
	}
	var answered userdata.Playlist
	if err := json.Unmarshal(got.Sync.Value, &answered); err != nil {
		t.Fatal(err)
	}
	if len(answered.Items) != 2 || answered.Items[0].ID != "a" || !answered.Items[0].Unavailable || answered.Items[0].SceneID != "" ||
		answered.Items[0].AddedAt.IsZero() || answered.Items[1].SceneID != "scene-in" || answered.Items[1].Unavailable {
		t.Fatalf("playlist entries answer like a playlist read: %#v", answered.Items)
	}
}

func TestSyncAnswerPassesReceiptsAndFailsClosed(t *testing.T) {
	c := fixture()
	scope := resolve(t, c)
	receipt := userdata.Result{Sync: &userdata.SyncResult{Status: "applied", Revision: "r"}}
	got, err := scope.SyncAnswer(context.Background(), userdata.SyncTarget{Kind: "history", ID: "scene-out"}, receipt)
	if err != nil || !reflect.DeepEqual(got, receipt) || len(c.sceneCalls) != 0 {
		t.Fatalf("a receipt carries no value and looks nothing up: %#v %v", got, err)
	}
	c.lookupErr = errors.New("database down")
	if _, err := scope.SyncAnswer(context.Background(), userdata.SyncTarget{Kind: "history", ID: "scene-in"}, syncResult(`{}`)); !errors.Is(err, c.lookupErr) {
		t.Fatalf("a failed lookup must fail the answer: %v", err)
	}
}

func TestNamesCatalogItems(t *testing.T) {
	for _, testCase := range []struct {
		command userdata.Request
		want    bool
	}{
		{userdata.Request{Operation: userdata.OpSyncGet, Sync: &userdata.SyncCommand{Target: userdata.SyncTarget{Kind: "setting"}}}, false},
		{userdata.Request{Operation: userdata.OpSyncApply, Sync: &userdata.SyncCommand{Target: userdata.SyncTarget{Kind: "setting"}}}, false},
		{userdata.Request{Operation: userdata.OpSyncGet, Sync: &userdata.SyncCommand{Target: userdata.SyncTarget{Kind: "history"}}}, true},
		{userdata.Request{Operation: userdata.OpSyncApply, Sync: &userdata.SyncCommand{Target: userdata.SyncTarget{Kind: "playlist"}}}, true},
		{userdata.Request{Operation: userdata.OpListHistory}, false},
	} {
		if got := accountscope.NamesCatalogItems(testCase.command); got != testCase.want {
			t.Fatalf("%s %v: %v", testCase.command.Operation, testCase.command.Sync, got)
		}
	}
}

func syncApply(kind, id, library, value string) userdata.Request {
	return userdata.Request{Operation: userdata.OpSyncApply, Sync: &userdata.SyncCommand{
		Target: userdata.SyncTarget{Kind: kind, ID: id, LibraryID: library}, Value: json.RawMessage(value)}}
}

func TestSyncChangeRefusesNewlyNamedOutOfScopeItems(t *testing.T) {
	scope := resolve(t, fixture())
	for _, testCase := range []struct {
		name    string
		command userdata.Request
		want    error
	}{
		{"resume in scope", syncApply("resume", "scene-in", "listed", `{}`), nil},
		{"resume in an unlisted library", syncApply("resume", "scene-out", "hidden", `{}`), storage.ErrLibraryNotFound},
		{"resume of another library's scene", syncApply("resume", "scene-out", "listed", `{}`), storage.ErrSceneNotFound},
		{"favorite", syncApply("scene_favorite", "scene-out", "listed", `{"favorite":true}`), storage.ErrSceneNotFound},
		{"unfavorite", syncApply("scene_favorite", "scene-out", "hidden", `{"favorite":false}`), nil},
		{"history", syncApply("history", "scene-out", "", `{}`), storage.ErrSceneNotFound},
		{"entity", syncApply("entity_favorite", "performer-out", "", `{}`), storage.ErrCatalogEntityNotFound},
		{"entity in scope", syncApply("entity_favorite", "performer-in", "", `{}`), nil},
		{"removal", syncApply("history", "scene-out", "", `null`), nil},
		{"setting", syncApply("setting", "visual", "", `{"value":{"scene":"scene-out"}}`), nil},
		{"new playlist entry", syncApply("playlist", "p", "", `{"name":"n","items":[{"id":"a","sceneId":"scene-out"}]}`), storage.ErrSceneNotFound},
	} {
		err := scope.Change(context.Background(), testCase.command, noPlaylist)
		if !errors.Is(err, testCase.want) || (testCase.want == nil && err != nil) {
			t.Fatalf("%s: %v, want %v", testCase.name, err, testCase.want)
		}
	}
	if !accountscope.Checks(userdata.OpSyncApply) {
		t.Fatal("sync apply must be scope-checked")
	}
}

func TestSyncPlaylistEchoesAreRestoredAndAccepted(t *testing.T) {
	scope := resolve(t, fixture())
	stored := &userdata.Playlist{ID: "p", Items: []userdata.PlaylistItem{{ID: "kept", SceneID: "scene-out"}, {ID: "other", SceneID: "scene-in"}}}
	reads := 0
	current := func(context.Context) (*userdata.Playlist, error) { reads++; return stored, nil }

	edit := syncApply("playlist", "p", "", `{"name":"n","items":[{"id":"other","sceneId":"scene-in"},{"id":"kept"}]}`)
	if !accountscope.Echoes(edit) {
		t.Fatal("an id-only sync playlist entry is an echo")
	}
	restored, err := accountscope.Restore(context.Background(), edit, current)
	if err != nil || accountscope.Echoes(restored) || reads != 1 {
		t.Fatalf("restore: %v %d", err, reads)
	}
	var value userdata.PlaylistInput
	if err := json.Unmarshal(restored.Sync.Value, &value); err != nil {
		t.Fatal(err)
	}
	want := []userdata.PlaylistItemInput{{ID: "other", SceneID: "scene-in"}, {ID: "kept", SceneID: "scene-out"}}
	if !reflect.DeepEqual(value.Items, want) || string(edit.Sync.Value) == string(restored.Sync.Value) {
		t.Fatalf("restored entries: %#v; the caller's command must not change: %s", value.Items, edit.Sync.Value)
	}
	if err := scope.Change(context.Background(), restored, current); err != nil {
		t.Fatalf("an echoed entry is accepted whatever its scene: %v", err)
	}

	unknown, err := accountscope.Restore(context.Background(), syncApply("playlist", "p", "", `{"name":"n","items":[{"id":"never"}]}`), current)
	if err != nil || !accountscope.Echoes(unknown) {
		t.Fatalf("an id the playlist does not hold stays id-only: %v", err)
	}

	whole := syncApply("playlist", "p", "", `{"name":"n","items":[{"id":"other","sceneId":"scene-in"}]}`)
	reads = 0
	same, err := accountscope.Restore(context.Background(), whole, current)
	if err != nil || reads != 0 || string(same.Sync.Value) != string(whole.Sync.Value) {
		t.Fatalf("an edit naming every scene reaches the plugin byte for byte: %v %d", err, reads)
	}
}

func TestSyncSettingsDoNotResolveTheScope(t *testing.T) {
	c := fixture()
	scope := resolve(t, c)
	if err := scope.Change(context.Background(), syncApply("setting", "visual", "", `{"value":{}}`), noPlaylist); err != nil {
		t.Fatal(err)
	}
	if len(c.sceneCalls)+len(c.entityCalls) != 0 {
		t.Fatalf("settings look nothing up: %v %v", c.sceneCalls, c.entityCalls)
	}
}
