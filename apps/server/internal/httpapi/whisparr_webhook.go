package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/scanner"
)

type whisparrWebhookPayload struct {
	EventType string `json:"eventType"`
	Path      string `json:"path"`
	MovieFile struct {
		Path string `json:"path"`
	} `json:"movieFile"`
	Movie struct {
		FolderPath string `json:"folderPath"`
		Path       string `json:"path"`
	} `json:"movie"`
}

func (handler *Handler) receiveWhisparrWebhook(response http.ResponseWriter, request *http.Request) {
	_, payload, err := decodeWhisparrWebhook(response, request)
	if err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_webhook", "The Whisparr webhook is not valid.")
		return
	}
	path := strings.TrimSpace(payload.Path)
	if path == "" {
		path = strings.TrimSpace(payload.MovieFile.Path)
	}
	if path == "" {
		path = strings.TrimSpace(payload.Movie.Path)
	}
	if path == "" {
		path = strings.TrimSpace(payload.Movie.FolderPath)
	}
	if path == "" {
		if strings.EqualFold(strings.TrimSpace(payload.EventType), "test") {
			writeJSON(response, http.StatusOK, map[string]any{"accepted": true, "eventType": "Test"})
			return
		}
		writeAPIError(response, request, http.StatusBadRequest, "missing_webhook_path", "The Whisparr webhook does not include a media path.")
		return
	}
	job, created, err := handler.jobs.StartPathScan(request.Context(), request.PathValue("libraryId"),
		jobservice.StartPathScanParams{Path: path, EventType: payload.EventType,
			DeliveryID: request.Header.Get("X-Webhook-ID")})
	if err != nil {
		if errors.Is(err, scanner.ErrPathOutsideSources) || errors.Is(err, scanner.ErrPathUnavailable) {
			writeAPIError(response, request, http.StatusUnprocessableEntity, "invalid_webhook_path",
				"The webhook path is unavailable or outside this library's enabled sources.")
			return
		}
		handler.writeJobError(response, request, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
	}
	writeJSON(response, status, toJobResponse(job))
}

func decodeWhisparrWebhook(response http.ResponseWriter, request *http.Request) ([]byte, whisparrWebhookPayload, error) {
	request.Body = http.MaxBytesReader(response, request.Body, maxJSONBodyBytes)
	decoder := json.NewDecoder(request.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil || len(raw) == 0 {
		return nil, whisparrWebhookPayload{}, errors.New("invalid webhook body")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, whisparrWebhookPayload{}, errors.New("webhook body must contain one JSON object")
	}
	var payload whisparrWebhookPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, whisparrWebhookPayload{}, err
	}
	return raw, payload, nil
}
