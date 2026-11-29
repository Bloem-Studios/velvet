package userdata_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// A client may send a playlist entry back by its id alone, but the
// provider only ever receives entries that name their scene.
func TestValidSyncRequestAllowsIDOnlyPlaylistEntries(t *testing.T) {
	command := func(items string) *userdata.SyncCommand {
		return &userdata.SyncCommand{Target: userdata.SyncTarget{Kind: "playlist", ID: "p1"}, OperationID: "operation-1",
			ExpectedRevision: "v1:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 64),
			Value:            json.RawMessage(`{"name":"n","items":` + items + `}`)}
	}
	idOnly := command(`[{"id":"a","sceneId":"s1"},{"id":"b"}]`)
	if !userdata.ValidSyncRequest(idOnly, true) {
		t.Fatal("a client request may echo an entry by its id")
	}
	if userdata.ValidSyncCommand(idOnly, true) {
		t.Fatal("the provider never receives an entry without its scene")
	}
	if userdata.ValidSyncRequest(command(`[{"id":"a"},{"id":"a"}]`), true) {
		t.Fatal("entry ids stay unique")
	}
	if userdata.ValidSyncRequest(command(`[{"id":"bad id"}]`), true) {
		t.Fatal("entry ids stay bounded")
	}
}
