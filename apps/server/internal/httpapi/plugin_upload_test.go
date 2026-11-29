package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

func TestManualPluginUploadRequiresAcknowledgementAndAcceptsLegacyPackage(t *testing.T) {
	registry, err := extensions.NewRegistry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Extensions: registry,
		Audit:      acceptingAuditStore{},
		Identity:   identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin", Roles: []string{"admin"}}},
	})
	payload, _ := signedExtensionPackage(t)
	for _, acknowledged := range []bool{false, true} {
		body, _ := json.Marshal(map[string]any{"package": json.RawMessage(payload), "acknowledgeUnlistedSource": acknowledged})
		request := httptest.NewRequest(http.MethodPost, "/api/v1/extensions", strings.NewReader(string(body)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.Routes().ServeHTTP(response, request)
		if !acknowledged {
			if response.Code != 400 || !strings.Contains(response.Body.String(), "extension_unlisted_source_acknowledgement_required") {
				t.Fatalf("unacknowledged upload: %d %s", response.Code, response.Body.String())
			}
		} else if response.Code != 201 || !strings.Contains(response.Body.String(), `"state":"awaiting_review"`) {
			t.Fatalf("legacy upload: %d %s", response.Code, response.Body.String())
		}
	}
}
