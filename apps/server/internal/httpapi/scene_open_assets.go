package httpapi

import (
	"net/http"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
)

// SceneOpenAssetRequester asks for the presentation assets of the rendition
// a person started playing. The jobs service implements it; it
// never blocks.
type SceneOpenAssetRequester interface {
	RequestSceneOpenAssets(string, jobservice.SceneOpenAssetRequest) bool
}

// requestSceneOpenAssets asks for the played rendition's preview, scrubber
// frames and timing when the request is a person's
// playback (sceneOpenAccount). Only real playback calls it: a player's
// "started" activity, and an external player's launch. Scene reads, lists,
// cards (whose dwell warms a playback session) and the hub never do. The
// request never waits on it and never fails because of it.
func (handler *Handler) requestSceneOpenAssets(request *http.Request, open jobservice.SceneOpenAssetRequest) {
	requester, ok := handler.jobs.(SceneOpenAssetRequester)
	if !ok || requester == nil || open.RenditionID == "" || open.BlobID == "" || open.LibraryID == "" {
		return
	}
	if account, person := sceneOpenAccount(request); person {
		requester.RequestSceneOpenAssets(account, open)
	}
}
