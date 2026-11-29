package accountscope

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Changes follow the same scope rules as reads. A change that names a scene
// or catalog entity outside the scope is refused with the very error a
// missing item gets (storage.ErrSceneNotFound or
// storage.ErrCatalogEntityNotFound), so the answer never reveals that the item
// exists, and it is refused before anything reaches the plugin.
//
// Only changes that add or update a reference are checked. Removals (an
// entity favorite, a feedback item, a follow) name only the caller's own
// record and already answer the same whether or not the item exists.

// CurrentPlaylist reads the playlist a change edits, nil when none is stored.
type CurrentPlaylist func(context.Context) (*userdata.Playlist, error)

// changeRules are the user-data changes that name catalog items.
var changeRules = map[string]func(Scope, context.Context, userdata.Request, CurrentPlaylist) error{
	userdata.OpPutHistory: func(scope Scope, ctx context.Context, command userdata.Request, _ CurrentPlaylist) error {
		return scope.requireScenes(ctx, []string{command.SceneID})
	},
	// A clip names its scene. A rename sends the clip back under
	// the scene it was answered under, which is in scope.
	userdata.OpPutClip: func(scope Scope, ctx context.Context, command userdata.Request, _ CurrentPlaylist) error {
		if command.Clip == nil {
			return nil
		}
		return scope.requireScenes(ctx, []string{command.Clip.SceneID})
	},
	// A timed-action choice names its scene, on reads too.
	userdata.OpGetTimedActionChoices: func(scope Scope, ctx context.Context, command userdata.Request, _ CurrentPlaylist) error {
		return scope.requireScenes(ctx, []string{command.SceneID})
	},
	userdata.OpPutTimedActionChoice: func(scope Scope, ctx context.Context, command userdata.Request, _ CurrentPlaylist) error {
		return scope.requireScenes(ctx, []string{command.SceneID})
	},
	userdata.OpPutEntityFavorite: func(scope Scope, ctx context.Context, command userdata.Request, _ CurrentPlaylist) error {
		inScope, err := scope.entities(ctx, []string{command.EntityID})
		if err != nil {
			return err
		}
		if !inScope(command.EntityID) {
			return storage.ErrCatalogEntityNotFound
		}
		return nil
	},
	userdata.OpPutRecommendationFeedback: Scope.feedbackChange,
	userdata.OpPutPlaylist:               Scope.playlistChange,
	userdata.OpSyncApply:                 Scope.syncChange,
}

// Checks reports whether Change checks operation, so a caller resolves the
// scope only when it is needed.
func Checks(operation string) bool {
	_, ok := changeRules[operation]
	return ok
}

// Change refuses command when it names a scene or catalog entity outside the
// scope. current is read only for a playlist edit that names an out-of-scope
// scene. A lookup failure fails the change; it is never reported as a missing
// item.
func (scope Scope) Change(ctx context.Context, command userdata.Request, current CurrentPlaylist) error {
	rule, ok := changeRules[command.Operation]
	if !ok {
		return nil
	}
	return rule(scope, ctx, command, current)
}

// Entity refuses a change naming entityID under libraryID unless the library
// is listable and the entity belongs to it.
func (scope Scope) Entity(ctx context.Context, libraryID, entityID string) error {
	owners, err := scope.libraryOf(ctx, []string{entityID}, scope.lookups.CatalogEntityLibraries)
	if err != nil {
		return err
	}
	if !scope.Contains(libraryID) || owners[entityID] != libraryID {
		return storage.ErrCatalogEntityNotFound
	}
	return nil
}

// feedbackChange checks the item a dismiss or less-like names, exactly as the
// feedback read keeps it: its library is listable and the item belongs to it.
func (scope Scope) feedbackChange(ctx context.Context, command userdata.Request, _ CurrentPlaylist) error {
	item := command.Feedback
	if item == nil || item.Action == "remove" || item.Action == "reset" {
		return nil
	}
	if item.Kind != "scene" {
		return scope.Entity(ctx, item.LibraryID, item.ID)
	}
	owners, err := scope.libraryOf(ctx, []string{item.ID}, scope.lookups.SceneLibraries)
	if err != nil {
		return err
	}
	if !scope.Contains(item.LibraryID) || owners[item.ID] != item.LibraryID {
		return storage.ErrSceneNotFound
	}
	return nil
}

