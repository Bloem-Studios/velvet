package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"time"
)

// largeUploadReadWindow bounds how long an administrator upload (extension
// packages, portable catalogs) may take to arrive. The server-wide read
// timeout stays short for every other request.
const largeUploadReadWindow = 15 * time.Minute

// clearDeliveryWriteDeadline lets a media delivery outlive the server-wide
// write timeout. Originals, HLS resources, and playback-grant media are bounded
// by the client connection rather than a fixed duration. net/http restores the
// default deadline for the next request on the connection.
func clearDeliveryWriteDeadline(response http.ResponseWriter, request *http.Request) {
	setConnectionDeadline(request, "clear delivery write deadline",
		http.NewResponseController(response).SetWriteDeadline(time.Time{}))
}

// extendLargeUploadDeadlines gives a large request body time to arrive and its
// processed result time to be written.
func extendLargeUploadDeadlines(response http.ResponseWriter, request *http.Request) {
	controller := http.NewResponseController(response)
	deadline := time.Now().Add(largeUploadReadWindow)
	setConnectionDeadline(request, "extend upload read deadline", controller.SetReadDeadline(deadline))
	setConnectionDeadline(request, "extend upload write deadline", controller.SetWriteDeadline(deadline))
}

func setConnectionDeadline(request *http.Request, operation string, err error) {
	if err == nil || errors.Is(err, http.ErrNotSupported) {
		return
	}
	requestID, _ := request.Context().Value(requestIDContextKey{}).(string)
	slog.Warn(operation, "request_id", requestID, "error", err)
}
