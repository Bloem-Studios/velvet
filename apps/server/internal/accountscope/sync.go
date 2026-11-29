package accountscope

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Account sync carries one resource per call, named by its target.
// Four targets name catalog items and follow the same rules as the
// collections they mirror; settings name none and are never filtered.
//
//	resume, scene_favorite   a scene in a library: in scope when the library is
//	                         listable and the scene belongs to it.
//	history                  a scene: in scope when it is in a listable library.
//	entity_favorite          a performer, studio or tag, likewise.
//	playlist                 the entries inside the value, each a scene.
//
// A read or conflict value for a playlist answers each out-of-scope entry as
// the same Unavailable Entry a playlist read does. The other targets hold one
// record, so an out-of-scope record is answered as the Unavailable Entry
// itself: the id the caller named, unavailable true and the record's own
// timestamp, nothing else. A null
// value (nothing stored) is answered as is.

// NamesCatalogItems reports whether command is a sync read or apply whose
// target names catalog items, so a caller resolves the scope only then.
func NamesCatalogItems(command userdata.Request) bool {
	if command.Sync == nil || (command.Operation != userdata.OpSyncGet && command.Operation != userdata.OpSyncApply) {
		return false
	}
	return command.Sync.Target.Kind != "setting"
}

// SyncAnswer filters the value of a sync read or conflict to the scope.
// Applied receipts carry no value and pass through. A lookup failure fails
// the answer rather than returning the value unfiltered.
func (scope Scope) SyncAnswer(ctx context.Context, target userdata.SyncTarget, result userdata.Result) (userdata.Result, error) {
	if result.Sync == nil || isNull(result.Sync.Value) {
		return result, nil
	}
	value, err := scope.syncValue(ctx, target, result.Sync.Value)
	if err != nil {
		return userdata.Result{}, err
	}
	sync := *result.Sync
	sync.Value = value
	result.Sync = &sync
	return result, nil
}

func (scope Scope) syncValue(ctx context.Context, target userdata.SyncTarget, raw json.RawMessage) (json.RawMessage, error) {
	switch target.Kind {
	case "resume", "scene_favorite":
		inScope, err := scope.sceneInLibrary(ctx, target.LibraryID, target.ID)
		if err != nil || inScope {
			return raw, err
		}
	case "history":
		inScope, err := scope.scenes(ctx, []string{target.ID})
		if err != nil || inScope(target.ID) {
			return raw, err
		}
	case "entity_favorite":
		inScope, err := scope.entities(ctx, []string{target.ID})
		if err != nil || inScope(target.ID) {
			return raw, err
		}
	case "playlist":
		var playlist userdata.Playlist
		if err := json.Unmarshal(raw, &playlist); err != nil {
			return nil, err
		}
		filtered, err := scope.playlist(ctx, userdata.Result{Playlist: &playlist})
		if err != nil {
			return nil, err
		}
		return json.Marshal(filtered.Playlist)
	default:
		return raw, nil
	}
	return unavailableRecord(target, raw)
}

// unavailableRecord answers a single out-of-scope record as its id, unavailable
// true and the one timestamp the stored record carries for the target.
// A timestamp the record lacks is omitted; nothing else is copied.
func unavailableRecord(target userdata.SyncTarget, raw json.RawMessage) (json.RawMessage, error) {
	var stored struct {
		UpdatedAt *time.Time `json:"updatedAt"`
		CreatedAt *time.Time `json:"createdAt"`
		ViewedAt  *time.Time `json:"viewedAt"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, err
	}
	record := userdata.UnavailableRecord{ID: target.ID, Unavailable: true}
	switch target.Kind {
	case "resume":
		record.UpdatedAt = stored.UpdatedAt
	case "scene_favorite", "entity_favorite":
		record.CreatedAt = stored.CreatedAt
	case "history":
		record.ViewedAt = stored.ViewedAt
	}
	return json.Marshal(record)
}

// syncChange refuses a sync apply that newly names an out-of-scope item, with
// the answer a missing item gets. A deletion (null value), an unfavorite and
// a playlist entry already stored and sent back unchanged are accepted: they
// name only the caller's own record.
func (scope Scope) syncChange(ctx context.Context, command userdata.Request, current CurrentPlaylist) error {
	sync := command.Sync
	if sync == nil || isNull(sync.Value) {
		return nil
	}
	target := sync.Target
	switch target.Kind {
	case "resume":
		return scope.requireSceneInLibrary(ctx, target.LibraryID, target.ID)
	case "scene_favorite":
		var value struct {
			Favorite bool `json:"favorite"`
		}
		if json.Unmarshal(sync.Value, &value) != nil || !value.Favorite {
			return nil
		}
		return scope.requireSceneInLibrary(ctx, target.LibraryID, target.ID)
	case "history":
		return scope.requireScenes(ctx, []string{target.ID})
	case "entity_favorite":
		inScope, err := scope.entities(ctx, []string{target.ID})
		if err != nil {
			return err
		}
		if !inScope(target.ID) {
			return storage.ErrCatalogEntityNotFound
		}
	case "playlist":
		playlist := editedPlaylist(command)
		if playlist == nil {
			return nil
		}
		return scope.playlistChange(ctx, userdata.Request{Operation: userdata.OpPutPlaylist, Playlist: playlist}, current)
	}
	return nil
}

// sceneInLibrary reports whether libraryID is listable and holds the scene.
func (scope Scope) sceneInLibrary(ctx context.Context, libraryID, sceneID string) (bool, error) {
	owners, err := scope.libraryOf(ctx, []string{sceneID}, scope.lookups.SceneLibraries)
	if err != nil {
		return false, err
	}
	return scope.Contains(libraryID) && owners[sceneID] == libraryID, nil
}

// requireSceneInLibrary refuses a library the caller cannot list as a missing
// library, and a scene that is not in it as a missing scene.
func (scope Scope) requireSceneInLibrary(ctx context.Context, libraryID, sceneID string) error {
	if !scope.Contains(libraryID) {
		return storage.ErrLibraryNotFound
	}
	inScope, err := scope.sceneInLibrary(ctx, libraryID, sceneID)
	if err != nil {
		return err
	}
	if !inScope {
		return storage.ErrSceneNotFound
	}
	return nil
}
