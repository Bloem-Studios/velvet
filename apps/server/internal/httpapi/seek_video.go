package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// seekVideoRequester is the job service's bounded on-demand seek video request.
type seekVideoRequester interface {
	RequestSeekVideoFor(context.Context, jobservice.SeekVideoRequester, string, string) error
}

// requestSeekVideo asks for one rendition's seek video (the scrub preview a
// VR player shows) in the background seek video lane. A catalog reader may
// ask, within bounds: a submission rate per player credential
// and an outstanding quota per account and per server (see
// jobs.RequestSeekVideoFor). The request is idempotent per rendition, runs
// behind background admission, is retried automatically only under the
// presentation attempt limit, as for previews, and never waits.
func (handler *Handler) requestSeekVideo(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireAuthorization(response, request, CommandReadCatalogScene)
	if !ok {
		return
	}
	requester, ok := handler.jobs.(seekVideoRequester)
	if !ok || handler.jobs == nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "seek_video_unavailable",
			"Seek video generation is unavailable.")
		return
	}
	account := PrincipalIdentityDigest(principal)
	credential := account
	if principal.CredentialID != "" {
		credential = "credential:" + principal.CredentialID
	}
	err := requester.RequestSeekVideoFor(request.Context(), jobservice.SeekVideoRequester{Credential: credential,
		Account: account}, request.PathValue("sceneId"), request.PathValue("renditionId"))
	switch {
	case err == nil:
		response.WriteHeader(http.StatusAccepted)
	case errors.Is(err, jobservice.ErrSeekVideoQuota):
		response.Header().Set("Retry-After", strconv.Itoa(int(jobservice.SeekVideoSubmissionWindow.Seconds())))
		writeAPIError(response, request, http.StatusTooManyRequests, "seek_video_quota_exceeded",
			"Too many seek videos were requested; try again later.")
	case errors.Is(err, storage.ErrGeneratedAssetNotFound):
		writeAPIError(response, request, http.StatusNotFound, "media_not_found", "The scene rendition was not found.")
	case errors.Is(err, storage.ErrGeneratedAssetInvalid):
		writeAPIError(response, request, http.StatusConflict, "seek_video_unsupported",
			"This rendition cannot have a seek video.")
	default:
		writeAPIError(response, request, http.StatusServiceUnavailable, "seek_video_unavailable",
			"Seek video generation is unavailable.")
	}
}
