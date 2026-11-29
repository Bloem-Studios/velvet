package httpapi

import (
	"encoding/hex"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// serveRenditionMedia streams one rendition's original file inline, with
// byte ranges, for players that decode it directly (a VR player playing 8K
// without a transcode). It is playback, not a download: it needs a catalog
// read, an effective policy that allows original media and the stream
// rendition class, and a rendition within the policy's playback limits. It
// takes no download reservation and sends no attachment disposition.
func (handler *Handler) serveRenditionMedia(response http.ResponseWriter, request *http.Request) {
	principal, authorized := handler.requireAuthorization(response, request, CommandReadCatalog)
	if !authorized {
		return
	}
	location, err := handler.playbackSessions.ResolveRenditionOriginal(request.Context(),
		request.PathValue("sceneId"), request.PathValue("renditionId"))
	if errors.Is(err, storage.ErrPlaybackSessionNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "media_not_found", "Media content was not found.")
		return
	}
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Media could not be resolved.")
		return
	}
	policy, policyErr := handler.resolveClientPolicy(request, principal, location.LibraryID, "")
	if policyErr != nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "client_policy_unavailable",
			"The effective client policy is unavailable.")
		return
	}
	if !policy.Rules.OriginalMediaAllowed || !containsValue(policy.Rules.AllowedRenditionClasses, "stream") ||
		!containsValue(policy.Rules.AllowedRenditionClasses, "original") ||
		location.Width > policy.Rules.MaxPlaybackWidth || location.Height > policy.Rules.MaxPlaybackHeight ||
		location.Bitrate > policy.Rules.MaxPlaybackBitrate {
		writeAPIError(response, request, http.StatusForbidden, "original_media_denied_by_policy",
			"The effective server policy does not allow direct playback of this media.")
		return
	}
	response.Header().Set("Cache-Control", "private, no-store")
	response.Header().Set("Content-Disposition", "inline")
	if contentType := renditionMediaContentType(location.RelativePath); contentType != "" {
		response.Header().Set("Content-Type", contentType)
	}
	if value, err := hex.DecodeString(location.SHA256); err == nil && len(value) == 32 {
		response.Header().Set("ETag", `"`+location.SHA256+`"`)
	}
	handler.serveMedia(func() {
		handler.servePrivateRootFile(response, request, location.SourceRoot, location.RelativePath)
	})
}

func renditionMediaContentType(relativePath string) string {
	switch strings.ToLower(filepath.Ext(relativePath)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	}
	return ""
}
