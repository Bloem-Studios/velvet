package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
)

// tmdbAuthenticationTransport answers TMDB's /authentication check as TMDB
// does and records what was sent.
type tmdbAuthenticationTransport struct{ requests []*http.Request }

func (transport *tmdbAuthenticationTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	transport.requests = append(transport.requests, request.Clone(request.Context()))
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"success":true,"status_code":1,"status_message":"Success."}`))}, nil
}

// A TMDB v3 API Key is tested and saved through the API like the
// API Read Access Token (older builds refused it with invalid_credential_format). It
// goes to TMDB as the api_key parameter, never a Bearer header, and neither a
// response nor the server log contains it. It catches the refusal coming
// back, the key sent the wrong way, or the value echoed. Two in-process
// requests plus one catalog fixture, well under a second.
func TestTMDBAPIKeyIsTestedAndSavedWithoutEchoingIt(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	database, library, _ := createHTTPCatalogFixture(t)
	vault, err := metadataservice.NewCredentialVault(database, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("create vault: %v", err)
	}
	transport := &tmdbAuthenticationTransport{}
	service := metadataservice.NewProviderSetupService(database, vault, &http.Client{Transport: transport})
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
		}},
		Audit:         database,
		Metadata:      database,
		MetadataSetup: service,
		Entities:      database,
	}).Routes()

	// A fake key in TMDB's v3 shape; never a real credential.
	const apiKey = "0123456789abcdef0123456789abcdef"
	body, err := json.Marshal(map[string]any{"provider": "tmdb", "apiKey": apiKey, "acceptTerms": true})
	if err != nil {
		t.Fatalf("encode setup: %v", err)
	}
	for path, status := range map[string]int{"/setup/test": http.StatusOK, "/setup": http.StatusCreated} {
		request := httptest.NewRequest(http.MethodPost,
			"/api/v1/libraries/"+library.ID+"/metadata/providers"+path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s status = %d, want %d; body = %s", path, response.Code, status, response.Body.String())
		}
		if strings.Contains(response.Body.String(), apiKey) {
			t.Fatalf("%s response echoed the key: %s", path, response.Body.String())
		}
	}
	if len(transport.requests) != 2 {
		t.Fatalf("setup sent %d requests to TMDB, want 2", len(transport.requests))
	}
	for _, sent := range transport.requests {
		if sent.URL.Query().Get("api_key") != apiKey || sent.Header.Get("Authorization") != "" {
			t.Fatalf("the key was not sent as TMDB's api_key parameter: %s %v", sent.URL.Redacted(), sent.Header)
		}
	}
	if strings.Contains(logs.String(), apiKey) {
		t.Fatalf("server log contains the key: %s", logs.String())
	}
	providers := performJSONRequest(t, handler, http.MethodGet,
		"/api/v1/libraries/"+library.ID+"/metadata/providers", nil, http.StatusOK)
	if items, _ := providers["items"].([]any); len(items) != 1 || strings.Contains(fmt.Sprint(items), apiKey) {
		t.Fatalf("the TMDB provider was not saved, or its listing shows the key: %#v", items)
	}
}

type failingSetupStub struct {
	metadataSetupServiceStub
	err error
}

func (service *failingSetupStub) TestCredential(context.Context, metadataservice.ProviderSetupRequest) error {
	return service.err
}

// A provider that refused the credential and one Core could not reach answer
// different codes, so clients can say which it was.
func TestCredentialTestFailuresHaveTheirOwnCodes(t *testing.T) {
	database, library, _ := createHTTPCatalogFixture(t)
	for _, example := range []struct {
		err    error
		status int
		code   string
	}{
		{metadataservice.ErrCredentialRejected, http.StatusBadGateway, "metadata_credentials_rejected"},
		{metadataservice.ErrProviderUnreachable, http.StatusBadGateway, "metadata_provider_unreachable"},
	} {
		handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: httpapi.Principal{
				Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin", Roles: []string{"admin"},
			}},
			Audit: database, Metadata: database, MetadataSetup: &failingSetupStub{err: example.err}, Entities: database,
		}).Routes()
		body := performJSONRequest(t, handler, http.MethodPost, "/api/v1/libraries/"+library.ID+"/metadata/providers/setup/test",
			map[string]any{"provider": "tmdb", "apiKey": "token"}, example.status)
		if apiErrorCode(body) != example.code {
			t.Fatalf("%v: %#v, want %s", example.err, body, example.code)
		}
	}
}
