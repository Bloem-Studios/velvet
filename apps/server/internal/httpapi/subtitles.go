package httpapi

import (
	"encoding/json"
	"errors"
	"github.com/Velvet-Project/velvet-server/internal/assetstore"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"io"
	"net/http"
	"strconv"
)

type sceneSubtitleResponse struct {
	storage.SceneSubtitle
	URL string `json:"url"`
}

func subtitleResponse(v storage.SceneSubtitle) sceneSubtitleResponse {
	return sceneSubtitleResponse{v, "/api/v1/libraries/" + v.LibraryID + "/scenes/" + v.SceneID + "/subtitles/" + v.ID + "/content"}
}
func (h *Handler) subtitlesReady(w http.ResponseWriter, r *http.Request) bool {
	if h.subtitles != nil {
		return true
	}
	writeAPIError(w, r, 503, "subtitles_unavailable", "Subtitle attachments are unavailable.")
	return false
}
func (h *Handler) writeSubtitleError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrSceneNotFound), errors.Is(err, storage.ErrSubtitleNotFound):
		writeAPIError(w, r, 404, "subtitle_not_found", "The scene or subtitle was not found.")
	case errors.Is(err, storage.ErrSubtitleInvalid):
		writeAPIError(w, r, 400, "invalid_subtitle", "Use a valid SRT or WebVTT file up to 2 MiB, with a label and language code.")
	case errors.Is(err, assetstore.ErrUnavailable):
		writeAPIError(w, r, 503, "subtitles_unavailable", "Subtitle storage is unavailable.")
	default:
		writeAPIError(w, r, 500, "subtitle_failed", "The subtitle operation could not be completed.")
	}
}
func (h *Handler) listSceneSubtitles(w http.ResponseWriter, r *http.Request) {
	if !h.subtitlesReady(w, r) {
		return
	}
	rows, err := h.subtitles.List(r.Context(), r.PathValue("libraryId"), r.PathValue("sceneId"))
	if err != nil {
		h.writeSubtitleError(w, r, err)
		return
	}
	items := []sceneSubtitleResponse{}
	for _, v := range rows {
		items = append(items, subtitleResponse(v))
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
func (h *Handler) attachSceneSubtitle(w http.ResponseWriter, r *http.Request) {
	if !h.subtitlesReady(w, r) {
		return
	}
	var in struct {
		Filename string `json:"filename"`
		Label    string `json:"label"`
		Language string `json:"language"`
		Content  string `json:"content"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil || len(in.Filename) > 255 {
		h.writeSubtitleError(w, r, storage.ErrSubtitleInvalid)
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		h.writeSubtitleError(w, r, storage.ErrSubtitleInvalid)
		return
	}
	v, err := h.subtitles.Attach(r.Context(), r.PathValue("libraryId"), r.PathValue("sceneId"), in.Filename, in.Label, in.Language, in.Content)
	if err != nil {
		h.writeSubtitleError(w, r, err)
		return
	}
	writeJSON(w, 201, subtitleResponse(v))
}
func (h *Handler) deleteSceneSubtitle(w http.ResponseWriter, r *http.Request) {
	if !h.subtitlesReady(w, r) {
		return
	}
	if err := h.subtitles.Delete(r.Context(), r.PathValue("libraryId"), r.PathValue("sceneId"), r.PathValue("subtitleId")); err != nil {
		h.writeSubtitleError(w, r, err)
		return
	}
	w.WriteHeader(204)
}
func (h *Handler) serveSceneSubtitle(w http.ResponseWriter, r *http.Request) {
	if !h.subtitlesReady(w, r) {
		return
	}
	v, file, err := h.subtitles.Open(r.Context(), r.PathValue("libraryId"), r.PathValue("sceneId"), r.PathValue("subtitleId"))
	if err != nil {
		h.writeSubtitleError(w, r, err)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("ETag", strconv.Quote(v.SHA256))
	http.ServeContent(w, r, "subtitle.vtt", v.CreatedAt, file)
}
