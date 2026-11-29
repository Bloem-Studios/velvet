package storage

import (
	"encoding/json"
	"strings"
)

// Admission fragments are the one rule for an interactive Generated Asset.
// Enqueue, supersede, and the worker list all match these strings.
const (
	interactiveRequestFragment  = `"interactive":true`
	recipeVersionFragment       = `"recipeVersion":`
	emptyRecipeVersionFragment  = `"recipeVersion":""`
	generatedAssetThumbnailType = "thumbnail"
	// Literal predicates let PostgreSQL use the matching partial
	// indexes even when the other query parameters have a cached plan.
	interactiveAssetJobSQL        = `request_json LIKE '%"interactive":true%'`
	legacyInteractiveThumbnailSQL = `asset_type = 'thumbnail' AND
		(parameters_json NOT LIKE '%"recipeVersion":%' OR parameters_json LIKE '%"recipeVersion":""%')`
	providerPortraitAssetSQL = `asset_type = 'thumbnail' AND parameters_json LIKE '%"recipeVersion":"provider-portrait-v1"%'`
)

const (
	AdmissionLaneInteractive = "interactive"
	AdmissionLaneFingerprint = "fingerprint"
	AdmissionLaneBackground  = "background"
)

// AdmissionLane classifies a Generated Asset job the same way the worker
// list does. A thumbnail with no recipe is interactive even when the request
// never said so. A fingerprint stays on its own lane unless the request is
// interactive.
// JobRequestInteractive is the interactive bit stored on an OperationalJob.
// Admission and promotion both read it, so a queued job cannot be interactive
// on one path and background on the other.
func JobRequestInteractive(requestJSON string) bool {
	return strings.Contains(requestJSON, interactiveRequestFragment)
}

// sceneOpenRequestFragment marks a generated asset job a person's playback
// asked for: interactive, so it runs ahead of background work in
// its own lane, but it waits for resource admission as background work does
// (not for the background pause).
const sceneOpenRequestFragment = `"sceneOpen":true`
const sceneOpenAssetJobSQL = `request_json LIKE '%` + sceneOpenRequestFragment + `%' AND NOT ` + previewOnViewJobSQL

// JobRequestSceneOpen reports whether a generated asset job was asked for by
// a scene's playback.
func JobRequestSceneOpen(requestJSON string) bool {
	return strings.Contains(requestJSON, sceneOpenRequestFragment) && !JobRequestViewedPreview(requestJSON)
}

// requestPriority orders who asked for a generated asset job: the background
// walk, a card view, a person's playback (scene open), or an explicit request. A
// queued job is promoted only to a higher rank, so a repeated scene open never
// touches the job a person asked for, and a person's request replaces a scene
// open's. A scene-open request also names the account whose
// playback asked, so its bound counts in storage.
type requestPriority struct {
	rank                   priorityRank
	account                string
	playbackPreviewRefresh bool
	// keepsBackground is an interactive first request for one more asset
	// of a file that leaves the file's queued background assets of its type
	// queued (a clip thumbnail). Only requestGeneratedAsset
	// reads it, and it is not kept in the job's request: making an asset
	// again never supersedes other assets' work, so it has no use there.
	keepsBackground bool
}

type priorityRank int8

const rankPreviewRefresh priorityRank = -1

const (
	rankBackground priorityRank = iota
	rankViewedPreview
	rankSceneOpen
	rankInteractive
)

var (
	priorityPreviewRefresh = requestPriority{rank: rankPreviewRefresh}
	priorityViewedPreview  = requestPriority{rank: rankViewedPreview}
	priorityBackground     = requestPriority{rank: rankBackground}
	priorityInteractive    = requestPriority{rank: rankInteractive}
	// priorityInteractiveBeside is a first request at priorityInteractive
	// keeping the file's queued background assets of its type.
	priorityInteractiveBeside = requestPriority{rank: rankInteractive, keepsBackground: true}
)

// sceneOpenPriority is the priority of account's playback.
func sceneOpenPriority(account string) requestPriority {
	return requestPriority{rank: rankSceneOpen, account: account}
}

