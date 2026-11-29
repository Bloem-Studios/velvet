package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type libraryResponse struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type createLibraryRequest struct {
	Name string `json:"name"`
}

type updateLibraryRequest struct {
	Name *string `json:"name"`
}

func (handler *Handler) createLibrary(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAuthorization(response, request, CommandManageCatalog); !ok {
		return
	}
	var input createLibraryRequest
	if err := decodeJSONBody(response, request, &input); err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The request body is not valid.")
		return
	}
	library, err := handler.libraries.CreateLibrary(request.Context(), storage.CreateLibraryParams{Name: input.Name})
	if err != nil {
		writeLibraryOperationError(response, request, err, "created")
		return
	}
	writeJSON(response, http.StatusCreated, toLibraryResponse(library))
}

func (handler *Handler) listLibraries(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAuthorization(response, request, CommandReadCatalogScene); !ok {
		return
	}
	pageParams, err := parseLibraryPageParams(request.URL.Query().Get("cursor"), request.URL.Query().Get("limit"))
	if err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The pagination parameters are not valid.")
		return
	}
	page, err := handler.libraries.ListLibrariesPage(request.Context(), pageParams)
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Libraries could not be listed.")
		return
	}
	items := make([]libraryResponse, 0, len(page.Items))
	for _, library := range page.Items {
		items = append(items, toLibraryResponse(library))
	}
	var nextCursor *string
	if page.HasMore {
		next := encodeLibraryCursor(page.Items[len(page.Items)-1])
		nextCursor = &next
	}
	writeJSON(response, http.StatusOK, struct {
		Items      []libraryResponse `json:"items"`
		NextCursor *string           `json:"nextCursor"`
	}{Items: items, NextCursor: nextCursor})
}

const (
	defaultPageSize = 50
	maximumPageSize = 200
)

type libraryCursor struct {
	CreatedAt time.Time `json:"createdAt"`
	ID        string    `json:"id"`
}

func parseLibraryPageParams(cursorValue, limitValue string) (storage.ListLibrariesPageParams, error) {
	limit := defaultPageSize
	if limitValue != "" {
		parsed, err := strconv.Atoi(limitValue)
		if err != nil || parsed < 1 || parsed > maximumPageSize {
			return storage.ListLibrariesPageParams{}, errors.New("invalid page size")
		}
		limit = parsed
	}

	params := storage.ListLibrariesPageParams{Limit: limit}
	if cursorValue != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cursorValue)
		if err != nil || len(decoded) == 0 || strings.ContainsAny(string(decoded), "\x00\r\n") {
			return storage.ListLibrariesPageParams{}, errors.New("invalid cursor")
		}
		var cursor libraryCursor
		if err := json.Unmarshal(decoded, &cursor); err != nil || cursor.CreatedAt.IsZero() || strings.TrimSpace(cursor.ID) == "" {
			return storage.ListLibrariesPageParams{}, errors.New("invalid cursor")
		}
		params.AfterCreatedAt = &cursor.CreatedAt
		params.AfterID = cursor.ID
	}
	return params, nil
}

func encodeLibraryCursor(library storage.Library) string {
	encoded, _ := json.Marshal(libraryCursor{CreatedAt: library.CreatedAt, ID: library.ID})
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func (handler *Handler) getLibrary(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAuthorization(response, request, CommandReadCatalogScene); !ok {
		return
	}
	library, err := handler.libraries.GetLibrary(request.Context(), request.PathValue("libraryId"))
	if err != nil {
		writeLibraryOperationError(response, request, err, "retrieved")
		return
	}
	writeJSON(response, http.StatusOK, toLibraryResponse(library))
}

func (handler *Handler) updateLibrary(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAuthorization(response, request, CommandManageCatalog); !ok {
		return
	}
	current, err := handler.libraries.GetLibrary(request.Context(), request.PathValue("libraryId"))
	if err != nil {
		writeLibraryOperationError(response, request, err, "updated")
		return
	}
	var input updateLibraryRequest
	if err := decodeJSONBody(response, request, &input); err != nil || input.Name == nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "A library name must be provided.")
		return
	}
	current.Name = *input.Name
	updated, err := handler.libraries.UpdateLibrary(request.Context(), current.ID, storage.CreateLibraryParams{Name: current.Name})
	if err != nil {
		writeLibraryOperationError(response, request, err, "updated")
		return
	}
	writeJSON(response, http.StatusOK, toLibraryResponse(updated))
}

