package httpapi

// Bloem: the play log's admin API (Now Playing, Play History) and the
// account-profile push the web gateway makes after sign-in. The routes join
// the table through one line in routeTable.
//
// Reads use readCatalog access plus an administrator check here, so the
// 5 s Now Playing poll writes no audit row per request; Stop uses
// administer and is audited.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/bloem/activity"
	"github.com/Velvet-Project/velvet-server/internal/playback"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	bloemHistoryMaxLimit = 200
	// bloemDateLayout is a calendar date, read as that day's 00:00 UTC.
	bloemDateLayout = "2006-01-02"
)

func (handler *Handler) bloemRoutes() []route {
	return []route{
		{get, "/api/v1/bloem/admin/activity/live", handler.bloemListLive, readCatalog, versioned},
		{del, "/api/v1/bloem/admin/activity/live/{sessionId}", handler.bloemStopLive, administer, versioned},
		{get, "/api/v1/bloem/admin/activity/history", handler.bloemListHistory, readCatalog, versioned},
		{get, "/api/v1/bloem/admin/activity/accounts", handler.bloemListAccounts, readCatalog, versioned},
		{get, "/api/v1/bloem/admin/activity/insights", handler.bloemActivityInsights, readCatalog, versioned},
		{get, "/api/v1/bloem/admin/activity/accounts/{accountDigest}", handler.bloemActivityPerson, readCatalog,
			versioned},
		{put, "/api/v1/bloem/account-profile", handler.bloemPutAccountProfile, readCatalog, versioned},
		{post, "/api/v1/bloem/admin/libraries/{libraryId}/purge-missing", handler.bloemPurgeMissing, administer,
			versioned},
		{post, "/api/v1/bloem/admin/libraries/{libraryId}/combine-scenes", handler.bloemCombineScenes, administer,
			versioned},
	}
}

type bloemLiveSessionJSON struct {
	SessionID      string    `json:"sessionId"`
	AccountDigest  string    `json:"accountDigest"`
	DisplayName    string    `json:"displayName"`
	Email          string    `json:"email"`
	LibraryID      string    `json:"libraryId"`
	LibraryName    string    `json:"libraryName"`
	SceneID        string    `json:"sceneId"`
	SceneTitle     string    `json:"sceneTitle"`
	Kind           string    `json:"kind"`
	Intent         string    `json:"intent"`
	Executor       string    `json:"executor"`
	ExecutorDevice string    `json:"executorDevice"`
	ClientIP       string    `json:"clientIp"`
	DeviceLabel    string    `json:"deviceLabel"`
	PositionMS     int64     `json:"positionMs"`
	DurationMS     int64     `json:"durationMs"`
	Width          int       `json:"width"`
	Height         int       `json:"height"`
	Bitrate        int64     `json:"bitrate"`
	StartedAt      time.Time `json:"startedAt"`
	LastActivityAt time.Time `json:"lastActivityAt"`
}

type bloemHistoryEntryJSON struct {
	ID                 string     `json:"id"`
	AccountDigest      string     `json:"accountDigest"`
	DisplayName        string     `json:"displayName"`
	Email              string     `json:"email"`
	LibraryID          string     `json:"libraryId"`
	LibraryName        string     `json:"libraryName"`
	SceneID            string     `json:"sceneId"`
	SceneTitle         string     `json:"sceneTitle"`
	Intent             string     `json:"intent"`
	Executor           string     `json:"executor"`
	ExecutorDevice     string     `json:"executorDevice"`
	ClientIP           string     `json:"clientIp"`
	DeviceLabel        string     `json:"deviceLabel"`
	StartedAt          time.Time  `json:"startedAt"`
	LastActivityAt     time.Time  `json:"lastActivityAt"`
	EndedAt            *time.Time `json:"endedAt"`
	WatchedMS          int64      `json:"watchedMs"`
	FurthestPositionMS int64      `json:"furthestPositionMs"`
	DurationMS         int64      `json:"durationMs"`
	Completed          bool       `json:"completed"`
	Width              int        `json:"width"`
	Height             int        `json:"height"`
	Bitrate            int64      `json:"bitrate"`
	SessionCount       int        `json:"sessionCount"`
}

type bloemAccountJSON struct {
	AccountDigest string     `json:"accountDigest"`
	DisplayName   string     `json:"displayName"`
	Email         string     `json:"email"`
	LastPlayedAt  *time.Time `json:"lastPlayedAt"`
}

type bloemAccountProfileJSON struct {
	DisplayName       string `json:"displayName"`
	Email             string `json:"email"`
	PreferredUsername string `json:"preferredUsername"`
}

