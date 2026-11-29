package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/contentcategory"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// FeaturedCategoryStore reads the Categories page's featured tiles and keeps
// the administrator's curation of them. The storage database
// implements it; see storage/featured_categories.go.
type FeaturedCategoryStore interface {
	ListFeaturedCategories(context.Context, string, contentcategory.Category) (storage.FeaturedCategoryList, error)
	GetFeaturedCategoryStatus(context.Context, string) (storage.FeaturedCategoryStatus, error)
	GetFeaturedCategoryCuration(context.Context, string) (storage.FeaturedCategoryCuration, error)
	SetFeaturedCategoryCuration(context.Context, string, storage.FeaturedCategoryCuration) (storage.FeaturedCategoryCuration, error)
}

// FeaturedCategoryRefresher starts a library's featured recalculation. The
// job service implements it.
type FeaturedCategoryRefresher interface {
	StartFeaturedCategoryRefresh(context.Context, string) (bool, error)
}

// The storage database is the store the handler reads; the job service starts
// recalculations.
var _ FeaturedCategoryStore = (*storage.Database)(nil)

type featuredCategoryCover struct {
	SceneID    string `json:"sceneId"`
	ArtworkURL string `json:"artworkUrl"`
}

type featuredCategoryResponse struct {
	TagID       string                 `json:"tagId"`
	Name        string                 `json:"name"`
	TagIDs      []string               `json:"tagIds"`
	SceneCount  int64                  `json:"sceneCount"`
	StudioCount int64                  `json:"studioCount"`
	Pinned      bool                   `json:"pinned"`
	Cover       *featuredCategoryCover `json:"cover"`
}

type featuredCategoryListResponse struct {
	Items            []featuredCategoryResponse `json:"items"`
	Limit            int                        `json:"limit"`
	OverlapThreshold float64                    `json:"overlapThreshold"`
	ComputedAt       *time.Time                 `json:"computedAt"`
}

type featuredCategoryCurationBody struct {
	Limit            *int      `json:"limit"`
	OverlapThreshold *float64  `json:"overlapThreshold"`
	Pinned           *[]string `json:"pinned"`
	Hidden           *[]string `json:"hidden"`
}

func (handler *Handler) featuredCategoryStore(response http.ResponseWriter, request *http.Request) (FeaturedCategoryStore, bool) {
	store, ok := handler.catalogEntities.(FeaturedCategoryStore)
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable", "Featured categories are unavailable.")
		return nil, false
	}
	return store, true
}

func (handler *Handler) writeFeaturedCategoryError(response http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrLibraryNotFound):
		writeAPIError(response, request, http.StatusNotFound, "library_not_found", "The library was not found.")
	case errors.As(err, new(*storage.FeaturedCategoryConflictError)):
		var conflict *storage.FeaturedCategoryConflictError
		errors.As(err, &conflict)
		parts := make([]string, 0, len(conflict.Pairs))
		for _, pair := range conflict.Pairs {
			parts = append(parts, pair[0]+" (pinned) and "+pair[1]+" (hidden)")
		}
		writeAPIError(response, request, http.StatusBadRequest, "featured_categories_conflict",
			"A pinned tag and a hidden tag are in one family, and a hidden family is never featured: "+
				strings.Join(parts, "; ")+". Unpin the tag or stop hiding the other.")
	case errors.Is(err, storage.ErrFeaturedCategoryCurationInvalid):
		writeAPIError(response, request, http.StatusBadRequest, "invalid_featured_categories",
			"Featured categories need a tile cap of 1 to 200, an overlap share of 0.3 to 1, no more pins than tiles, and pinned and hidden tags of this library.")
	case errors.Is(err, storage.ErrCatalogEntityInvalid):
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The featured categories request is not valid.")
	default:
		slog.Error("featured categories operation failed", "error", err)
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "The featured categories operation failed.")
	}
}

// listFeaturedCategories reads the stored calculation and applies the
// curation; it computes nothing over the library, so it needs no cache.
func (handler *Handler) listFeaturedCategories(response http.ResponseWriter, request *http.Request) {
	if !handler.requireCatalog(response, request, CommandReadCatalogScene) {
		return
	}
	store, ok := handler.featuredCategoryStore(response, request)
	if !ok {
		return
	}
	libraryID := request.PathValue("libraryId")
	category, ok := parseContentCategory(response, request, request.URL.Query(), "The featured categories request is not valid.")
	if !ok {
		return
	}
	list, err := store.ListFeaturedCategories(request.Context(), libraryID, category)
	if err != nil {
		handler.writeFeaturedCategoryError(response, request, err)
		return
	}
	result := featuredCategoryListResponse{Items: make([]featuredCategoryResponse, 0, len(list.Items)),
		Limit: list.Limit, OverlapThreshold: list.OverlapThreshold, ComputedAt: list.ComputedAt}
	for _, item := range list.Items {
		tile := featuredCategoryResponse{TagID: item.TagID, Name: item.Name, TagIDs: item.TagIDs, SceneCount: item.SceneCount,
			StudioCount: item.StudioCount, Pinned: item.Pinned}
		if tile.TagIDs == nil {
			tile.TagIDs = []string{item.TagID}
		}
		if item.CoverSceneID != "" && item.CoverAssetID != "" {
			tile.Cover = &featuredCategoryCover{SceneID: item.CoverSceneID,
				ArtworkURL: generatedAssetContentURL(libraryID, item.CoverAssetID)}
		}
		result.Items = append(result.Items, tile)
	}
	writeJSON(response, http.StatusOK, result)
}

