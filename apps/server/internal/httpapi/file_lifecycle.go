package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/filelifecycle"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type physicalFileActionRequest struct {
	Confirmation       string `json:"confirmation"`
	TargetRelativePath string `json:"targetRelativePath,omitempty"`
}
type physicalFileActionResponse struct {
	ID         string    `json:"id"`
	LibraryID  string    `json:"libraryId"`
	SourceID   string    `json:"sourceId"`
	LocationID string    `json:"locationId"`
	BlobID     string    `json:"blobId"`
	Action     string    `json:"action"`
	Status     string    `json:"status"`
	ErrorCode  string    `json:"errorCode,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

func (handler *Handler) moveLibraryFile(response http.ResponseWriter, request *http.Request) {
	handler.executePhysicalFileAction(response, request, "move")
}
func (handler *Handler) trashLibraryFile(response http.ResponseWriter, request *http.Request) {
	handler.executePhysicalFileAction(response, request, "trash")
}
func (handler *Handler) recoverLibraryFile(response http.ResponseWriter, request *http.Request) {
	handler.executePhysicalFileAction(response, request, "recover")
}
func (handler *Handler) removeLibraryFileMetadata(response http.ResponseWriter, request *http.Request) {
	handler.executePhysicalFileAction(response, request, "remove_metadata")
}
func (handler *Handler) deleteLibraryFilePhysical(response http.ResponseWriter, request *http.Request) {
	handler.executePhysicalFileAction(response, request, "delete_physical")
}

func (handler *Handler) executePhysicalFileAction(response http.ResponseWriter, request *http.Request, action string) {
	principal, ok := handler.requireAuthorization(response, request, CommandManageCatalog)
	if !ok {
		return
	}
	var input physicalFileActionRequest
	if err := decodeJSONBody(response, request, &input); err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The request body is not valid.")
		return
	}
	digest := sha256.Sum256([]byte(principal.Subject))
	actor := hex.EncodeToString(digest[:])
	handler.recordAuthorizationAudit(request, principal, "file."+action+".attempted", "attempted")
	var operation storage.FileLifecycleOperation
	var err error
	libraryID := request.PathValue("libraryId")
	locationID := request.PathValue("locationId")
	switch action {
	case "move":
		operation, err = handler.fileLifecycle.Move(request.Context(), libraryID, locationID, input.TargetRelativePath, input.Confirmation, actor)
	case "trash":
		operation, err = handler.fileLifecycle.Trash(request.Context(), libraryID, locationID, input.Confirmation, actor)
	case "recover":
		operation, err = handler.fileLifecycle.Recover(request.Context(), libraryID, locationID, input.Confirmation, actor)
	case "remove_metadata":
		operation, err = handler.fileLifecycle.RemoveMetadata(request.Context(), libraryID, locationID, input.Confirmation, actor)
	case "delete_physical":
		operation, err = handler.fileLifecycle.DeletePhysical(request.Context(), libraryID, locationID, input.Confirmation, actor)
	}
	if err != nil {
		handler.recordAuthorizationAudit(request, principal, "file."+action+".failed", "failed")
		writePhysicalFileError(response, request, err)
		return
	}
	handler.recordAuthorizationAudit(request, principal, "file."+action+".completed", "completed")
	writeJSON(response, http.StatusOK, toPhysicalFileActionResponse(operation))
}

func toPhysicalFileActionResponse(operation storage.FileLifecycleOperation) physicalFileActionResponse {
	return physicalFileActionResponse{ID: operation.ID, LibraryID: operation.LibraryID, SourceID: operation.SourceID, LocationID: operation.LocationID, BlobID: operation.BlobID, Action: operation.Action, Status: operation.Status, ErrorCode: operation.ErrorCode, CreatedAt: operation.CreatedAt, UpdatedAt: operation.UpdatedAt}
}
func writePhysicalFileError(response http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrFileLifecycleNotFound):
		writeAPIError(response, request, http.StatusNotFound, "file_not_found", "The file location was not found.")
	case errors.Is(err, filelifecycle.ErrInvalidConfirmation), errors.Is(err, filelifecycle.ErrPathEscape):
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request", "The physical file request is not valid.")
	case errors.Is(err, filelifecycle.ErrReadOnly):
		writeAPIError(response, request, http.StatusConflict, "source_read_only", "The source is not approved for physical operations.")
	case errors.Is(err, filelifecycle.ErrCollision):
		writeAPIError(response, request, http.StatusConflict, "path_collision", "The target path already exists.")
	case errors.Is(err, filelifecycle.ErrSourceChanged):
		writeAPIError(response, request, http.StatusConflict, "source_changed", "The file changed after it was inventoried. Scan again before retrying.")
	case errors.Is(err, filelifecycle.ErrCrossDevice):
		writeAPIError(response, request, http.StatusUnprocessableEntity, "cross_device_move", "Cross-device moves are not supported.")
	case errors.Is(err, filelifecycle.ErrPermission):
		writeAPIError(response, request, http.StatusForbidden, "filesystem_permission_denied", "The operating system denied the physical operation.")
	default:
		message := "The physical file operation could not be completed."
		if errors.Is(err, context.Canceled) || strings.Contains(strings.ToLower(err.Error()), "cancel") {
			message = "The physical file operation was cancelled."
		}
		writeAPIError(response, request, http.StatusInternalServerError, "physical_operation_failed", message)
	}
}
