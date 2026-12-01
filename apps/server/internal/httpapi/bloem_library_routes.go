package httpapi

// Bloem: library maintenance for administrators. POST
// /api/v1/bloem/admin/libraries/{libraryId}/purge-missing removes the catalog entries of the library's
// files that a scan marked missing (after its source moved, e.g. the Softcore/Hardcore split, plan
// docs/superpowers/plans/2026-12-01-bloem-softcore-hardcore-split.md), with upstream's metadata-only
// removal per file: never the files themselves. Joins the route table through bloemRoutes.
//
// A dry run answers the counts, the latest scan and every reason an apply would be refused now
// (storage.BloemPurgeCheck). An apply is refused (409, the first reason's code) while any reason stands, and
// unless expectScenesToDelete equals the scenes the dry run counts at that moment.
//
// POST /api/v1/bloem/admin/libraries/{libraryId}/combine-scenes combines two movies that are copies of one TMDB film
// into one movie with both as versions (storage.BloemCombineScenes); dryRun is required.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	bloemPurgeDefaultLimit = 100000
	bloemPurgeMaxLimit     = 100000
)

// bloemPurgeBlockCodes are the API error codes of storage's purge blocks (409 on an apply, blockedBy in a dry
// run); written out here so the problem-report code list (TestAPIErrorCodesAreTheServersOwn) holds them.
var bloemPurgeBlockCodes = map[string]string{
	storage.BloemPurgeScanActive:        "scan_active",
	storage.BloemPurgePathScanActive:    "purge_path_scan_active",
	storage.BloemPurgeNoCompletedScan:   "purge_scan_not_completed",
	storage.BloemPurgeScanFailedFiles:   "purge_scan_failed_files",
	storage.BloemPurgeScanBeforeSource:  "purge_scan_predates_source",
	storage.BloemPurgeResumableScan:     "purge_resumable_scan",
	storage.BloemPurgeFilesNotInCatalog: "purge_files_not_in_catalog",
	storage.BloemPurgeSourceUnreadable:  "purge_source_unreadable",
}

// bloemPurgeBlockCode is the API error code of a purge block; an unknown one is "purge_blocked".
func bloemPurgeBlockCode(code string) string {
	if apiCode, ok := bloemPurgeBlockCodes[code]; ok {
		return apiCode
	}
	return "purge_blocked"
}

// BloemLibraryMaintenance is what the purge needs from storage (*storage.Database).
type BloemLibraryMaintenance interface {
	BloemPurgeCheck(context.Context, string) (storage.BloemPurgeCheck, error)
	BloemPreviewMissingFiles(context.Context, string) (storage.BloemMissingFiles, error)
	BloemLibrarySceneCount(context.Context, string) (int, error)
	BloemPurgeMissingFiles(context.Context, string, int) (int, error)
	BloemCombineScenes(context.Context, string, string, string, bool) (storage.BloemCombineResult, error)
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
	DryRun               *bool `json:"dryRun"`
	Limit                *int  `json:"limit"`
	ExpectScenesToDelete *int  `json:"expectScenesToDelete"`
}

type bloemPurgeLastScanJSON struct {
	ID            string     `json:"id"`
	Status        string     `json:"status"`
	Phase         string     `json:"phase"`
	ObservedFiles int64      `json:"observedFiles"`
	MissingFiles  int64      `json:"missingFiles"`
	FailedFiles   int64      `json:"failedFiles"`
	CreatedAt     time.Time  `json:"createdAt"`
	CompletedAt   *time.Time `json:"completedAt"`
}

