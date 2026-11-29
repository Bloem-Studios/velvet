package accountscope_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/accountscope"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Account Scope changes: a change that names a scene or catalog
// entity outside the scope is refused with the same error a missing item
// gets, before anything reaches the plugin.

var at = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

func noPlaylist(context.Context) (*userdata.Playlist, error) { return nil, nil }

func TestChangeRefusesOutOfScopeItemsAsMissing(t *testing.T) {
	scope := resolve(t, fixture())
	feedback := func(kind, id, library string) userdata.Request {
		action := "less"
		if kind == "scene" {
			action = "dismiss"
		}
		return userdata.Request{Operation: userdata.OpPutRecommendationFeedback, At: at,
			Feedback: &userdata.FeedbackCommand{Action: action, Kind: kind, ID: id, LibraryID: library}}
	}
	playlist := func(sceneIDs ...string) userdata.Request {
		items := []userdata.PlaylistItemInput{}
		for index, id := range sceneIDs {
			items = append(items, userdata.PlaylistItemInput{ID: "item-" + string(rune('a'+index)), SceneID: id})
		}
		return userdata.Request{Operation: userdata.OpPutPlaylist, At: at, PlaylistID: "p1",
			Playlist: &userdata.PlaylistInput{Name: "Mixed", Items: items}}
	}
	for _, testCase := range []struct {
		name    string
		command userdata.Request
		want    error
	}{
		{"history in scope", userdata.Request{Operation: userdata.OpPutHistory, SceneID: "scene-in"}, nil},
		{"history out of scope", userdata.Request{Operation: userdata.OpPutHistory, SceneID: "scene-out"}, storage.ErrSceneNotFound},
		{"history missing", userdata.Request{Operation: userdata.OpPutHistory, SceneID: "scene-gone"}, storage.ErrSceneNotFound},
		{"entity favorite in scope", userdata.Request{Operation: userdata.OpPutEntityFavorite, Kind: "performers", EntityID: "performer-in"}, nil},
		{"entity favorite out of scope", userdata.Request{Operation: userdata.OpPutEntityFavorite, Kind: "performers", EntityID: "performer-out"}, storage.ErrCatalogEntityNotFound},
		{"entity favorite missing", userdata.Request{Operation: userdata.OpPutEntityFavorite, Kind: "tags", EntityID: "tag-gone"}, storage.ErrCatalogEntityNotFound},
		{"scene feedback in scope", feedback("scene", "scene-in", "listed"), nil},
		{"scene feedback out of scope", feedback("scene", "scene-out", "hidden"), storage.ErrSceneNotFound},
		{"scene feedback naming the wrong library", feedback("scene", "scene-out", "listed"), storage.ErrSceneNotFound},
		{"scene feedback missing", feedback("scene", "scene-gone", "listed"), storage.ErrSceneNotFound},
		{"entity feedback in scope", feedback("studio", "studio-in", "listed"), nil},
		{"entity feedback out of scope", feedback("tag", "tag-out", "hidden"), storage.ErrCatalogEntityNotFound},
		{"entity feedback missing", feedback("performer", "performer-gone", "listed"), storage.ErrCatalogEntityNotFound},
		{"playlist in scope", playlist("scene-in"), nil},
		{"empty playlist", playlist(), nil},
		{"playlist adding an out-of-scope scene", playlist("scene-in", "scene-out"), storage.ErrSceneNotFound},
		{"playlist adding a missing scene", playlist("scene-gone"), storage.ErrSceneNotFound},
	} {
		if err := scope.Change(context.Background(), testCase.command, noPlaylist); !errors.Is(err, testCase.want) || (err == nil) != (testCase.want == nil) {
			t.Fatalf("%s: got %v, want %v", testCase.name, err, testCase.want)
		}
	}
}

// Removals name only the caller's own record and answer the same whether or
// not the item exists, so they are not scope-checked.
func TestChangeLeavesRemovalsAndUnscopedChanges(t *testing.T) {
	c := fixture()
	scope := resolve(t, c)
	for _, command := range []userdata.Request{
		{Operation: userdata.OpPutRecommendationFeedback, At: at, Feedback: &userdata.FeedbackCommand{Action: "remove", Kind: "scene", ID: "scene-out", LibraryID: "hidden"}},
		{Operation: userdata.OpPutRecommendationFeedback, At: at, Feedback: &userdata.FeedbackCommand{Action: "reset"}},
		{Operation: userdata.OpDeleteEntityFavorite, Kind: "performers", EntityID: "performer-out"},
		{Operation: userdata.OpPutSetting, Document: "visual"},
		{Operation: userdata.OpClearHistory},
	} {
		if accountscope.Checks(command.Operation) && command.Feedback == nil {
			t.Fatalf("%s must not be scope-checked", command.Operation)
		}
		if err := scope.Change(context.Background(), command, noPlaylist); err != nil {
			t.Fatalf("%s: %v", command.Operation, err)
		}
	}
	if len(c.sceneCalls)+len(c.entityCalls) != 0 {
		t.Fatalf("unchecked changes must look nothing up: %v %v", c.sceneCalls, c.entityCalls)
	}
	for _, operation := range []string{userdata.OpPutHistory, userdata.OpPutEntityFavorite,
		userdata.OpPutRecommendationFeedback, userdata.OpPutPlaylist} {
		if !accountscope.Checks(operation) {
			t.Fatalf("%s must be scope-checked", operation)
		}
	}
}

