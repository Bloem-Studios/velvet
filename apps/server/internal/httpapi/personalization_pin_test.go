package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/personalizationpin"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	pinStatusPath = "/api/v1/account/personalization-pin"
	pinVerifyPath = "/api/v1/account/personalization-pin/verify"
	testPIN       = "4826"
)

func newPINHandler(t *testing.T, pin string, gatewayPeers ...string) (http.Handler, *storage.Database) {
	t.Helper()
	var configured personalizationpin.PIN
	if pin != "" {
		var err error
		if configured, err = personalizationpin.New(pin); err != nil {
			t.Fatal(err)
		}
	}
	handler, database := newPerformanceHandler(t, true, func(deps *httpapi.Dependencies) {
		deps.PersonalizationPIN = configured
		deps.WebGatewayPeers = gatewayPeers
	})
	return handler.Routes(), database
}

func pinRequest(t *testing.T, routes http.Handler, method, target, token, remote, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if remote != "" {
		request.RemoteAddr = remote
	}
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, request)
	return response
}

func verifyPIN(t *testing.T, routes http.Handler, token, remote, pin string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"pin": pin})
	return pinRequest(t, routes, http.MethodPost, pinVerifyPath, token, remote, string(body))
}

func wantVerification(t *testing.T, response *httptest.ResponseRecorder, valid bool) {
	t.Helper()
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("verify: %d %v %s", response.Code, response.Header(), response.Body.String())
	}
	var body struct {
		Valid *bool `json:"valid"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Valid == nil || *body.Valid != valid {
		t.Fatalf("verify body %s, want valid=%t", response.Body.String(), valid)
	}
}

func wantAPIError(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body struct {
		Error struct {
			Code      string `json:"code"`
			RequestID string `json:"requestId"`
		} `json:"error"`
	}
	if response.Code != status || json.Unmarshal(response.Body.Bytes(), &body) != nil || body.Error.Code != code ||
		body.Error.RequestID == "" {
		t.Fatalf("got %d %s, want %d %s", response.Code, response.Body.String(), status, code)
	}
}

func TestPersonalizationPINStatusNeedsAReaderAndIsNeverCached(t *testing.T) {
	for pin, required := range map[string]bool{testPIN: true, "": false} {
		routes, _ := newPINHandler(t, pin)
		for _, token := range []string{"user", "device"} {
			response := pinRequest(t, routes, http.MethodGet, pinStatusPath, token, "", "")
			if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" ||
				strings.TrimSpace(response.Body.String()) != `{"required":`+strconv.FormatBool(required)+`}` {
				t.Fatalf("status as %s with pin %q: %d %v %s", token, pin, response.Code, response.Header(),
					response.Body.String())
			}
		}
		wantAPIError(t, pinRequest(t, routes, http.MethodGet, pinStatusPath, "", "", ""), http.StatusUnauthorized,
			"authentication_required")
		wantAPIError(t, pinRequest(t, routes, http.MethodGet, pinStatusPath, "scanner", "", ""), http.StatusForbidden,
			"command_forbidden")
	}
}

func TestVerifyPersonalizationPINAnswersValidOrInvalid(t *testing.T) {
	routes, _ := newPINHandler(t, testPIN)
	wantVerification(t, verifyPIN(t, routes, "user", "", testPIN), true)
	wantVerification(t, verifyPIN(t, routes, "user", "", " "+testPIN+" "), true)
	wantVerification(t, verifyPIN(t, routes, "device", "", testPIN), true)
	wantVerification(t, verifyPIN(t, routes, "user", "", "4827"), false)
	wantVerification(t, verifyPIN(t, routes, "user", "", strings.Repeat("4", 64)), false)

	wantAPIError(t, verifyPIN(t, routes, "", "", testPIN), http.StatusUnauthorized, "authentication_required")
	wantAPIError(t, verifyPIN(t, routes, "scanner", "", testPIN), http.StatusForbidden, "command_forbidden")
	unsupported := httptest.NewRequest(http.MethodPost, pinVerifyPath, strings.NewReader(`{"pin":"4826"}`))
	unsupported.Header.Set("Authorization", "Bearer user")
	unsupported.Header.Set("Velvet-API-Version", "v9")
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, unsupported)
	wantAPIError(t, response, http.StatusUpgradeRequired, "unsupported_api_version")
}

func TestVerifyPersonalizationPINWithoutAConfiguredPINIsAConflictNotAValidPIN(t *testing.T) {
	routes, _ := newPINHandler(t, "")
	for _, body := range []string{`{"pin":"anything"}`, `{"pin":""}`, `not json`} {
		response := pinRequest(t, routes, http.MethodPost, pinVerifyPath, "user", "", body)
		wantAPIError(t, response, http.StatusConflict, "personalization_pin_not_configured")
		if response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), "valid") {
			t.Fatalf("not configured: %v %s", response.Header(), response.Body.String())
		}
	}
	wantAPIError(t, verifyPIN(t, routes, "", "", "anything"), http.StatusUnauthorized, "authentication_required")
}

func TestVerifyPersonalizationPINRejectsMalformedRequestsWithoutSpendingTheBudget(t *testing.T) {
	routes, _ := newPINHandler(t, testPIN)
	malformed := []string{``, `{}`, `{"pin":""}`, `{"pin":null}`, `{"pin":4826}`, `{"pin":"` + strings.Repeat("1", 65) + `"}`,
		`{"pin":"4826","extra":true}`, `{"pin":"4826"}{"pin":"4826"}`, `{"pin":"` + strings.Repeat("1", 2048) + `"}`, `[]`}
	for range 3 {
		for _, body := range malformed {
			response := pinRequest(t, routes, http.MethodPost, pinVerifyPath, "user", "", body)
			wantAPIError(t, response, http.StatusBadRequest, "invalid_request")
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s: cacheable error", body)
			}
		}
	}
	for range 10 {
		wantVerification(t, verifyPIN(t, routes, "user", "", "0000"), false)
	}
}

func TestVerifyPersonalizationPINLocksAPrincipalOutAfterTenIncorrectPINs(t *testing.T) {
	routes, database := newPINHandler(t, testPIN)
	// Correct PINs spend nothing.
	for range 50 {
		wantVerification(t, verifyPIN(t, routes, "user", "", testPIN), true)
	}
	for range 9 {
		wantVerification(t, verifyPIN(t, routes, "user", "", "0000"), false)
	}
	// A correct PIN does not give back the attempts already spent.
	wantVerification(t, verifyPIN(t, routes, "user", "", testPIN), true)
	wantVerification(t, verifyPIN(t, routes, "user", "", "0000"), false)
	for _, pin := range []string{"0000", testPIN, "0000"} {
		response := verifyPIN(t, routes, "user", "", pin)
		wantAPIError(t, response, http.StatusTooManyRequests, "personalization_pin_rate_limited")
		retryAfter, err := strconv.Atoi(response.Header().Get("Retry-After"))
		if err != nil || retryAfter < 1 || retryAfter > 15*60 || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("locked out: %v", response.Header())
		}
		if strings.Contains(response.Body.String(), `"valid"`) {
			t.Fatalf("a locked-out attempt revealed its answer: %s", response.Body.String())
		}
	}
	// Another principal keeps its own budget; one issuer's subject is not another's.
	wantVerification(t, verifyPIN(t, routes, "user2", "", testPIN), true)

	events, err := database.ListAuthorizationAuditEvents(context.Background(), 200)
	if err != nil {
		t.Fatal(err)
	}
	var lockouts []storage.AuthorizationAuditEvent
	for _, event := range events {
		if event.Action == "POST /api/v1/account/personalization-pin/verify" {
			lockouts = append(lockouts, event)
		}
	}
	if len(lockouts) != 1 || lockouts[0].Outcome != "locked_out" || lockouts[0].Target != "budget:principal" ||
		lockouts[0].ActorRole != "user" || len(lockouts[0].ActorSubjectDigest) != 64 {
		t.Fatalf("lockout audit: %+v", lockouts)
	}
}

func TestVerifyPersonalizationPINBudgetsEachClientAddress(t *testing.T) {
	routes, _ := newPINHandler(t, testPIN)
	const shared, other = "192.0.2.10:5000", "198.51.100.7:5000"
	for _, token := range []string{"user", "user2", "admin"} {
		for range 10 {
			wantVerification(t, verifyPIN(t, routes, token, shared, "0000"), false)
		}
	}
	wantAPIError(t, verifyPIN(t, routes, "device", shared, testPIN), http.StatusTooManyRequests,
		"personalization_pin_rate_limited")
	// The refused attempt spent one from the principal's own budget: a principal that
	// keeps trying against an exhausted address locks itself out.
	for range 9 {
		wantVerification(t, verifyPIN(t, routes, "device", other, "0000"), false)
	}
	wantAPIError(t, verifyPIN(t, routes, "device", other, "0000"), http.StatusTooManyRequests,
		"personalization_pin_rate_limited")
	wantVerification(t, verifyPIN(t, routes, "issuer-a", other, testPIN), true)
}

// One principal cannot exhaust a shared direct address: its own budget stops it
// at 10 of the address's 30 attempts.
func TestVerifyPersonalizationPINOnePrincipalCannotExhaustASharedAddress(t *testing.T) {
	routes, _ := newPINHandler(t, testPIN)
	const shared = "192.0.2.10:5000"
	for range 10 {
		wantVerification(t, verifyPIN(t, routes, "user", shared, "0000"), false)
	}
	for range 25 {
		wantAPIError(t, verifyPIN(t, routes, "user", shared, "0000"), http.StatusTooManyRequests,
			"personalization_pin_rate_limited")
	}
	wantVerification(t, verifyPIN(t, routes, "user2", shared, testPIN), true)
	wantVerification(t, verifyPIN(t, routes, "admin", shared, "0000"), false)
}

// Behind the Web gateway every browser shares its address. Core does not charge
// that peer's address budget (the gateway budgets each browser address), so
// principals that spend their own budgets never lock other browsers out.
func TestVerifyPersonalizationPINDoesNotChargeTheWebGatewayAddress(t *testing.T) {
	const gateway, native = "10.89.0.4:51000", "203.0.113.20:6000"
	routes, _ := newPINHandler(t, testPIN, "10.89.0.4")
	for _, token := range []string{"user", "user2", "admin", "device"} {
		for range 10 {
			wantVerification(t, verifyPIN(t, routes, token, gateway, "0000"), false)
		}
		wantAPIError(t, verifyPIN(t, routes, token, gateway, testPIN), http.StatusTooManyRequests,
			"personalization_pin_rate_limited")
	}
	// Forty failures through the gateway, yet every other browser still verifies.
	wantVerification(t, verifyPIN(t, routes, "issuer-a", gateway, testPIN), true)
	wantVerification(t, verifyPIN(t, routes, "issuer-b", gateway, "0000"), false)

	// A client reaching Core directly keeps the per-address cap.
	direct, _ := newPINHandler(t, testPIN, "10.89.0.4")
	for _, token := range []string{"user", "user2", "admin"} {
		for range 10 {
			wantVerification(t, verifyPIN(t, direct, token, native, "0000"), false)
		}
	}
	wantAPIError(t, verifyPIN(t, direct, "issuer-a", native, testPIN), http.StatusTooManyRequests,
		"personalization_pin_rate_limited")
	wantVerification(t, verifyPIN(t, direct, "issuer-a", gateway, testPIN), true)
}

func TestInvalidWebGatewayPeersAreRejected(t *testing.T) {
	_, err := httpapi.New(httpapi.CompleteTestDependencies(t, httpapi.Dependencies{
		WebGatewayPeers: []string{"http://velvet-web"},
	}))
	if !errors.Is(err, httpapi.ErrInvalidDependencies) {
		t.Fatalf("New accepted an invalid gateway peer: %v", err)
	}
}

func TestVerifyPersonalizationPINNeverLogsThePIN(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	routes, _ := newPINHandler(t, testPIN)
	wantVerification(t, verifyPIN(t, routes, "user", "", testPIN), true)
	for range 10 {
		wantVerification(t, verifyPIN(t, routes, "user", "", "731905"), false)
	}
	wantAPIError(t, verifyPIN(t, routes, "user", "", "731905"), http.StatusTooManyRequests, "personalization_pin_rate_limited")
	pinRequest(t, routes, http.MethodPost, pinVerifyPath, "user", "", `{"pin":"731905","extra":"731905"}`)

	written := logs.String()
	if !strings.Contains(written, "personalization PIN verification locked out") {
		t.Fatalf("no lockout event was logged: %s", written)
	}
	for _, secret := range []string{testPIN, "731905"} {
		// A whole token only: random hex IDs and timestamps contain digit runs.
		if regexp.MustCompile(`(^|[^0-9A-Za-z])` + secret + `([^0-9A-Za-z]|$)`).MatchString(written) {
			t.Fatalf("the logs contain a PIN: %s", written)
		}
	}
}