type bloemPurgeBlockJSON struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type bloemPurgeResponseJSON struct {
	LibraryID         string                  `json:"libraryId"`
	DryRun            bool                    `json:"dryRun"`
	MissingLocations  int                     `json:"missingLocations"`
	ScenesToDelete    int                     `json:"scenesToDelete"`
	RemovedLocations  int                     `json:"removedLocations"`
	ScenesBefore      int                     `json:"scenesBefore"`
	ScenesAfter       int                     `json:"scenesAfter"`
	LastScan          *bloemPurgeLastScanJSON `json:"lastScan"`
	FilesNotInCatalog int                     `json:"filesNotInCatalog"`
	BlockedBy         []bloemPurgeBlockJSON   `json:"blockedBy"`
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
	// dryRun is required, so a bare POST never deletes anything; an apply names the scenes it expects to delete.
	var body bloemPurgeRequestJSON
	if err := decodeJSONBody(response, request, &body); err != nil || body.DryRun == nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"The body must be one object with dryRun (boolean), an optional limit (1-100000) and, when dryRun is "+
				"false, expectScenesToDelete.")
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
	if !*body.DryRun && (body.ExpectScenesToDelete == nil || *body.ExpectScenesToDelete < 0) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"expectScenesToDelete (the dry run's scenesToDelete) is required when dryRun is false.")
		return
	}
	libraryID := request.PathValue("libraryId")
	ctx := request.Context()
	check, err := store.BloemPurgeCheck(ctx, libraryID)
	if errors.Is(err, storage.ErrBloemLibraryNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "library_not_found", "The library was not found.")
		return
	}
	if err != nil {
		bloemPurgeError(response, request, "check", err)
		return
	}
	preview, err := store.BloemPreviewMissingFiles(ctx, libraryID)
	if err != nil {
		bloemPurgeError(response, request, "preview", err)
		return
	}
	before, err := store.BloemLibrarySceneCount(ctx, libraryID)
	if err != nil {
		bloemPurgeError(response, request, "scene count", err)
		return
	}
	result := bloemPurgeResponseJSON{LibraryID: libraryID, DryRun: *body.DryRun,
		MissingLocations: preview.Locations, ScenesToDelete: preview.Scenes, ScenesBefore: before, ScenesAfter: before,
		FilesNotInCatalog: check.FilesNotInCatalog, BlockedBy: []bloemPurgeBlockJSON{}}
	if scan := check.LastScan; scan != nil {
		result.LastScan = &bloemPurgeLastScanJSON{ID: scan.ID, Status: scan.Status, Phase: scan.Phase,
			ObservedFiles: scan.ObservedFiles, MissingFiles: scan.MissingFiles, FailedFiles: scan.FailedFiles,
			CreatedAt: scan.CreatedAt, CompletedAt: scan.CompletedAt}
	}
	for _, block := range check.Blocks {
		result.BlockedBy = append(result.BlockedBy, bloemPurgeBlockJSON{Code: bloemPurgeBlockCode(block.Code),
			Message: block.Message})
	}
	if *body.DryRun {
		writeJSON(response, http.StatusOK, result)
		return
	}
	if len(check.Blocks) > 0 {
		message := check.Blocks[0].Message
		if len(check.Blocks) > 1 {
			message += fmt.Sprintf(" (%d more reason(s); see a dry run.)", len(check.Blocks)-1)
		}
		writeAPIError(response, request, http.StatusConflict, bloemPurgeBlockCode(check.Blocks[0].Code), message)
		return
	}
	if *body.ExpectScenesToDelete != preview.Scenes {
		writeAPIError(response, request, http.StatusConflict, "purge_expectation_mismatch",
			fmt.Sprintf("The purge would delete %d scene(s), not %d; run the dry run again.", preview.Scenes,
				*body.ExpectScenesToDelete))
		return
	}
	removed, purgeErr := store.BloemPurgeMissingFiles(ctx, libraryID, limit)
	result.RemovedLocations = removed
	after, countErr := store.BloemLibrarySceneCount(context.WithoutCancel(ctx), libraryID)
	if countErr != nil {
		after = -1
	}
	logArgs := []any{"library", libraryID, "removed_locations", removed, "missing_locations", preview.Locations,
		"scenes_expected", preview.Scenes, "scenes_before", before, "scenes_after", after}
	if purgeErr != nil {
		slog.Warn("bloem purge of missing files stopped", append(logArgs, "error", purgeErr)...)
		message := fmt.Sprintf("The purge stopped after removing %d of %d missing file(s); run the dry run again "+
			"before retrying.", removed, min(limit, preview.Locations))
		if errors.Is(purgeErr, storage.ErrBloemPurgeScanStarted) {
			writeAPIError(response, request, http.StatusConflict, "scan_active", message+" A scan started meanwhile.")
			return
		}
		writeAPIError(response, request, http.StatusInternalServerError, "purge_failed", message)
		return
	}
	slog.Info("bloem purge of missing files applied", logArgs...)
	if countErr != nil {
		bloemPurgeError(response, request, "scene count after", countErr)
		return
	}
	result.ScenesAfter = after
	writeJSON(response, http.StatusOK, result)
}

