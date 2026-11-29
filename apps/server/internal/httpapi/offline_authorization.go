package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/offlineauthorization"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func (handler *Handler) offlineAuthorizationContext(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireAuthorization(response, request, CommandDownloadOriginal)
	if !ok || refuseUserDeviceOffline(response, request, principal) {
		return
	}
	if handler.offlineAuthorization == nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "offline_authorization_unavailable", "Offline download authorization is unavailable.")
		return
	}
	response.Header().Set("Cache-Control", "private, no-store")
	writeJSON(response, http.StatusOK, handler.offlineAuthorization.Context(PrincipalIdentityDigest(principal), handler.deployment.Mode))
}

func (handler *Handler) issueOfflineAuthorization(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireAuthorization(response, request, CommandDownloadOriginal)
	if !ok || refuseUserDeviceOffline(response, request, principal) {
		return
	}
	if handler.offlineAuthorization == nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "offline_authorization_unavailable", "Offline download authorization is unavailable.")
		return
	}
	location, err := handler.playbackSessions.ResolveRenditionOriginal(request.Context(), request.PathValue("sceneId"), request.PathValue("renditionId"))
	if errors.Is(err, storage.ErrPlaybackSessionNotFound) {
		writeAPIError(response, request, http.StatusNotFound, "media_not_found", "Downloadable media was not found.")
		return
	}
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "internal_error", "Downloadable media could not be resolved.")
		return
	}
	policy, err := handler.resolveClientPolicy(request, principal, location.LibraryID, "")
	if err != nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "client_policy_unavailable", "Download policy is unavailable.")
		return
	}
	if !offlineMediaPermitted(policy, location) {
		writeAPIError(response, request, http.StatusForbidden, "offline_download_denied", "Server policy or content identity does not permit offline playback.")
		return
	}
	now := time.Now().UTC()
	if err := handler.clientPolicies.AuthorizeClientDownload(request.Context(), handler.deployment.Mode, PrincipalIdentityDigest(principal),
		location.LibraryID, downloadReservationID(request.PathValue("renditionId"), location.SHA256), location.SizeBytes, policy); err != nil {
		if errors.Is(err, storage.ErrClientPolicyDenied) {
			writeAPIError(response, request, http.StatusForbidden, "offline_download_denied", "The download exceeds the effective server limits.")
			return
		}
		writeAPIError(response, request, http.StatusServiceUnavailable, "client_policy_unavailable", "Download quota enforcement is unavailable.")
		return
	}
	lifetime := min(time.Duration(policy.Rules.DownloadRetentionHours)*time.Hour, offlineauthorization.MaximumLifetime)
	token, err := handler.offlineAuthorization.Issue(offlineauthorization.Claims{
		Subject: PrincipalIdentityDigest(principal), Environment: handler.deployment.Mode,
		LibraryID: location.LibraryID, SceneID: request.PathValue("sceneId"), EditionID: location.EditionID,
		PresentationID: location.PresentationID, RenditionID: request.PathValue("renditionId"),
		SHA256: location.SHA256, SizeBytes: location.SizeBytes, PolicyRevision: policy.Revision,
		Permissions: offlineauthorization.Permissions{Immersive: clientXRModeAllowed("immersive", policy.Rules),
			Passthrough: clientXRModeAllowed("passthrough", policy.Rules), MixedReality: clientXRModeAllowed("mixed_reality", policy.Rules)},
	}, now, lifetime)
	if err != nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "offline_authorization_unavailable", "Offline download authorization could not be issued.")
		return
	}
	response.Header().Set("Cache-Control", "private, no-store")
	writeJSON(response, http.StatusOK, map[string]any{"token": token, "expiresAt": now.Add(lifetime).Truncate(time.Second),
		"downloadPath": "/api/v1/scenes/" + request.PathValue("sceneId") + "/renditions/" + request.PathValue("renditionId") + "/original"})
}

// Quota follows content, not a mutable rendition row: old downloaded bytes remain
// authorized until their own grant expires when a rendition's content changes.
func downloadReservationID(renditionID, contentDigest string) string {
	if len(contentDigest) != 64 {
		return renditionID
	}
	sum := sha256.Sum256([]byte("velvet-download-v1\x00" + renditionID + "\x00" + contentDigest))
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	value := hex.EncodeToString(sum[:16])
	return value[:8] + "-" + value[8:12] + "-" + value[12:16] + "-" + value[16:20] + "-" + value[20:]
}

// refuseUserDeviceOffline refuses offline authorization to a media player
// acting for its owner: offline grants belong to the owner's native apps, and
// a player's downloads are original downloads under the owner's policy.
func refuseUserDeviceOffline(response http.ResponseWriter, request *http.Request, principal Principal) bool {
	if principal.Kind != PrincipalUserDevice {
		return false
	}
	writeAuthorizationError(response, request, ErrForbidden)
	return true
}
