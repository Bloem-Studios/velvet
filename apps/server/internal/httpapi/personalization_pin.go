package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Velvet-Project/velvet-server/internal/gatewaypeer"
	"github.com/Velvet-Project/velvet-server/internal/personalizationpin"
)

// The personalization PIN is one deployment-wide value
// in Core configuration. Clients ask for it before switching personalization
// back on. It is a client deterrent, not an access boundary: nothing else in
// Core checks it.
//
// Incorrect attempts are budgeted per principal, the main control, and per
// direct client address. A verification reserves one attempt from the budgets
// before it compares, so concurrent guesses can never exceed them; a correct
// PIN returns its reservations, so successful verifications neither spend nor
// reset a budget. An attempt the address budget refuses still spends the
// principal's reservation: a principal that keeps trying against an exhausted
// address locks itself out instead of taking each refilled address slot.
//
// Requests from the configured Web gateway (VELVET_WEB_GATEWAY_PEERS) are not
// charged to the address budget: behind the gateway every browser shares its
// address, so one budget there would let a few principals lock every browser
// out. The gateway budgets verify attempts per browser address instead (its
// trust-proxy address). Native clients reaching Core directly keep the cap.
const (
	personalizationPINPrincipalFailures = 10
	personalizationPINAddressFailures   = 30
	personalizationPINFailureWindow     = 15 * time.Minute
	maxPersonalizationPINClients        = 10_000
	maxPersonalizationPINBody           = 1 << 10

	personalizationPINVerifyAction = "POST /api/v1/account/personalization-pin/verify"
)

type personalizationPINState struct {
	pin          personalizationpin.PIN
	attempts     *personalizationPINAttempts
	gatewayPeers *gatewaypeer.Set
}

func newPersonalizationPINState(pin personalizationpin.PIN, gatewayPeers *gatewaypeer.Set) personalizationPINState {
	return personalizationPINState{pin: pin, gatewayPeers: gatewayPeers, attempts: &personalizationPINAttempts{
		principals: newPrincipalRateLimiter(personalizationPINPrincipalFailures, personalizationPINFailureWindow,
			maxPersonalizationPINClients),
		addresses: newPrincipalRateLimiter(personalizationPINAddressFailures, personalizationPINFailureWindow,
			maxPersonalizationPINClients),
		notices: map[string]time.Time{},
	}}
}

type personalizationPINStatus struct {
	Required bool `json:"required"`
}

type personalizationPINVerification struct {
	Valid bool `json:"valid"`
}

type personalizationPINRequest struct {
	PIN *string `json:"pin"`
}

func (handler *Handler) getPersonalizationPINStatus(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	if _, authorized := handler.requireAuthorization(response, request, CommandReadCatalog); !authorized {
		return
	}
	writeJSON(response, http.StatusOK, personalizationPINStatus{Required: handler.personalizationPIN.pin.Configured()})
}

// verifyPersonalizationPIN never logs or echoes the request body.
func (handler *Handler) verifyPersonalizationPIN(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	principal, authorized := handler.requireAuthorization(response, request, CommandReadCatalog)
	if !authorized {
		return
	}
	state := handler.personalizationPIN
	if !state.pin.Configured() {
		writeAPIError(response, request, http.StatusConflict, "personalization_pin_not_configured",
			"No personalization PIN is configured on this server; switch personalization on without one.")
		return
	}
	candidate, ok := decodePersonalizationPIN(response, request)
	if !ok {
		writeAPIError(response, request, http.StatusBadRequest, "invalid_request",
			"The request must carry a PIN of 1 to 64 characters.")
		return
	}
	fromGateway := state.gatewayPeers.Contains(request.RemoteAddr)
	release, retryAfter, scope, admitted := state.attempts.reserve(PrincipalAdmissionKey(principal),
		anonymousAuditClientID(request.RemoteAddr), !fromGateway, time.Now())
	if !admitted {
		handler.noticePersonalizationPINLockout(request, principal, scope, retryAfter)
		response.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
		writeAPIError(response, request, http.StatusTooManyRequests, "personalization_pin_rate_limited",
			"Too many incorrect PINs; retry later.")
		return
	}
	valid := state.pin.Matches(candidate)
	if valid {
		release()
	}
	writeJSON(response, http.StatusOK, personalizationPINVerification{Valid: valid})
}