// bloemPurgeError answers a store failure outside the removal itself.
func bloemPurgeError(response http.ResponseWriter, request *http.Request, operation string, err error) {
	if !errors.Is(err, context.Canceled) {
		slog.Error("bloem purge of missing files failed", "operation", operation, "error", err)
	}
	writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
		"Library maintenance could not read or write the catalog.")
}

type bloemCombineRefusal struct {
	status int
	code   string
}

// bloemCombineCodes are the API error codes and statuses of storage's combine refusals; written out here so the
// problem-report code list (TestAPIErrorCodesAreTheServersOwn) holds them.
var bloemCombineCodes = map[string]bloemCombineRefusal{
	storage.BloemCombineSceneNotFound:   {http.StatusNotFound, "combine_scene_not_found"},
	storage.BloemCombineSameScene:       {http.StatusBadRequest, "combine_same_scene"},
	storage.BloemCombineCanonicalNoTMDB: {http.StatusConflict, "combine_canonical_without_tmdb"},
	storage.BloemCombineTMDBDiffers:     {http.StatusConflict, "combine_tmdb_differs"},
	storage.BloemCombineAlreadyCombined: {http.StatusConflict, "combine_already_combined"},
	storage.BloemCombineTooManyEditions: {http.StatusConflict, "combine_too_many_editions"},
}

type bloemCombineRequestJSON struct {
	SourceSceneID    string `json:"sourceSceneId"`
	CanonicalSceneID string `json:"canonicalSceneId"`
	DryRun           *bool  `json:"dryRun"`
}

type bloemCombineResponseJSON struct {
	LibraryID        string `json:"libraryId"`
	DryRun           bool   `json:"dryRun"`
	SourceSceneID    string `json:"sourceSceneId"`
	CanonicalSceneID string `json:"canonicalSceneId"`
	TMDBID           string `json:"tmdbId"`
	EditionsBefore   int    `json:"editionsBefore"`
	EditionsAfter    int    `json:"editionsAfter"`
}

func (handler *Handler) bloemCombineScenes(response http.ResponseWriter, request *http.Request) {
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
	var body bloemCombineRequestJSON
	if err := decodeJSONBody(response, request, &body); err != nil || body.DryRun == nil ||
		!validUUIDText(body.SourceSceneID) || !validUUIDText(body.CanonicalSceneID) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"The body must be one object with sourceSceneId and canonicalSceneId (scene ids) and dryRun (boolean).")
		return
	}
	libraryID := request.PathValue("libraryId")
	result, err := store.BloemCombineScenes(request.Context(), libraryID, body.SourceSceneID, body.CanonicalSceneID,
		*body.DryRun)
	var refused *storage.BloemCombineError
	switch {
	case errors.Is(err, storage.ErrBloemLibraryNotFound):
		writeAPIError(response, request, http.StatusNotFound, "library_not_found", "The library was not found.")
		return
	case errors.As(err, &refused):
		answer, ok := bloemCombineCodes[refused.Code]
		if !ok {
			answer = bloemCombineRefusal{http.StatusConflict, "combine_refused"}
		}
		writeAPIError(response, request, answer.status, answer.code, refused.Message)
		return
	case err != nil:
		if !errors.Is(err, context.Canceled) {
			slog.Error("bloem scene combine failed", "library", libraryID, "source", body.SourceSceneID,
				"canonical", body.CanonicalSceneID, "error", err)
		}
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
			"The scenes could not be combined.")
		return
	}
	if !*body.DryRun {
		slog.Info("bloem scenes combined", "library", libraryID, "source", result.SourceSceneID,
			"canonical", result.CanonicalSceneID, "tmdb", result.TMDBID, "editions", result.EditionsAfter)
	}
	writeJSON(response, http.StatusOK, bloemCombineResponseJSON{LibraryID: libraryID, DryRun: *body.DryRun,
		SourceSceneID: result.SourceSceneID, CanonicalSceneID: result.CanonicalSceneID, TMDBID: result.TMDBID,
		EditionsBefore: result.EditionsBefore, EditionsAfter: result.EditionsAfter})
}
