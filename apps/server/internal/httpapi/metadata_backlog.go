package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// metadataBacklogStore reads each provider's lookup backlog. The storage
// database implements it.
type metadataBacklogStore interface {
	GetMetadataLookupBacklog(context.Context, string, time.Time) (storage.MetadataLookupBacklog, error)
}

type metadataProviderHoldResponse struct {
	// Until is the stored hold end; Active says whether it is still in force.
	Until  string `json:"until"`
	Active bool   `json:"active"`
	// Reason is the failure code of the newest throttled run while the hold
	// is active (rate_limited), and ReasonAt when it failed.
	Reason   string `json:"reason,omitempty"`
	ReasonAt string `json:"reasonAt,omitempty"`
	// DeferredTargets counts the due lookups the hold moved to its end.
	DeferredTargets int64 `json:"deferredTargets"`
}

type metadataProviderBacklogResponse struct {
	ProviderID      string                        `json:"providerId"`
	Key             string                        `json:"key"`
	Name            string                        `json:"name"`
	Enabled         bool                          `json:"enabled"`
	OutboundEnabled bool                          `json:"outboundEnabled"`
	Targets         int64                         `json:"targets"`
	Overdue         int64                         `json:"overdue"`
	OldestDueAt     string                        `json:"oldestDueAt,omitempty"`
	Fetched24h      int64                         `json:"fetched24h"`
	Fetched7d       int64                         `json:"fetched7d"`
	LastSuccessAt   string                        `json:"lastSuccessAt,omitempty"`
	LastErrorAt     string                        `json:"lastErrorAt,omitempty"`
	LastErrorCode   string                        `json:"lastErrorCode,omitempty"`
	Hold            *metadataProviderHoldResponse `json:"hold,omitempty"`
}

func backlogTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

// getMetadataProviderBacklog is the administrator's read of every provider's
// lookup backlog in a library, and whether lookups are paused.
func (handler *Handler) getMetadataProviderBacklog(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireMetadata(response, request, CommandManageCatalog); !ok {
		return
	}
	store, ok := handler.metadataStore.(metadataBacklogStore)
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "metadata_backlog_unavailable",
			"The metadata lookup backlog is unavailable.")
		return
	}
	backlog, err := store.GetMetadataLookupBacklog(request.Context(), request.PathValue("libraryId"), time.Now())
	if err != nil {
		handler.writeMetadataError(response, request, err)
		return
	}
	items := make([]metadataProviderBacklogResponse, 0, len(backlog.Providers))
	for _, provider := range backlog.Providers {
		item := metadataProviderBacklogResponse{ProviderID: provider.ProviderID, Key: provider.Key, Name: provider.Name,
			Enabled: provider.Enabled, OutboundEnabled: provider.OutboundEnabled, Targets: provider.Targets,
			Overdue: provider.Overdue, OldestDueAt: backlogTime(provider.OldestDueAt), Fetched24h: provider.Fetched24h,
			Fetched7d: provider.Fetched7d, LastSuccessAt: backlogTime(provider.LastSuccessAt),
			LastErrorAt: backlogTime(provider.LastErrorAt), LastErrorCode: provider.LastErrorCode}
		if !provider.HoldUntil.IsZero() {
			item.Hold = &metadataProviderHoldResponse{Until: backlogTime(provider.HoldUntil), Active: provider.Held,
				Reason: provider.HoldReason, ReasonAt: backlogTime(provider.HoldReasonAt),
				DeferredTargets: provider.HoldDeferred}
		}
		items = append(items, item)
	}
	writeJSON(response, http.StatusOK, map[string]any{"observedAt": backlogTime(backlog.ObservedAt),
		"metadataLookupsPaused": backlog.MetadataLookupsPaused, "items": items})
}