func decodePersonalizationPIN(response http.ResponseWriter, request *http.Request) (string, bool) {
	decoder := json.NewDecoder(http.MaxBytesReader(response, request.Body, maxPersonalizationPINBody))
	decoder.DisallowUnknownFields()
	var body personalizationPINRequest
	if err := decoder.Decode(&body); err != nil || body.PIN == nil {
		return "", false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return "", false
	}
	if length := utf8.RuneCountInString(*body.PIN); length < 1 || length > personalizationpin.MaxLength {
		return "", false
	}
	return *body.PIN, true
}

// noticePersonalizationPINLockout logs and audits a lockout once per budget
// and window, never the PIN or the client address.
func (handler *Handler) noticePersonalizationPINLockout(request *http.Request, principal Principal, scope string,
	retryAfter time.Duration) {
	key := scope + "\x00" + PrincipalAdmissionKey(principal)
	if scope == "client_address" {
		key = scope + "\x00" + anonymousAuditClientID(request.RemoteAddr)
	}
	if !handler.personalizationPIN.attempts.notice(key, time.Now()) {
		return
	}
	requestID, _ := request.Context().Value(requestIDContextKey{}).(string)
	slog.Warn("personalization PIN verification locked out", "request_id", requestID, "budget", scope,
		"retry_after_seconds", int(retryAfter.Seconds())+1)
	handler.recordAuthorizationAuditTarget(request, principal, personalizationPINVerifyAction, "locked_out",
		"budget:"+scope)
}

// personalizationPINAttempts holds the failed-attempt budgets and when each
// lockout was last noticed.
type personalizationPINAttempts struct {
	principals *principalRateLimiter
	addresses  *principalRateLimiter

	mu      sync.Mutex
	notices map[string]time.Time
}

// reserve spends one attempt from the principal's budget and, unless
// chargeAddress is false (the Web gateway peer), the address's. release
// returns what it spent after a correct PIN. When a budget is spent it names
// that budget and how long until an attempt is available; an address refusal
// keeps the principal's attempt spent.
func (attempts *personalizationPINAttempts) reserve(principalKey, addressKey string, chargeAddress bool,
	now time.Time) (release func(), retryAfter time.Duration, scope string, admitted bool) {
	if allowed, wait := attempts.principals.allow(principalKey, now); !allowed {
		return nil, wait, "principal", false
	}
	if !chargeAddress {
		return func() { attempts.principals.refund(principalKey) }, 0, "", true
	}
	if allowed, wait := attempts.addresses.allow(addressKey, now); !allowed {
		return nil, wait, "client_address", false
	}
	return func() {
		attempts.principals.refund(principalKey)
		attempts.addresses.refund(addressKey)
	}, 0, "", true
}

// notice reports whether a lockout of key is new: not already noticed within
// the failure window. The table stays bounded.
func (attempts *personalizationPINAttempts) notice(key string, now time.Time) bool {
	attempts.mu.Lock()
	defer attempts.mu.Unlock()
	if last, seen := attempts.notices[key]; seen && now.Sub(last) < personalizationPINFailureWindow {
		return false
	}
	if len(attempts.notices) >= maxPersonalizationPINClients {
		for noticed, last := range attempts.notices {
			if now.Sub(last) >= personalizationPINFailureWindow || len(attempts.notices) >= maxPersonalizationPINClients {
				delete(attempts.notices, noticed)
			}
		}
	}
	attempts.notices[key] = now
	return true
}
