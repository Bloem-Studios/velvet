package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// ScrubberPriorityStore marks the queued scrubber work of scenes a viewer's
// cards show (storage.PrioritizeSceneScrubbers).
type ScrubberPriorityStore interface {
	PrioritizeSceneScrubbers(context.Context, string, []string, time.Time) (int, error)
}

var _ ScrubberPriorityStore = (*storage.Database)(nil)

// Per-principal admission: Web sends at most one batch every few seconds, so
// a sustained 30 a minute leaves room for several open tabs and no more.
const (
	scrubberPriorityBurst        = 30
	scrubberPriorityRefill       = time.Minute
	maxScrubberPriorityPrincipal = 10_000
)

type scrubberPriorityRequest struct {
	SceneIDs []string `json:"sceneIds"`
}

type scrubberPriorityResponse struct {
	Prioritized int `json:"prioritized"`
}

// prioritizeSceneScrubbers asks for the pending scrubbers of up to
// storage.ScrubberPriorityScenesPerRequest scenes of the library to be
// generated ahead of the backlog. It is a hint: it reorders queued work and
// never creates any. Scenes the library does not hold, or whose scrubber has
// no queued work, are left alone without saying which.
func (handler *Handler) prioritizeSceneScrubbers(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireAuthorization(response, request, CommandReadCatalog)
	if !ok {
		return
	}
	if handler.scrubberPriority == nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "scrubber_priority_unavailable",
			"Scrubber priority is unavailable.")
		return
	}
	libraryID := request.PathValue("libraryId")
	if !handler.requireListedLibrary(response, request, libraryID) {
		return
	}
	var input scrubberPriorityRequest
	if err := decodeJSONBody(response, request, &input); err != nil || !validScrubberPriorityScenes(input.SceneIDs) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_scrubber_priority_request",
			"Name between 1 and "+strconv.Itoa(storage.ScrubberPriorityScenesPerRequest)+" scene IDs.")
		return
	}
	allowed, retryAfter := handler.scrubberPriorityLimiter.allow(PrincipalAdmissionKey(principal), time.Now())
	if !allowed {
		response.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
		writeAPIError(response, request, http.StatusTooManyRequests, "scrubber_priority_rate_limited",
			"Too many scrubber priority requests; retry later.")
		return
	}
	for index, id := range input.SceneIDs {
		input.SceneIDs[index] = canonicalPlaybackSelectorUUID(id)
	}
	marked, err := handler.scrubberPriority.PrioritizeSceneScrubbers(request.Context(), libraryID, input.SceneIDs,
		time.Now().UTC())
	if errors.Is(err, storage.ErrScrubberPriorityInvalid) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_scrubber_priority_request",
			"Name between 1 and "+strconv.Itoa(storage.ScrubberPriorityScenesPerRequest)+" scene IDs.")
		return
	}
	if err != nil {
		if request.Context().Err() == nil {
			slog.Warn("scrubber priority could not be recorded", "error", err)
		}
		writeAPIError(response, request, http.StatusServiceUnavailable, "scrubber_priority_unavailable",
			"Scrubber priority could not be recorded.")
		return
	}
	writeJSON(response, http.StatusAccepted, scrubberPriorityResponse{Prioritized: marked})
}

// validScrubberPriorityScenes accepts 1 to the per-request cap of scene IDs,
// each a UUID.
func validScrubberPriorityScenes(ids []string) bool {
	if len(ids) == 0 || len(ids) > storage.ScrubberPriorityScenesPerRequest {
		return false
	}
	for _, id := range ids {
		if !validUUIDText(id) {
			return false
		}
	}
	return true
}

// validUUIDText reports whether id is a UUID in its textual form.
func validUUIDText(id string) bool {
	if len(id) != 36 {
		return false
	}
	for index := 0; index < len(id); index++ {
		character := id[index]
		switch index {
		case 8, 13, 18, 23:
			if character != '-' {
				return false
			}
		default:
			if !(character >= '0' && character <= '9' || character >= 'a' && character <= 'f' ||
				character >= 'A' && character <= 'F') {
				return false
			}
		}
	}
	return true
}
