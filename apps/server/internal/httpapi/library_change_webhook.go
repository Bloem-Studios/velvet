package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/scanner"
)

// Library-change events. A sender reports what changed; Core rescans the paths.
const (
	libraryChangeAdded    = "added"
	libraryChangeUpgraded = "upgraded"
	libraryChangeRenamed  = "renamed"
	libraryChangeDeleted  = "deleted"
	libraryChangeChanged  = "changed"
	libraryChangeTest     = "test"
)

const (
	maxLibraryChangePaths = 100
	maxLibraryChangeKey   = 96
)

// libraryChangeRequest is the provider-neutral webhook body.
type libraryChangeRequest struct {
	Event          string   `json:"event"`
	Paths          []string `json:"paths"`
	IdempotencyKey string   `json:"idempotencyKey"`
}

type libraryChangeResponse struct {
	Accepted     bool          `json:"accepted"`
	Event        string        `json:"event"`
	Jobs         []jobResponse `json:"jobs"`
	SkippedPaths int           `json:"skippedPaths"`
}

// libraryChange is one decoded delivery, whatever its format.
type libraryChange struct {
	event string
	// keyEvent is the event as hashed into derived idempotency keys.
	keyEvent string
	paths    []string
	key      string
}

// arrFile is a file entry in an *arr webhook body.
type arrFile struct {
	Path string `json:"path"`
}

// arrWebhookPayload is the subset of the *arr (Radarr/Sonarr family) webhook body Core reads.
type arrWebhookPayload struct {
	EventType           string    `json:"eventType"`
	IsUpgrade           bool      `json:"isUpgrade"`
	Path                string    `json:"path"`
	MovieFile           arrFile   `json:"movieFile"`
	EpisodeFile         arrFile   `json:"episodeFile"`
	EpisodeFiles        []arrFile `json:"episodeFiles"`
	RenamedMovieFiles   []arrFile `json:"renamedMovieFiles"`
	RenamedEpisodeFiles []arrFile `json:"renamedEpisodeFiles"`
	Movie               struct {
		Path       string `json:"path"`
		FolderPath string `json:"folderPath"`
	} `json:"movie"`
	Series struct {
		Path string `json:"path"`
	} `json:"series"`
}

var errInvalidLibraryChange = errors.New("invalid library change webhook")

func (handler *Handler) receiveLibraryChangeWebhook(response http.ResponseWriter, request *http.Request) {
	handler.handleLibraryChange(response, request, request.URL.Query().Get("format"), false)
}

// receiveDeprecatedArrWebhook serves the deprecated single-path *arr route.
func (handler *Handler) receiveDeprecatedArrWebhook(response http.ResponseWriter, request *http.Request) {
	handler.handleLibraryChange(response, request, "arr", true)
}

// handleLibraryChange queues a selective path scan per changed path. legacy
// keeps the deprecated route's single-job response.
func (handler *Handler) handleLibraryChange(response http.ResponseWriter, request *http.Request, format string, legacy bool) {
	change, err := decodeLibraryChange(response, request, format)
	if err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_webhook", "The webhook is not valid.")
		return
	}
	// A test delivery checks the connection and scans nothing.
	if change.event == libraryChangeTest && (!legacy || len(change.paths) == 0) {
		if legacy {
			writeJSON(response, http.StatusOK, map[string]any{"accepted": true, "eventType": "Test"})
			return
		}
		writeJSON(response, http.StatusOK, libraryChangeResponse{Accepted: true, Event: change.event, Jobs: []jobResponse{}})
		return
	}
	if len(change.paths) == 0 {
		writeAPIError(response, request, http.StatusBadRequest, "missing_webhook_path", "The webhook does not include a media path.")
		return
	}
	if legacy {
		change.paths = change.paths[:1]
	}
	result := libraryChangeResponse{Accepted: true, Event: change.event, Jobs: []jobResponse{}}
	anyCreated := false
	for index, path := range change.paths {
		job, created, err := handler.jobs.StartPathScan(request.Context(), request.PathValue("libraryId"),
			jobservice.StartPathScanParams{Path: path, EventType: change.keyEvent, DeliveryID: pathDeliveryKey(change.key, index)})
		if err != nil {
			// A deleted file is gone; the next full scan marks it missing.
			if !legacy && change.event == libraryChangeDeleted && errors.Is(err, scanner.ErrPathUnavailable) {
				result.SkippedPaths++
				continue
			}
			if errors.Is(err, scanner.ErrPathOutsideSources) || errors.Is(err, scanner.ErrPathUnavailable) {
				writeAPIError(response, request, http.StatusUnprocessableEntity, "invalid_webhook_path",
					"The webhook path is unavailable or outside this library's enabled sources.")
				return
			}
			handler.writeJobError(response, request, err)
			return
		}
		if legacy {
			status := http.StatusOK
			if created {
				status = http.StatusAccepted
			}
			writeJSON(response, status, toJobResponse(job))
			return
		}
		anyCreated = anyCreated || created
		result.Jobs = append(result.Jobs, toJobResponse(job))
	}
	status := http.StatusOK
	if anyCreated {
		status = http.StatusAccepted
	}
	writeJSON(response, status, result)
}