// An entry already stored in the playlist may be sent back unchanged even
// when its scene is out of scope (it is an Unavailable Entry); only
// a newly named out-of-scope scene is refused. The stored playlist is read
// only when an item is out of scope, so an in-scope edit sends nothing extra.
func TestPlaylistChangeAcceptsEchoedEntries(t *testing.T) {
	scope := resolve(t, fixture())
	stored := &userdata.Playlist{ID: "p1", Name: "Mixed", CreatedAt: at, UpdatedAt: at, Items: []userdata.PlaylistItem{
		{ID: "kept", SceneID: "scene-out", AddedAt: at}, {ID: "gone", SceneID: "scene-gone", AddedAt: at}}}
	reads := 0
	current := func(context.Context) (*userdata.Playlist, error) { reads++; return stored, nil }
	edit := func(items ...userdata.PlaylistItemInput) userdata.Request {
		return userdata.Request{Operation: userdata.OpPutPlaylist, At: at, PlaylistID: "p1",
			Playlist: &userdata.PlaylistInput{Name: "Mixed", Items: items}}
	}

	if err := scope.Change(context.Background(), edit(userdata.PlaylistItemInput{ID: "new", SceneID: "scene-in"}), current); err != nil || reads != 0 {
		t.Fatalf("an in-scope edit must not read the stored playlist: err %v, reads %d", err, reads)
	}
	if err := scope.Change(context.Background(), edit(userdata.PlaylistItemInput{ID: "kept", SceneID: "scene-out"},
		userdata.PlaylistItemInput{ID: "new", SceneID: "scene-in"}, userdata.PlaylistItemInput{ID: "gone", SceneID: "scene-gone"}), current); err != nil {
		t.Fatalf("echoed entries must be accepted: %v", err)
	}
	for _, item := range []userdata.PlaylistItemInput{
		{ID: "new", SceneID: "scene-out"},    // newly named
		{ID: "kept", SceneID: "tag-out"},     // stored id, different scene
		{ID: "other", SceneID: "scene-gone"}, // stored scene, new id
	} {
		if err := scope.Change(context.Background(), edit(item), current); !errors.Is(err, storage.ErrSceneNotFound) {
			t.Fatalf("%v: a newly named out-of-scope scene must be refused: %v", item, err)
		}
	}
	if err := scope.Change(context.Background(), edit(userdata.PlaylistItemInput{ID: "kept", SceneID: "scene-out"}), noPlaylist); !errors.Is(err, storage.ErrSceneNotFound) {
		t.Fatalf("with no stored playlist nothing is echoed: %v", err)
	}
	failed := errors.New("plugin down")
	if err := scope.Change(context.Background(), edit(userdata.PlaylistItemInput{ID: "kept", SceneID: "scene-out"}),
		func(context.Context) (*userdata.Playlist, error) { return nil, failed }); !errors.Is(err, failed) {
		t.Fatalf("a failed playlist read must fail the change: %v", err)
	}
}

func TestEntityChecksLibraryAndOwnership(t *testing.T) {
	scope := resolve(t, fixture())
	for _, testCase := range []struct {
		library, entity string
		want            error
	}{
		{"listed", "performer-in", nil},
		{"hidden", "performer-out", storage.ErrCatalogEntityNotFound},
		{"listed", "performer-out", storage.ErrCatalogEntityNotFound},
		{"hidden", "performer-in", storage.ErrCatalogEntityNotFound},
		{"listed", "performer-gone", storage.ErrCatalogEntityNotFound},
	} {
		if err := scope.Entity(context.Background(), testCase.library, testCase.entity); !errors.Is(err, testCase.want) || (err == nil) != (testCase.want == nil) {
			t.Fatalf("%s in %s: got %v, want %v", testCase.entity, testCase.library, err, testCase.want)
		}
	}
}

// A lookup failure fails the change closed and is never mistaken for a
// missing item.
func TestChangeLookupFailureFailsClosed(t *testing.T) {
	c := fixture()
	scope := resolve(t, c)
	c.lookupErr = errors.New("database down")
	for _, command := range []userdata.Request{
		{Operation: userdata.OpPutHistory, SceneID: "scene-in"},
		{Operation: userdata.OpPutEntityFavorite, Kind: "performers", EntityID: "performer-in"},
	} {
		err := scope.Change(context.Background(), command, noPlaylist)
		if err == nil || errors.Is(err, storage.ErrSceneNotFound) || errors.Is(err, storage.ErrCatalogEntityNotFound) {
			t.Fatalf("%s: a lookup failure must fail closed as an error: %v", command.Operation, err)
		}
	}
	if err := scope.Entity(context.Background(), "listed", "performer-in"); err == nil || errors.Is(err, storage.ErrCatalogEntityNotFound) {
		t.Fatalf("entity lookup failure must fail closed: %v", err)
	}
}