// playlistChange refuses a playlist edit that newly names an out-of-scope
// scene. An entry already stored in the playlist and sent back unchanged is
// accepted whatever its scene: it is an Unavailable Entry the client cannot
// see into, and keeping it means an edit never loses entries.
// Clients send such an entry back by its id alone; Restore has already put the
// stored scene back, so an id-only echo matches by id. An entry sent with a
// scene matches only when both its id and scene are the stored ones, so a
// stored id cannot carry a newly named scene. The stored playlist is read
// only when needed, so an in-scope edit sends the plugin nothing but the edit.
func (scope Scope) playlistChange(ctx context.Context, command userdata.Request, current CurrentPlaylist) error {
	if command.Playlist == nil || len(command.Playlist.Items) == 0 {
		return nil
	}
	ids := make([]string, 0, len(command.Playlist.Items))
	for _, item := range command.Playlist.Items {
		ids = append(ids, item.SceneID)
	}
	inScope, err := scope.scenes(ctx, ids)
	if err != nil {
		return err
	}
	var outside []userdata.PlaylistItemInput
	for _, item := range command.Playlist.Items {
		if !inScope(item.SceneID) {
			outside = append(outside, item)
		}
	}
	if len(outside) == 0 {
		return nil
	}
	stored, err := current(ctx)
	if err != nil {
		return err
	}
	echoed := map[userdata.PlaylistItemInput]bool{}
	if stored != nil {
		for _, item := range stored.Items {
			echoed[userdata.PlaylistItemInput{ID: item.ID, SceneID: item.SceneID}] = true
		}
	}
	for _, item := range outside {
		if !echoed[item] {
			return storage.ErrSceneNotFound
		}
	}
	return nil
}

func (scope Scope) requireScenes(ctx context.Context, ids []string) error {
	inScope, err := scope.scenes(ctx, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !inScope(id) {
			return storage.ErrSceneNotFound
		}
	}
	return nil
}

// Echoes reports whether command is a playlist edit that sends an entry back
// by its id alone, the way clients return an Unavailable Entry.
func Echoes(command userdata.Request) bool {
	playlist := editedPlaylist(command)
	if playlist == nil {
		return false
	}
	for _, item := range playlist.Items {
		if item.SceneID == "" {
			return true
		}
	}
	return false
}

// Restore returns command with each id-only entry's scene taken from the
// stored playlist, in place, so the plugin receives the playlist it always
// has and the edit needs no merge. It reads current only when command
// Echoes. An id the stored playlist does not hold is left id-only, so the
// restored edit still Echoes and the caller refuses it as malformed: it names
// no scene. command itself is never changed.
func Restore(ctx context.Context, command userdata.Request, current CurrentPlaylist) (userdata.Request, error) {
	if !Echoes(command) {
		return command, nil
	}
	stored, err := current(ctx)
	if err != nil {
		return userdata.Request{}, err
	}
	scenes := map[string]string{}
	if stored != nil {
		for _, item := range stored.Items {
			scenes[item.ID] = item.SceneID
		}
	}
	edited := editedPlaylist(command)
	playlist := *edited
	playlist.Items = make([]userdata.PlaylistItemInput, 0, len(edited.Items))
	for _, item := range edited.Items {
		if item.SceneID == "" {
			item.SceneID = scenes[item.ID]
		}
		playlist.Items = append(playlist.Items, item)
	}
	if command.Sync == nil {
		command.Playlist = &playlist
		return command, nil
	}
	value, err := json.Marshal(playlist)
	if err != nil {
		return userdata.Request{}, err
	}
	sync := *command.Sync
	sync.Value = value
	command.Sync = &sync
	return command, nil
}

// editedPlaylist is the playlist a playlist write or a playlist sync apply
// replaces, nil when command is neither (or a sync apply deletes it).
func editedPlaylist(command userdata.Request) *userdata.PlaylistInput {
	switch command.Operation {
	case userdata.OpPutPlaylist:
		return command.Playlist
	case userdata.OpSyncApply:
		if command.Sync == nil || command.Sync.Target.Kind != "playlist" || isNull(command.Sync.Value) {
			return nil
		}
		var playlist userdata.PlaylistInput
		if json.Unmarshal(command.Sync.Value, &playlist) != nil {
			return nil
		}
		return &playlist
	}
	return nil
}

func isNull(raw json.RawMessage) bool {
	return len(raw) == 0 || strings.TrimSpace(string(raw)) == "null"
}
