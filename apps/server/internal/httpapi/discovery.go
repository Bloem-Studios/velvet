package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type discoveryCursor struct {
	SortValue string                `json:"sortValue"`
	Kind      storage.DiscoveryKind `json:"kind"`
	ID        string                `json:"id"`
}

type discoveryResultResponse struct {
	Kind      storage.DiscoveryKind `json:"kind"`
	ID        string                `json:"id"`
	Title     string                `json:"title"`
	Subtitle  string                `json:"subtitle"`
	CreatedAt string                `json:"createdAt"`
	UpdatedAt string                `json:"updatedAt"`
	Target    discoveryTarget       `json:"target"`
	// MatchedAlias is set only on an entity the query matched by an alias.
	MatchedAlias string `json:"matchedAlias,omitempty"`
}

type discoveryTarget struct {
	Type       string                `json:"type"`
	EntityKind storage.DiscoveryKind `json:"entityKind"`
	EntityID   string                `json:"entityId"`
}

func discoveryResult(kind storage.DiscoveryKind, id, title, subtitle string, createdAt, updatedAt time.Time) discoveryResultResponse {
	return discoveryResultResponse{Kind: kind, ID: id, Title: title, Subtitle: subtitle,
		CreatedAt: createdAt.Format(time.RFC3339Nano), UpdatedAt: updatedAt.Format(time.RFC3339Nano),
		Target: discoveryNavigationTarget(kind, id)}
}

func (handler *Handler) searchCatalog(response http.ResponseWriter, request *http.Request) {
	principal, err := handler.authorizePrincipal(request, CommandReadCatalog)
	if err != nil {
		writeAuthorizationError(response, request, err)
		return
	}
	isAdmin := principal.Kind == PrincipalOIDCUser && containsValue(principal.Roles, string(RoleAdmin))
	kinds, err := parseDiscoveryKinds(request.URL.Query()["kind"], isAdmin)
	if err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The discovery kinds are not valid.")
		return
	}
	if !isAdmin && containsPhysicalDiscoveryKind(kinds) {
		writeAPIError(response, request, http.StatusForbidden, "command_forbidden", "Physical library discovery requires administrator access.")
		return
	}
	kinds, ok := handler.discoveryKindsAllowedByPolicy(response, request, principal, kinds)
	if !ok {
		return
	}
	limit, err := parseCatalogLimit(request.URL.Query().Get("limit"))
	if err != nil || limit > 200 {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The pagination parameters are not valid.")
		return
	}
	params := storage.SearchCatalogParams{LibraryID: request.PathValue("libraryId"),
		TargetID: request.URL.Query().Get("targetId"),
		Query:    request.URL.Query().Get("q"), QueryMode: request.URL.Query().Get("qMode"),
		DescriptionState: request.URL.Query().Get("description"), ParentID: request.URL.Query().Get("parentId"),
		Kinds: kinds, Sort: request.URL.Query().Get("sort"), Direction: request.URL.Query().Get("direction"), Limit: limit}
	if encoded := strings.TrimSpace(request.URL.Query().Get("includeDescendants")); encoded != "" {
		params.IncludeDescendants, err = strconv.ParseBool(encoded)
		if err != nil {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The discovery filters are not valid.")
			return
		}
	}
	if encoded := strings.TrimSpace(request.URL.Query().Get("cursor")); encoded != "" {
		var cursor discoveryCursor
		if err := decodeCursor(encoded, &cursor); err != nil || cursor.SortValue == "" || cursor.Kind == "" || cursor.ID == "" {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The pagination parameters are not valid.")
			return
		}
		params.HasCursor = true
		params.AfterValue, params.AfterKind, params.AfterID = cursor.SortValue, cursor.Kind, cursor.ID
	}
	page, err := handler.catalogDiscovery.SearchCatalog(request.Context(), params)
	if err != nil {
		if errors.Is(err, storage.ErrLibraryNotFound) {
			writeAPIError(response, request, http.StatusNotFound, "library_not_found", "The library was not found.")
			return
		}
		if errors.Is(err, storage.ErrCatalogEntityNotFound) {
			writeAPIError(response, request, http.StatusNotFound, "catalog_entity_not_found", "The catalog entity was not found.")
			return
		}
		if errors.Is(err, storage.ErrDiscoveryInvalid) {
			writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The discovery parameters are not valid.")
			return
		}
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Catalog discovery failed.")
		return
	}
	items := make([]discoveryResultResponse, 0, len(page.Items))
	for _, item := range page.Items {
		result := discoveryResult(item.Kind, item.ID, item.Title, item.Subtitle, item.CreatedAt, item.UpdatedAt)
		result.MatchedAlias = item.MatchedAlias
		items = append(items, result)
	}
	counts := make(map[storage.DiscoveryKind]int64, len(kinds))
	for _, kind := range kinds {
		counts[kind] = 0
	}
	for _, count := range page.Counts {
		counts[count.Kind] = count.Total
	}
	var nextCursor *string
	if page.HasMore && len(page.Items) != 0 {
		last := page.Items[len(page.Items)-1]
		encoded := encodeCursor(discoveryCursor{SortValue: last.SortValue, Kind: last.Kind, ID: last.ID})
		nextCursor = &encoded
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items, "counts": counts, "nextCursor": nextCursor})
}