// priorityOf is the priority of a request that is interactive or not.
func priorityOf(interactive bool) requestPriority {
	if interactive {
		return priorityInteractive
	}
	return priorityBackground
}

// interactive reports whether the priority runs ahead of background work.
func (priority requestPriority) interactive() bool { return priority.rank >= rankViewedPreview }

func (priority requestPriority) isPreviewReplacement() bool {
	return priority.playbackPreviewRefresh || priority.rank == rankViewedPreview || priority.rank == rankPreviewRefresh
}

// requestPriorityOf is the rank a stored job request was made at.
func requestPriorityOf(requestJSON string) priorityRank {
	switch {
	case JobRequestViewedPreview(requestJSON):
		return rankViewedPreview
	case JobRequestSceneOpen(requestJSON):
		return rankSceneOpen
	case JobRequestInteractive(requestJSON):
		return rankInteractive
	case JobRequestPreviewRefresh(requestJSON):
		return rankPreviewRefresh
	}
	return rankBackground
}

// queueReason is the queued event's reason for a promoted job.
func (priority requestPriority) queueReason() string {
	switch priority.rank {
	case rankSceneOpen:
		return `{"lane":"interactive","reason":"scene_open"}`
	case rankViewedPreview:
		return `{"lane":"interactive","reason":"preview_on_view"}`
	}
	return `{"lane":"interactive","reason":"user_requested"}`
}

// request is the job request of assetID at this priority.
func (priority requestPriority) request(assetID string, phashBackfill bool) generatedAssetRequest {
	request := generatedAssetRequest{AssetID: assetID, Interactive: priority.interactive(),
		SceneOpen: priority.rank == rankSceneOpen, PreviewRefresh: priority.rank == rankPreviewRefresh,
		PreviewOnView: priority.rank == rankViewedPreview, PlaybackPreviewRefresh: priority.playbackPreviewRefresh,
		PHashBackfill: phashBackfill && !priority.interactive()}
	if request.SceneOpen {
		request.SceneOpenAccount = priority.account
	}
	return request
}

// sceneOpenAccountFragment matches a request whose scene open account's was.
func sceneOpenAccountFragment(account string) string {
	encoded, _ := json.Marshal(account)
	return `"sceneOpenAccount":` + string(encoded)
}

// JobRequestSceneOpenAccount is the account whose playback asked for a
// scene-open job, "" for any other job.
func JobRequestSceneOpenAccount(requestJSON string) string {
	var request generatedAssetRequest
	if !JobRequestSceneOpen(requestJSON) || json.Unmarshal([]byte(requestJSON), &request) != nil {
		return ""
	}
	return request.SceneOpenAccount
}

// phashBackfillRequestFragment marks a background fingerprint job that
// recomputes a blob's stored pHash under the preferred recipe. Such jobs run
// in their own lane, below every other kind of background work.
const phashBackfillRequestFragment = `"phashBackfill":true`

// JobRequestPHashBackfill reports whether a generated asset job is a pHash
// backfill.
func JobRequestPHashBackfill(requestJSON string) bool {
	return strings.Contains(requestJSON, phashBackfillRequestFragment)
}

// JobRequestPreviewRefresh reports whether recovery queued a preview replacement.
func JobRequestPreviewRefresh(requestJSON string) bool {
	return strings.Contains(requestJSON, previewRefreshRequestFragment)
}

func AdmissionLane(assetType, requestJSON, parameters string) string {
	if JobRequestInteractive(requestJSON) || thumbnailWithoutRecipe(assetType, parameters) {
		return AdmissionLaneInteractive
	}
	if assetType == string(SeekAssetFingerprint) {
		return AdmissionLaneFingerprint
	}
	return AdmissionLaneBackground
}

func thumbnailWithoutRecipe(assetType, parameters string) bool {
	if assetType != generatedAssetThumbnailType {
		return false
	}
	return !strings.Contains(parameters, recipeVersionFragment) || strings.Contains(parameters, emptyRecipeVersionFragment)
}

func likeFragment(fragment string) string {
	return "%" + fragment + "%"
}
