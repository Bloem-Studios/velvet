package httpapi

// Bloem: library maintenance for administrators. POST
// /api/v1/bloem/admin/libraries/{libraryId}/purge-missing removes the catalog entries of the library's
// files that a scan marked missing (after its source moved, e.g. the Softcore/Hardcore split, plan
// docs/superpowers/plans/2026-12-01-bloem-softcore-hardcore-split.md), with upstream's metadata-only
// removal per file: never the files themselves. Joins the route table through bloemRoutes.

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	bloemPurgeDefaultLimit = 100000
	bloemPurgeMaxLimit     = 100000
)

// BloemLibraryMaintenance is what the purge needs from storage (*storage.Database).
type BloemLibraryMaintenance interface {
	BloemLibraryScanActive(context.Context, string) (bool, error)
	BloemPreviewMissingFiles(context.Context, string) (storage.BloemMissingFiles, error)
	BloemLibrarySceneCount(context.Context, string) (int, error)
	BloemPurgeMissingFiles(context.Context, string, int) (int, error)
}

type bloemMaintenanceHolder struct{ maintenance BloemLibraryMaintenance }

var bloemMaintenanceStore atomic.Pointer[bloemMaintenanceHolder]

// SetBloemLibraryMaintenance sets the store behind the purge, once at startup; nil makes it 503.
func SetBloemLibraryMaintenance(m BloemLibraryMaintenance) {
	if m == nil {
		bloemMaintenanceStore.Store(nil)
		return
	}
	bloemMaintenanceStore.Store(&bloemMaintenanceHolder{maintenance: m})
}

func currentBloemLibraryMaintenance() BloemLibraryMaintenance {
	if holder := bloemMaintenanceStore.Load(); holder != nil {
		return holder.maintenance
	}
	return nil
}

type bloemPurgeRequestJSON struct {
	DryRun *bool `json:"dryRun"`
	Limit  *int  `json:"limit"`
}

type bloemPurgeResponseJSON struct {
	LibraryID        string `json:"libraryId"`
	DryRun           bool   `json:"dryRun"`
	MissingLocations int    `json:"missingLocations"`
	ScenesToDelete   int    `json:"scenesToDelete"`
	RemovedLocations int    `json:"removedLocations"`
	ScenesBefore     int    `json:"scenesBefore"`
	ScenesAfter      int    `json:"scenesAfter"`
}

func (handler *Handler) bloemPurgeMissing(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	if _, ok := handler.requireAuthorization(response, request, CommandAdmin); !ok {
		return
	}
	store := currentBloemLibraryMaintenance()
	if store == nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable",
			"Library maintenance is not available on this server.")
		return
	}
	// dryRun is required, so a bare POST never deletes anything.
	var body bloemPurgeRequestJSON
	if err := decodeJSONBody(response, request, &body); err != nil || body.DryRun == nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"The body must be one object with dryRun (boolean) and an optional limit (1-100000).")
		return
	}
	limit := bloemPurgeDefaultLimit
	if body.Limit != nil {
		if *body.Limit < 1 || *body.Limit > bloemPurgeMaxLimit {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "limit must be 1-100000.")
			return
		}
		limit = *body.Limit
	}
	libraryID := request.PathValue("libraryId")
	ctx := request.Context()
	active, err := store.BloemLibraryScanActive(ctx, libraryID)
	if errors.Is(err, storage.ErrBloemLibraryNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "library_not_found", "The library was not found.")
		return
	}
	if err != nil {
		bloemInternalError(response, request, "purge: scan state", err)
		return
	}
	if active {
		writeAPIError(response, request, http.StatusConflict, "scan_active",
			"The library has a queued or running scan; purge once it has finished.")
		return
	}
	preview, err := store.BloemPreviewMissingFiles(ctx, libraryID)
	if err != nil {
		bloemInternalError(response, request, "purge: preview", err)
		return
	}
	before, err := store.BloemLibrarySceneCount(ctx, libraryID)
	if err != nil {
		bloemInternalError(response, request, "purge: scene count", err)
		return
	}
	result := bloemPurgeResponseJSON{LibraryID: libraryID, DryRun: *body.DryRun,
		MissingLocations: preview.Locations, ScenesToDelete: preview.Scenes, ScenesBefore: before, ScenesAfter: before}
	if !*body.DryRun {
		removed, purgeErr := store.BloemPurgeMissingFiles(ctx, libraryID, limit)
		result.RemovedLocations = removed
		after, countErr := store.BloemLibrarySceneCount(context.WithoutCancel(ctx), libraryID)
		if purgeErr != nil {
			bloemInternalError(response, request, "purge: remove", purgeErr)
			return
		}
		if countErr != nil {
			bloemInternalError(response, request, "purge: scene count after", countErr)
			return
		}
		result.ScenesAfter = after
	}
	writeJSON(response, http.StatusOK, result)
}