func (handler *Handler) getCatalogStatistics(response http.ResponseWriter, request *http.Request) {
	stats, err := handler.catalogDiscovery.GetCatalogStatistics(request.Context(), request.PathValue("libraryId"))
	if err != nil {
		if errors.Is(err, storage.ErrLibraryNotFound) {
			writeAPIError(response, request, http.StatusNotFound, "library_not_found", "The library was not found.")
			return
		}
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Catalog statistics could not be calculated.")
		return
	}
	writeJSON(response, http.StatusOK, stats)
}

// getContentCategoryDiagnostics answers what content category rule v2 decided in a library:
// administrators only, numbers only.
func (handler *Handler) getContentCategoryDiagnostics(response http.ResponseWriter, request *http.Request) {
	diagnostics, err := handler.catalogDiscovery.ContentCategoryDiagnostics(request.Context(), request.PathValue("libraryId"))
	if err != nil {
		if errors.Is(err, storage.ErrLibraryNotFound) {
			writeAPIError(response, request, http.StatusNotFound, "library_not_found", "The library was not found.")
			return
		}
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error",
			"Content category diagnostics could not be read.")
		return
	}
	writeJSON(response, http.StatusOK, diagnostics)
}

func parseDiscoveryKinds(values []string, includePhysical bool) ([]storage.DiscoveryKind, error) {
	if len(values) == 0 {
		result := []storage.DiscoveryKind{storage.DiscoveryScene, storage.DiscoveryImage, storage.DiscoveryGallery,
			storage.DiscoveryPerformer, storage.DiscoveryStudio, storage.DiscoveryTag, storage.DiscoveryGroup,
			storage.DiscoveryMarker}
		if includePhysical {
			result = append(result, storage.DiscoveryFile, storage.DiscoveryFolder)
		}
		return result, nil
	}
	result := []storage.DiscoveryKind{}
	seen := map[storage.DiscoveryKind]bool{}
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			kind := storage.DiscoveryKind(strings.TrimSpace(part))
			if !isDiscoveryKind(kind) || seen[kind] {
				return nil, storage.ErrDiscoveryInvalid
			}
			seen[kind] = true
			result = append(result, kind)
		}
	}
	return result, nil
}

func isDiscoveryKind(kind storage.DiscoveryKind) bool {
	switch kind {
	case storage.DiscoveryScene, storage.DiscoveryImage, storage.DiscoveryGallery, storage.DiscoveryPerformer,
		storage.DiscoveryStudio, storage.DiscoveryTag, storage.DiscoveryGroup, storage.DiscoveryMarker,
		storage.DiscoveryFile, storage.DiscoveryFolder:
		return true
	default:
		return false
	}
}

func (handler *Handler) discoveryKindsAllowedByPolicy(response http.ResponseWriter, request *http.Request, principal Principal, kinds []storage.DiscoveryKind) ([]storage.DiscoveryKind, bool) {
	if handler.clientPolicies == nil {
		return kinds, true
	}
	filtered := make([]storage.DiscoveryKind, 0, len(kinds))
	deniedCode := ""
	for _, kind := range kinds {
		capability := ""
		if kind == storage.DiscoveryImage {
			capability = "images"
		} else if kind == storage.DiscoveryGallery {
			capability = "galleries"
		}
		if capability != "" {
			denied, code := handler.clientPolicyDenied(request, principal, capability)
			if code == "client_policy_unavailable" {
				writeAPIError(response, request, http.StatusForbidden, code,
					"The effective server policy does not allow this operation.")
				return nil, false
			}
			if denied {
				if deniedCode == "" {
					deniedCode = code
				}
				continue
			}
		}
		filtered = append(filtered, kind)
	}
	if len(filtered) == 0 {
		if deniedCode == "" {
			deniedCode = "command_forbidden"
		}
		writeAPIError(response, request, http.StatusForbidden, deniedCode,
			"The effective server policy does not allow this operation.")
		return nil, false
	}
	return filtered, true
}

func containsPhysicalDiscoveryKind(kinds []storage.DiscoveryKind) bool {
	for _, kind := range kinds {
		if kind == storage.DiscoveryFile || kind == storage.DiscoveryFolder {
			return true
		}
	}
	return false
}

func discoveryNavigationTarget(kind storage.DiscoveryKind, id string) discoveryTarget {
	return discoveryTarget{Type: "detail", EntityKind: kind, EntityID: id}
}