// bloemActivityAdmin authorizes an admin read: central authorization
// already admitted readCatalog, so this refuses anyone not administrative.
// It also answers 503 when the play log is not configured.
func (handler *Handler) bloemActivityAdmin(response http.ResponseWriter, request *http.Request) (BloemActivity, bool) {
	response.Header().Set("Cache-Control", "no-store")
	principal, ok := handler.requireAuthorization(response, request, CommandReadCatalog)
	if !ok {
		return nil, false
	}
	if !isAdministrativePrincipal(principal) {
		writeAuthorizationError(response, request, ErrForbidden)
		return nil, false
	}
	return bloemActivityOr503(response, request)
}

func bloemActivityOr503(response http.ResponseWriter, request *http.Request) (BloemActivity, bool) {
	store := CurrentBloemActivity()
	if store == nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable",
			"The play log is not available on this server.")
		return nil, false
	}
	return store, true
}

func (handler *Handler) bloemListLive(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.bloemActivityAdmin(response, request)
	if !ok {
		return
	}
	sessions, err := store.ListLive(request.Context())
	if err != nil {
		bloemInternalError(response, request, "list live", err)
		return
	}
	writeJSON(response, http.StatusOK, struct {
		Items []bloemLiveSessionJSON `json:"items"`
	}{bloemLiveSessionsBody(sessions)})
}

// bloemLiveSessionsBody is sessions as JSON, an empty array when none.
func bloemLiveSessionsBody(sessions []activity.LiveSession) []bloemLiveSessionJSON {
	items := make([]bloemLiveSessionJSON, 0, len(sessions))
	for _, session := range sessions {
		items = append(items, bloemLiveSessionJSON{SessionID: session.SessionID,
			AccountDigest: session.AccountDigest, DisplayName: session.DisplayName, Email: session.Email,
			LibraryID: session.LibraryID, LibraryName: session.LibraryName, SceneID: session.SceneID,
			SceneTitle: session.SceneTitle, Kind: session.Kind, Intent: session.Intent, Executor: session.Executor,
			ExecutorDevice: session.ExecutorDevice, ClientIP: session.ClientIP, DeviceLabel: session.DeviceLabel,
			PositionMS: session.PositionMS, DurationMS: session.DurationMS, Width: session.Width,
			Height: session.Height, Bitrate: session.Bitrate, StartedAt: session.StartedAt.UTC(),
			LastActivityAt: session.LastActivityAt.UTC()})
	}
	return items
}

// bloemStopLive stops a session for its viewer through upstream's own
// revoke (any owner), cancels its delivery and closes its viewing. The
// viewer may restart playback.
func (handler *Handler) bloemStopLive(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	if _, ok := handler.requireAuthorization(response, request, CommandAdmin); !ok {
		return
	}
	if _, ok := bloemActivityOr503(response, request); !ok {
		return
	}
	sessionID := request.PathValue("sessionId")
	err := handler.playbackSessions.RevokePlaybackSession(request.Context(), sessionID, "", true)
	if errors.Is(err, storage.ErrPlaybackSessionNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "playback_not_found", "The playback session was not found.")
		return
	}
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
			"The playback session could not be revoked.")
		return
	}
	handler.playbackCancellation.Cancel(sessionID)
	handler.bloemSessionRevoked(request, sessionID)
	response.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) bloemListHistory(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.bloemActivityAdmin(response, request)
	if !ok {
		return
	}
	filter, message := bloemHistoryFilter(request.URL.Query())
	if message != "" {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", message)
		return
	}
	page, err := store.ListHistory(request.Context(), filter)
	if errors.Is(err, activity.ErrInvalidCursor) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The cursor is not valid.")
		return
	}
	if err != nil {
		bloemInternalError(response, request, "list history", err)
		return
	}
	var nextCursor *string
	if page.NextCursor != "" {
		nextCursor = &page.NextCursor
	}
	writeJSON(response, http.StatusOK, struct {
		Items      []bloemHistoryEntryJSON `json:"items"`
		NextCursor *string                 `json:"nextCursor"`
	}{bloemHistoryEntriesBody(page.Items), nextCursor})
}

// bloemHistoryEntriesBody is entries as JSON, an empty array when none.
func bloemHistoryEntriesBody(entries []activity.HistoryEntry) []bloemHistoryEntryJSON {
	items := make([]bloemHistoryEntryJSON, 0, len(entries))
	for _, entry := range entries {
		item := bloemHistoryEntryJSON{ID: entry.ID, AccountDigest: entry.AccountDigest,
			DisplayName: entry.DisplayName, Email: entry.Email, LibraryID: entry.LibraryID,
			LibraryName: entry.LibraryName, SceneID: entry.SceneID, SceneTitle: entry.SceneTitle,
			Intent: entry.Intent, Executor: entry.Executor, ExecutorDevice: entry.ExecutorDevice,
			ClientIP: entry.ClientIP, DeviceLabel: entry.DeviceLabel, StartedAt: entry.StartedAt.UTC(),
			LastActivityAt: entry.LastActivityAt.UTC(), WatchedMS: entry.WatchedMS,
			FurthestPositionMS: entry.FurthestPositionMS, DurationMS: entry.DurationMS, Completed: entry.Completed,
			Width: entry.Width, Height: entry.Height, Bitrate: entry.Bitrate, SessionCount: entry.SessionCount}
		if entry.EndedAt != nil {
			ended := entry.EndedAt.UTC()
			item.EndedAt = &ended
		}
		items = append(items, item)
	}
	return items
}