// pathDeliveryKey gives each path of a keyed delivery its own key; the first
// path keeps the sender's key unchanged. A key too long for "#<index>" is
// hashed instead, so the job key never falls back to file identity.
func pathDeliveryKey(key string, index int) string {
	if key == "" || index == 0 {
		return key
	}
	if keyed := fmt.Sprintf("%s#%d", key, index); len(keyed) <= maxPathDeliveryKey {
		return keyed
	}
	digest := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d", key, index))
	return "path#" + hex.EncodeToString(digest[:])
}

// maxPathDeliveryKey is the longest delivery key the job service keeps as is.
const maxPathDeliveryKey = 96

func decodeLibraryChange(response http.ResponseWriter, request *http.Request, format string) (libraryChange, error) {
	request.Body = http.MaxBytesReader(response, request.Body, maxJSONBodyBytes)
	decoder := json.NewDecoder(request.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil || len(raw) == 0 {
		return libraryChange{}, errInvalidLibraryChange
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return libraryChange{}, errInvalidLibraryChange
	}
	deliveryID := strings.TrimSpace(request.Header.Get("X-Webhook-ID"))
	var change libraryChange
	var err error
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "":
		change, err = decodeGenericLibraryChange(raw)
	case "arr":
		change, err = decodeArrLibraryChange(raw)
	default:
		return libraryChange{}, errInvalidLibraryChange
	}
	if err != nil {
		return libraryChange{}, err
	}
	if change.key == "" {
		change.key = deliveryID
	}
	if len(change.paths) > maxLibraryChangePaths {
		return libraryChange{}, errInvalidLibraryChange
	}
	return change, nil
}

func decodeGenericLibraryChange(raw json.RawMessage) (libraryChange, error) {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var body libraryChangeRequest
	if err := decoder.Decode(&body); err != nil {
		return libraryChange{}, errInvalidLibraryChange
	}
	event := strings.ToLower(strings.TrimSpace(body.Event))
	switch event {
	case libraryChangeAdded, libraryChangeUpgraded, libraryChangeRenamed, libraryChangeDeleted,
		libraryChangeChanged, libraryChangeTest:
	default:
		return libraryChange{}, errInvalidLibraryChange
	}
	key := strings.TrimSpace(body.IdempotencyKey)
	if len(key) > maxLibraryChangeKey {
		return libraryChange{}, errInvalidLibraryChange
	}
	paths := make([]string, 0, len(body.Paths))
	for _, path := range body.Paths {
		if strings.TrimSpace(path) == "" {
			return libraryChange{}, errInvalidLibraryChange
		}
		paths = append(paths, path)
	}
	return libraryChange{event: event, keyEvent: event, paths: uniquePaths(paths), key: key}, nil
}

// decodeArrLibraryChange adapts an *arr webhook body: file paths first,
// then the item folder when the event names no file.
func decodeArrLibraryChange(raw json.RawMessage) (libraryChange, error) {
	var payload arrWebhookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return libraryChange{}, errInvalidLibraryChange
	}
	paths := []string{payload.Path, payload.MovieFile.Path, payload.EpisodeFile.Path}
	for _, group := range [][]arrFile{payload.EpisodeFiles, payload.RenamedMovieFiles, payload.RenamedEpisodeFiles} {
		for _, file := range group {
			paths = append(paths, file.Path)
		}
	}
	paths = uniquePaths(paths)
	if len(paths) == 0 {
		paths = uniquePaths([]string{payload.Movie.Path, payload.Movie.FolderPath, payload.Series.Path})
	}
	return libraryChange{event: arrEvent(payload.EventType, payload.IsUpgrade), keyEvent: payload.EventType, paths: paths}, nil
}

// arrEvent maps an *arr eventType to a library-change event.
func arrEvent(eventType string, upgrade bool) string {
	event := strings.ToLower(strings.TrimSpace(eventType))
	switch {
	case event == "test":
		return libraryChangeTest
	case event == "download" && upgrade:
		return libraryChangeUpgraded
	case event == "download":
		return libraryChangeAdded
	case event == "rename":
		return libraryChangeRenamed
	case strings.HasSuffix(event, "delete"):
		return libraryChangeDeleted
	default:
		return libraryChangeChanged
	}
}

// uniquePaths trims paths and drops blanks and repeats, keeping order.
func uniquePaths(paths []string) []string {
	result := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path != "" && !seen[path] {
			seen[path] = true
			result = append(result, path)
		}
	}
	return result
}
