package httpapi

import (
	"errors"
	"github.com/Velvet-Project/velvet-server/internal/localmetadata"
	"net/http"
)

func (h *Handler) importLocalMetadata(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.requireAuthorization(w, r, CommandAdmin)
	if !ok {
		return
	}
	var body localmetadata.Request
	if !h.decodeCatalogBody(w, r, &body) {
		return
	}
	result, err := h.localMetadata.Import(r.Context(), r.PathValue("libraryId"), r.PathValue("sceneId"), principal.Subject, body)
	if err != nil {
		status, code, message := 500, "local_metadata_failed", "Local metadata could not be imported."
		switch {
		case errors.Is(err, localmetadata.ErrUnavailable):
			status, code, message = 503, "local_metadata_unavailable", "Install and enable the Local NFO Metadata plugin to import sidecars."
		case errors.Is(err, localmetadata.ErrSourceUnresolved):
			status, code, message = 409, "source_locator_unresolved",
				"The scene's source has no absolute location yet; give it one, or set VELVET_LEGACY_SOURCE_BASE."
		case errors.Is(err, localmetadata.ErrNotFound):
			status, code, message = 404, "local_metadata_not_found", "No local NFO was found beside an available scene file."
		case errors.Is(err, localmetadata.ErrInvalid):
			status, code, message = 400, "invalid_local_metadata", "The local NFO or poster is invalid or too large."
		case errors.Is(err, localmetadata.ErrChanged):
			status, code, message = 409, "local_metadata_changed", "The local files changed. Preview them again before importing."
		}
		writeAPIError(w, r, status, code, message)
		return
	}
	writeJSON(w, 200, result)
}