// bloemHistoryFilter reads History's query parameters. An empty parameter
// is no parameter; one given twice is refused. It returns a message for
// the first invalid parameter.
func bloemHistoryFilter(query url.Values) (activity.HistoryFilter, string) {
	var filter activity.HistoryFilter
	for name, values := range query {
		if len(values) > 1 {
			return filter, "The parameter " + name + " is given more than once."
		}
	}
	filter.AccountDigest = query.Get("accountDigest")
	filter.LibraryID = query.Get("libraryId")
	filter.SceneID = query.Get("sceneId")
	filter.Query = query.Get("q")
	filter.Cursor = query.Get("cursor")
	switch intent := query.Get("intent"); intent {
	case "", string(playback.IntentDirect), string(playback.IntentRemux), string(playback.IntentTranscode):
		filter.Intent = intent
	default:
		return filter, "intent must be direct, remux or transcode."
	}
	switch completed := query.Get("completed"); completed {
	case "":
	case "true", "false":
		value := completed == "true"
		filter.Completed = &value
	default:
		return filter, "completed must be true or false."
	}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > bloemHistoryMaxLimit {
			return filter, "limit must be a whole number from 1 to 200."
		}
		filter.Limit = limit
	}
	for _, bound := range []struct {
		name   string
		target **time.Time
	}{{"from", &filter.From}, {"to", &filter.To}} {
		if raw := query.Get(bound.name); raw != "" {
			at, ok := bloemParseInstant(raw)
			if !ok {
				return filter, bound.name + " must be an RFC 3339 timestamp or a YYYY-MM-DD date."
			}
			*bound.target = &at
		}
	}
	if filter.From != nil && filter.To != nil && !filter.To.After(*filter.From) {
		return filter, "to must be after from."
	}
	return filter, ""
}

// bloemParseInstant reads an RFC 3339 timestamp (with its offset) or a
// calendar date YYYY-MM-DD (that day's 00:00 UTC), in UTC.
func bloemParseInstant(raw string) (time.Time, bool) {
	if at, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return at.UTC(), true
	}
	if at, err := time.Parse(bloemDateLayout, raw); err == nil {
		return at.UTC(), true
	}
	return time.Time{}, false
}

func (handler *Handler) bloemListAccounts(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.bloemActivityAdmin(response, request)
	if !ok {
		return
	}
	accounts, err := store.ListAccounts(request.Context())
	if err != nil {
		bloemInternalError(response, request, "list accounts", err)
		return
	}
	items := make([]bloemAccountJSON, 0, len(accounts))
	for _, account := range accounts {
		item := bloemAccountJSON{AccountDigest: account.AccountDigest, DisplayName: account.DisplayName,
			Email: account.Email}
		if account.LastPlayedAt != nil {
			played := account.LastPlayedAt.UTC()
			item.LastPlayedAt = &played
		}
		items = append(items, item)
	}
	writeJSON(response, http.StatusOK, struct {
		Items []bloemAccountJSON `json:"items"`
	}{items})
}

// bloemPutAccountProfile stores the signed-in user's own display name,
// email and preferred username against their account digest. Only an OIDC
// user session may: a device token or media player has no profile to push.
func (handler *Handler) bloemPutAccountProfile(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	principal, ok := handler.requireAuthorization(response, request, CommandReadCatalog)
	if !ok {
		return
	}
	if principal.Kind != PrincipalOIDCUser {
		writeAuthorizationError(response, request, ErrForbidden)
		return
	}
	store, ok := bloemActivityOr503(response, request)
	if !ok {
		return
	}
	var body bloemAccountProfileJSON
	if err := decodeJSONBody(response, request, &body); err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"The body must be one object with displayName, email and preferredUsername strings.")
		return
	}
	if err := store.UpsertProfile(request.Context(), activity.Profile{AccountDigest: PrincipalIdentityDigest(principal),
		DisplayName: body.DisplayName, Email: body.Email, PreferredUsername: body.PreferredUsername}); err != nil {
		bloemInternalError(response, request, "upsert profile", err)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

// bloemInternalError answers 500 and logs the operation and error only (the
// store's errors carry no names, emails or addresses).
func bloemInternalError(response http.ResponseWriter, request *http.Request, operation string, err error) {
	if !errors.Is(err, context.Canceled) {
		slog.Error("bloem play log request failed", "operation", operation, "error", err)
	}
	writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
		"The play log could not be read or written.")
}
