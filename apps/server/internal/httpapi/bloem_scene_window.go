package httpapi

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Bloem: windowed scene pages. A virtual grid (the web app's scene, movie and
// filmography grids) knows the list's total and asks for whichever stretch is
// on screen: `offset` skips that many scenes of the ordering, instead of a
// cursor walking page after page. `snapshot` keeps the scenes created at or
// before that time, so a window's pages and total do not shift while a scan
// adds scenes; the first windowed page without one gets the server's time,
// returned as `snapshot` for the later pages.

// bloemSceneWindow reads `offset` and `snapshot` into params. It reports
// whether the request is windowed and the snapshot to return, or ok=false when
// either is not valid (a negative or too large offset, an offset with a
// cursor, or a snapshot that is not an RFC 3339 time).
func bloemSceneWindow(values url.Values, params *storage.ListScenesPageParams, now time.Time) (windowed bool, snapshot time.Time, ok bool) {
	// Bloem scene search (storage/bloem_scene_search.go): every word in the title or a
	// performer, studio or tag name; sort=relevance ranks it and pages by offset only.
	if search := strings.TrimSpace(values.Get("search")); search != "" {
		if len(search) > 500 || len(params.SceneIDs) > 0 {
			return false, time.Time{}, false
		}
		params.Search = search
	}
	if params.Sort == storage.SceneSortRelevance && (params.Search == "" || strings.TrimSpace(values.Get("cursor")) != "") {
		return false, time.Time{}, false
	}
	rawOffset, rawSnapshot := strings.TrimSpace(values.Get("offset")), strings.TrimSpace(values.Get("snapshot"))
	if rawOffset == "" && rawSnapshot == "" {
		return false, time.Time{}, true
	}
	if len(params.SceneIDs) > 0 || strings.TrimSpace(values.Get("cursor")) != "" {
		return false, time.Time{}, false
	}
	if rawOffset != "" {
		offset, err := strconv.Atoi(rawOffset)
		if err != nil || offset < 0 || offset > storage.MaxScenePageOffset {
			return false, time.Time{}, false
		}
		params.Offset = offset
	}
	snapshot = now.UTC()
	if rawSnapshot != "" {
		parsed, err := time.Parse(time.RFC3339Nano, rawSnapshot)
		if err != nil {
			return false, time.Time{}, false
		}
		snapshot = parsed.UTC()
	}
	params.CreatedBefore = &snapshot
	return true, snapshot, true
}