// deleteLibrary removes an empty library directly. A library that still has
// sources or scenes is removed, with its catalog, only when ?confirm repeats
// its ID; otherwise the 409 reports what would be removed.
func (handler *Handler) deleteLibrary(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireAuthorization(response, request, CommandManageCatalog)
	if !ok {
		return
	}
	libraryID := request.PathValue("libraryId")
	query := request.URL.Query()
	confirmed := query.Has("confirm")
	if confirmed && query.Get("confirm") != libraryID {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The confirm parameter must equal the library ID.")
		return
	}
	removed, err := handler.libraries.DeleteLibrary(request.Context(), libraryID,
		storage.DeleteLibraryOptions{Cascade: confirmed})
	if err != nil {
		var notEmpty *storage.LibraryNotEmptyError
		if errors.As(err, &notEmpty) {
			writeLibraryNotEmpty(response, request, notEmpty.Contents)
			return
		}
		writeLibraryOperationError(response, request, err, "deleted")
		return
	}
	// Its sources went with it: the media inspector forgets the locators of
	// the rows the deletion itself removed.
	for _, locator := range removed.RemovedLocators {
		handler.forgetLibrarySourceLocator(locator)
	}
	if !removed.Empty() {
		handler.recordAuthorizationAudit(request, principal, "library.delete.cascade", "completed")
	}
	response.WriteHeader(http.StatusNoContent)
}

func writeLibraryNotEmpty(response http.ResponseWriter, request *http.Request, contents storage.LibraryContents) {
	requestID, _ := request.Context().Value(requestIDContextKey{}).(string)
	type details struct {
		SourceCount int `json:"sourceCount"`
		SceneCount  int `json:"sceneCount"`
	}
	type body struct {
		Code      string  `json:"code"`
		Message   string  `json:"message"`
		RequestID string  `json:"requestId"`
		Details   details `json:"details"`
	}
	writeJSON(response, http.StatusConflict, struct {
		Error body `json:"error"`
	}{Error: body{Code: "library_not_empty",
		Message:   "The library still contains sources or scenes. Repeat the request with confirm set to the library ID to delete them.",
		RequestID: requestID, Details: details{SourceCount: contents.SourceCount, SceneCount: contents.SceneCount}}})
}

func writeLibraryOperationError(response http.ResponseWriter, request *http.Request, err error, operation string) {
	switch {
	case errors.Is(err, storage.ErrLibraryNotFound):
		writeAPIError(response, request, http.StatusNotFound, "library_not_found", "The library was not found.")
	case errors.Is(err, storage.ErrInvalidLibrary):
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The library is not valid.")
	case errors.Is(err, storage.ErrLibraryConflict):
		writeAPIError(response, request, http.StatusConflict, "library_conflict", "A library with that name already exists.")
	case errors.Is(err, storage.ErrLibraryNotEmpty):
		writeAPIError(response, request, http.StatusConflict, "library_not_empty", "Remove the library sources before deleting the library.")
	case errors.Is(err, storage.ErrDefaultLibraryProtected):
		writeAPIError(response, request, http.StatusConflict, "default_library_protected", "The default library cannot be deleted.")
	default:
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "The library could not be "+operation+".")
	}
}

func toLibraryResponse(library storage.Library) libraryResponse {
	return libraryResponse{
		ID: library.ID, Name: library.Name, CreatedAt: library.CreatedAt, UpdatedAt: library.UpdatedAt,
	}
}