// Clients send an Unavailable Entry back by its id alone, since they never
// see its scene. Restore puts the stored scene back, in place, so
// the plugin receives the playlist it always has; the restored entry is then
// an echo the scope accepts. An edit with no id-only entry is returned as is
// without reading the stored playlist, and an id the playlist does not hold is
// left id-only, so the edit still Echoes and is refused as malformed.
func TestRestoreBringsBackEchoedUnavailableEntries(t *testing.T) {
	scope := resolve(t, fixture())
	stored := &userdata.Playlist{ID: "p1", Name: "Mixed", CreatedAt: at, UpdatedAt: at, Items: []userdata.PlaylistItem{
		{ID: "kept", SceneID: "scene-out", AddedAt: at}, {ID: "listed", SceneID: "scene-in", AddedAt: at}}}
	reads := 0
	current := func(context.Context) (*userdata.Playlist, error) { reads++; return stored, nil }
	edit := func(items ...userdata.PlaylistItemInput) userdata.Request {
		generation := int64(0)
		return userdata.Request{Operation: userdata.OpPutPlaylist, At: at, PlaylistID: "p1",
			Playlist: &userdata.PlaylistInput{Name: "Mixed", Items: items}, ClearGeneration: &generation}
	}

	full := edit(userdata.PlaylistItemInput{ID: "listed", SceneID: "scene-in"}, userdata.PlaylistItemInput{ID: "kept", SceneID: "scene-out"})
	if accountscope.Echoes(full) {
		t.Fatal("an edit naming every scene echoes nothing by id")
	}
	if got, err := accountscope.Restore(context.Background(), full, current); err != nil || !reflect.DeepEqual(got, full) || reads != 0 {
		t.Fatalf("an edit naming every scene is returned unchanged without a read: %#v %v reads %d", got, err, reads)
	}

	idOnly := edit(userdata.PlaylistItemInput{ID: "new", SceneID: "scene-in"}, userdata.PlaylistItemInput{ID: "kept"},
		userdata.PlaylistItemInput{ID: "listed"})
	if !accountscope.Echoes(idOnly) {
		t.Fatal("an entry sent back by its id alone is an echo")
	}
	restored, err := accountscope.Restore(context.Background(), idOnly, current)
	if err != nil {
		t.Fatal(err)
	}
	want := []userdata.PlaylistItemInput{{ID: "new", SceneID: "scene-in"}, {ID: "kept", SceneID: "scene-out"}, {ID: "listed", SceneID: "scene-in"}}
	if !reflect.DeepEqual(restored.Playlist.Items, want) || reads != 1 {
		t.Fatalf("restored %#v (reads %d), want %#v", restored.Playlist.Items, reads, want)
	}
	if idOnly.Playlist.Items[1].SceneID != "" {
		t.Fatal("Restore must not mutate the client's edit")
	}
	if !userdata.Valid(restored) {
		t.Fatal("a restored edit is well formed")
	}
	if err := scope.Change(context.Background(), restored, current); err != nil {
		t.Fatalf("a restored Unavailable Entry is an accepted echo: %v", err)
	}

	unknown, err := accountscope.Restore(context.Background(), edit(userdata.PlaylistItemInput{ID: "never-stored"}), current)
	if err != nil || unknown.Playlist.Items[0].SceneID != "" || userdata.Valid(unknown) || !accountscope.Echoes(unknown) {
		t.Fatalf("an id the playlist does not hold stays id-only and malformed: %#v %v", unknown.Playlist.Items, err)
	}
	if none, err := accountscope.Restore(context.Background(), edit(userdata.PlaylistItemInput{ID: "kept"}), noPlaylist); err != nil ||
		none.Playlist.Items[0].SceneID != "" {
		t.Fatalf("with no stored playlist nothing is restored: %#v %v", none.Playlist.Items, err)
	}
	failed := errors.New("plugin down")
	if _, err := accountscope.Restore(context.Background(), idOnly,
		func(context.Context) (*userdata.Playlist, error) { return nil, failed }); !errors.Is(err, failed) {
		t.Fatalf("a failed playlist read must fail the edit: %v", err)
	}
	for _, other := range []userdata.Request{{Operation: userdata.OpPutHistory, SceneID: "scene-in"}, {Operation: userdata.OpPutPlaylist}} {
		if accountscope.Echoes(other) {
			t.Fatalf("%#v echoes nothing", other)
		}
	}
}
