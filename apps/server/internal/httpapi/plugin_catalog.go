package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/pluginsources"
)

// PluginCatalog owns plugin sources, their indexes, and installation from
// them. httpapi only translates its results and errors.
type PluginCatalog interface {
	Sources(context.Context) ([]pluginsources.Source, error)
	AddSource(context.Context, string, string) (pluginsources.Source, error)
	SetSourceEnabled(context.Context, string, bool) (pluginsources.Source, error)
	RemoveSource(context.Context, string) error
	Available(context.Context) (pluginsources.Availability, error)
	Install(context.Context, pluginsources.InstallRequest) (extensions.Installation, error)
}

// listAvailablePlugins answers 200 with failedSources while any enabled
// source could be read, and 503 naming a source only when none could.
func (handler *Handler) listAvailablePlugins(w http.ResponseWriter, r *http.Request) {
	available, err := handler.pluginCatalog.Available(r.Context())
	var sourceErr *pluginsources.SourceError
	if errors.As(err, &sourceErr) {
		requestID, _ := r.Context().Value(requestIDContextKey{}).(string)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]any{
			"code": "plugin_source_failed", "message": "The plugin source could not be reached.",
			"requestId": requestID, "details": map[string]any{"sourceId": sourceErr.SourceID},
		}})
		return
	}
	if err != nil {
		writePluginSourceError(w, r, err)
		return
	}
	writeJSON(w, 200, available)
}

func (handler *Handler) installPluginFromSource(w http.ResponseWriter, r *http.Request) {
	var input struct {
		SourceID    string `json:"sourceId"`
		ExtensionID string `json:"extensionId"`
		Version     string `json:"version"`
	}
	if decodeJSONBody(w, r, &input) != nil {
		return
	}
	result, err := handler.pluginCatalog.Install(r.Context(), pluginsources.InstallRequest{
		SourceID: input.SourceID, ExtensionID: input.ExtensionID, Version: input.Version})
	if err != nil {
		writePluginSourceError(w, r, err)
		return
	}
	writeJSON(w, 201, toExtensionResponse(result))
}
