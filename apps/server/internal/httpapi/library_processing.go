package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type libraryProcessingStore interface {
	GetLibraryProcessing(context.Context, string) (storage.LibraryProcessingSummary, error)
	RetryLibraryInspection(context.Context, string, string) error
}

func (handler *Handler) retryLibraryInspection(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.libraries.(libraryProcessingStore)
	if !ok || !handler.mediaInspection.Configured || !handler.mediaInspection.Available {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable", "Media inspection is unavailable.")
		return
	}
	err := store.RetryLibraryInspection(request.Context(), request.PathValue("libraryId"), request.PathValue("blobId"))
	if errors.Is(err, storage.ErrInspectionNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "not_found", "The media inspection is unavailable in this library.")
		return
	}
	if errors.Is(err, storage.ErrInspectionNotRetryable) {
		writeAPIError(response, request, http.StatusConflict, "conflict", "Only failed inspections can be retried.")
		return
	}
	if err != nil {
		writeLibraryOperationError(response, request, err, "The inspection could not be retried.")
		return
	}
	handler.inspectionNotifier()
	response.WriteHeader(http.StatusAccepted)
}

func (handler *Handler) getLibraryProcessing(response http.ResponseWriter, request *http.Request) {
	store, ok := handler.libraries.(libraryProcessingStore)
	if !ok {
		writeAPIError(response, request, http.StatusServiceUnavailable, "service_unavailable", "Media processing status is unavailable.")
		return
	}
	result, err := store.GetLibraryProcessing(request.Context(), request.PathValue("libraryId"))
	if err != nil {
		writeLibraryOperationError(response, request, err, "Media processing status could not be loaded.")
		return
	}
	writeJSON(response, http.StatusOK, result)
}