func (handler *Handler) featuredCategoryCuration(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAuthorization(response, request, CommandAdmin); !ok {
		return
	}
	store, ok := handler.featuredCategoryStore(response, request)
	if !ok {
		return
	}
	libraryID := request.PathValue("libraryId")
	if request.Method != http.MethodPut {
		curation, err := store.GetFeaturedCategoryCuration(request.Context(), libraryID)
		if err != nil {
			handler.writeFeaturedCategoryError(response, request, err)
			return
		}
		writeJSON(response, http.StatusOK, featuredCurationResponse(curation))
		return
	}
	var body featuredCategoryCurationBody
	if !handler.decodeCatalogBody(response, request, &body) {
		return
	}
	if body.Limit == nil || body.OverlapThreshold == nil || body.Pinned == nil || body.Hidden == nil {
		handler.writeFeaturedCategoryError(response, request, storage.ErrFeaturedCategoryCurationInvalid)
		return
	}
	previous, err := store.GetFeaturedCategoryCuration(request.Context(), libraryID)
	if err != nil {
		handler.writeFeaturedCategoryError(response, request, err)
		return
	}
	curation, err := store.SetFeaturedCategoryCuration(request.Context(), libraryID, storage.FeaturedCategoryCuration{
		Limit: *body.Limit, OverlapThreshold: *body.OverlapThreshold, Pinned: *body.Pinned, Hidden: *body.Hidden})
	if err != nil {
		handler.writeFeaturedCategoryError(response, request, err)
		return
	}
	// Hides and the cap apply on the next read. Pins and the overlap share are
	// computed with the calculation, so any change starts it now rather than at
	// the nightly run.
	if !sameFeaturedCuration(previous, curation) {
		if refresher, ok := handler.jobs.(FeaturedCategoryRefresher); ok {
			if _, err := refresher.StartFeaturedCategoryRefresh(request.Context(), libraryID); err != nil {
				slog.Warn("featured category recalculation could not be started", "library_id", libraryID, "error", err)
			}
		}
	}
	writeJSON(response, http.StatusOK, featuredCurationResponse(curation))
}

// featuredCurationResponse is the published curation; the internal revision
// that orders saves is not part of it.
func featuredCurationResponse(curation storage.FeaturedCategoryCuration) map[string]any {
	return map[string]any{"limit": curation.Limit, "overlapThreshold": curation.OverlapThreshold,
		"pinned": curation.Pinned, "hidden": curation.Hidden}
}

func sameFeaturedCuration(a, b storage.FeaturedCategoryCuration) bool {
	return a.Limit == b.Limit && math.Abs(a.OverlapThreshold-b.OverlapThreshold) <= 1e-9 &&
		slices.Equal(a.Pinned, b.Pinned) && slices.Equal(a.Hidden, b.Hidden)
}

type featuredCategoryStatusResponse struct {
	ComputedAt     *time.Time `json:"computedAt"`
	Running        bool       `json:"running"`
	LastStartedAt  *time.Time `json:"lastStartedAt"`
	LastFinishedAt *time.Time `json:"lastFinishedAt"`
	LastOutcome    *string    `json:"lastOutcome"`
	LastError      *string    `json:"lastError"`
}

// featuredCategoryStatus tells administrators when the stored calculation
// ran, whether one runs now, and how the last run ended.
func (handler *Handler) featuredCategoryStatus(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAuthorization(response, request, CommandAdmin); !ok {
		return
	}
	store, ok := handler.featuredCategoryStore(response, request)
	if !ok {
		return
	}
	status, err := store.GetFeaturedCategoryStatus(request.Context(), request.PathValue("libraryId"))
	if err != nil {
		handler.writeFeaturedCategoryError(response, request, err)
		return
	}
	result := featuredCategoryStatusResponse{ComputedAt: status.ComputedAt, Running: status.Running,
		LastStartedAt: status.LastStartedAt, LastFinishedAt: status.LastFinishedAt}
	if status.LastOutcome != "" {
		result.LastOutcome = &status.LastOutcome
	}
	if status.LastError != "" {
		result.LastError = &status.LastError
	}
	writeJSON(response, http.StatusOK, result)
}
