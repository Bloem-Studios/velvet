package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const clientDeviceClassHeader = "Velvet-Device-Class"

type ClientPolicyStore interface {
	UpsertClientPolicyScope(context.Context, string, string, string, storage.ClientPolicyPatch, int64) (storage.ClientPolicyScope, error)
	ListClientPolicyScopes(context.Context, string) ([]storage.ClientPolicyScope, error)
	ResolveClientPolicy(context.Context, storage.ClientPolicyContext) (storage.EffectiveClientPolicy, error)
	AuthorizeClientDownload(context.Context, string, string, string, string, int64, storage.EffectiveClientPolicy) error
}

type clientPolicyMutationRequest struct {
	ExpectedRevision int64                     `json:"expectedRevision"`
	Policy           storage.ClientPolicyPatch `json:"policy"`
}

type clientPolicyPreviewRequest struct {
	LibraryID     string   `json:"libraryId"`
	Roles         []string `json:"roles"`
	SubjectDigest string   `json:"subjectDigest"`
	DeviceClass   string   `json:"deviceClass"`
}

func (handler *Handler) effectiveClientPolicy(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireAuthorization(response, request, CommandReadCatalog)
	if !ok {
		return
	}
	policy, err := handler.resolveClientPolicy(request, principal, request.URL.Query().Get("libraryId"), request.URL.Query().Get("deviceClass"))
	if err != nil {
		writeAPIError(response, request, http.StatusServiceUnavailable, "client_policy_unavailable", "The effective client policy is unavailable.")
		return
	}
	policy.AccountID = PrincipalIdentityDigest(principal)
	response.Header().Set("Cache-Control", "private, max-age=300, must-revalidate")
	writeJSON(response, http.StatusOK, policy)
}

func (handler *Handler) listClientPolicyScopes(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAuthorization(response, request, CommandAdmin); !ok {
		return
	}
	items, err := handler.clientPolicies.ListClientPolicyScopes(request.Context(), handler.deployment.Mode)
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "client_policy_unavailable", "Client policy scopes could not be loaded.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

func (handler *Handler) updateClientPolicyScope(response http.ResponseWriter, request *http.Request) {
	principal, ok := handler.requireAuthorization(response, request, CommandAdmin)
	if !ok {
		return
	}
	var input clientPolicyMutationRequest
	if err := decodeJSONBody(response, request, &input); err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_client_policy", "The client policy is invalid.")
		return
	}
	result, err := handler.clientPolicies.UpsertClientPolicyScope(request.Context(), handler.deployment.Mode,
		request.PathValue("scopeKind"), request.PathValue("scopeId"), input.Policy, input.ExpectedRevision)
	if errors.Is(err, storage.ErrInvalidClientPolicy) {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_client_policy", "The client policy is invalid.")
		return
	}
	if errors.Is(err, storage.ErrClientPolicyConflict) {
		writeAPIError(response, request, http.StatusConflict, "client_policy_revision_conflict", "The client policy changed and must be reloaded.")
		return
	}
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "client_policy_update_failed", "The client policy could not be updated.")
		return
	}
	handler.recordAuthorizationAudit(request, principal, "client_policy.update."+result.Kind, "policy_revision_recorded")
	writeJSON(response, http.StatusOK, result)
}

func (handler *Handler) previewClientPolicy(response http.ResponseWriter, request *http.Request) {
	if _, ok := handler.requireAuthorization(response, request, CommandAdmin); !ok {
		return
	}
	var input clientPolicyPreviewRequest
	if err := json.NewDecoder(http.MaxBytesReader(response, request.Body, 32<<10)).Decode(&input); err != nil {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_client_policy_context", "The policy preview context is invalid.")
		return
	}
	policy, err := handler.clientPolicies.ResolveClientPolicy(request.Context(), storage.ClientPolicyContext{
		Environment: handler.deployment.Mode, LibraryID: strings.TrimSpace(input.LibraryID), Roles: input.Roles,
		SubjectDigest: strings.TrimSpace(input.SubjectDigest), DeviceClass: normalizeDeviceClass(input.DeviceClass)})
	if err != nil {
		writeAPIError(response, request, http.StatusInternalServerError, "client_policy_unavailable", "The effective client policy is unavailable.")
		return
	}
	writeJSON(response, http.StatusOK, policy)
}

func (handler *Handler) resolveClientPolicy(request *http.Request, principal Principal, libraryID, deviceClass string) (storage.EffectiveClientPolicy, error) {
	if deviceClass == "" {
		deviceClass = request.Header.Get(clientDeviceClassHeader)
	}
	return handler.clientPolicies.ResolveClientPolicy(request.Context(), storage.ClientPolicyContext{
		Environment: handler.deployment.Mode, LibraryID: strings.TrimSpace(libraryID), Roles: principal.Roles,
		SubjectDigest: storage.SubjectDigest(principal.Subject), DeviceClass: normalizeDeviceClass(deviceClass)})
}

func normalizeDeviceClass(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "web", "ios", "android", "macos", "tv", "xr", "protocol":
		return strings.ToLower(strings.TrimSpace(value))
	}
	return "unknown"
}

// clientPolicyDenied applies the policy capability a route's access class
// names, if any.
func (handler *Handler) clientPolicyDenied(request *http.Request, principal Principal, capability string) (bool, string) {
	if capability == "" {
		return false, ""
	}
	policy, err := handler.resolveClientPolicy(request, principal, requestLibraryID(request.URL.Path), "")
	if err != nil {
		return true, "client_policy_unavailable"
	}
	if capability == "images" && !policy.Rules.ImagesAllowed {
		return true, "images_disabled_by_policy"
	}
	if capability == "galleries" && (!policy.Rules.ImagesAllowed || !policy.Rules.GalleriesAllowed) {
		return true, "galleries_disabled_by_policy"
	}
	return false, ""
}

func requestLibraryID(requestPath string) string {
	parts := strings.Split(strings.Trim(requestPath, "/"), "/")
	if len(parts) >= 4 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "libraries" {
		return parts[3]
	}
	return ""
}
