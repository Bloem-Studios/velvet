package httpapi_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/problemreports"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
	"golang.org/x/text/unicode/norm"
)

var problemReportPrincipals = headerPrincipalResolver{
	"alice":  {Kind: httpapi.PrincipalOIDCUser, Issuer: "https://issuer.example", Subject: "alice", Roles: []string{"user"}},
	"bob":    {Kind: httpapi.PrincipalOIDCUser, Issuer: "https://issuer.example", Subject: "bob", Roles: []string{"user"}},
	"admin":  {Kind: httpapi.PrincipalOIDCUser, Issuer: "https://issuer.example", Subject: "root", Roles: []string{"admin"}},
	"device": {Kind: httpapi.PrincipalDeviceToken, Subject: "bootstrap-device", Scopes: []string{"catalog:read"}},
	"player": {Kind: httpapi.PrincipalUserDevice, Issuer: "https://issuer.example", Subject: "alice",
		Roles: []string{"user"}, CredentialID: "credential-1"},
}

func newProblemReportHandler(t *testing.T, oidc bool) (http.Handler, *storage.Database) {
	t.Helper()
	database, err := storage.Open(context.Background(), storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return problemReportRoutesOn(t, database, oidc), database
}

func problemReportRoutesOn(t *testing.T, database *storage.Database, oidc bool) http.Handler {
	t.Helper()
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Audit: database, Identity: problemReportPrincipals,
		ProblemReports: database, ServerErrors: problemreports.NewErrorRing(), PlaybackSessions: database,
		Authentication: httpapi.AuthenticationCapabilities{OIDCConfigured: oidc}})
	return handler.Routes()
}

// problemReportPin is the account pin (expectedAccount) a client sends for
// token's account, as principalAccount computes it.
func problemReportPin(token string) string {
	principal := problemReportPrincipals[token]
	subject := "device\x00" + principal.Subject
	if principal.Kind != httpapi.PrincipalDeviceToken {
		subject = "oidc\x00" + principal.Issuer + "\x00" + principal.Subject
	}
	sum := sha256.Sum256([]byte(subject))
	return hex.EncodeToString(sum[:])
}

// problemReportCall sends as a client does: every send (create, chunk,
// finish, delete of a sent report) names the caller's own account.
func problemReportCall(t *testing.T, routes http.Handler, method, target, token string, body []byte,
	contentType string) *httptest.ResponseRecorder {
	t.Helper()
	send := strings.HasPrefix(target, "/api/v1/problem-reports") && target != "/api/v1/problem-reports/status" &&
		!(method == http.MethodGet)
	if send && token != "" {
		if method == http.MethodPost && target == "/api/v1/problem-reports" {
			var manifest map[string]any
			if json.Unmarshal(body, &manifest) == nil && manifest != nil {
				if _, named := manifest["expectedAccount"]; !named {
					manifest["expectedAccount"] = problemReportPin(token)
					body, _ = json.Marshal(manifest)
				}
			}
		} else if !strings.Contains(target, "expectedAccount=") {
			separator := "?"
			if strings.Contains(target, "?") {
				separator = "&"
			}
			target += separator + "expectedAccount=" + problemReportPin(token)
		}
	}
	return problemReportCallRaw(t, routes, method, target, token, body, contentType)
}

// problemReportCallRaw sends exactly what it is given.
func problemReportCallRaw(t *testing.T, routes http.Handler, method, target, token string, body []byte,
	contentType string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, bytes.NewReader(body))
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, request)
	return response
}

func decodeProblemReportJSON(t *testing.T, response *httptest.ResponseRecorder, value any) {
	t.Helper()
	if err := json.Unmarshal(response.Body.Bytes(), value); err != nil {
		t.Fatalf("decode %d %s: %v", response.Code, response.Body.String(), err)
	}
}

// sendProblemReport creates, uploads in chunks of chunk bytes, and finishes.
func sendProblemReport(t *testing.T, routes http.Handler, token, description string, parts map[string][]byte,
	chunk int) (*httptest.ResponseRecorder, string) {
	t.Helper()
	sizes := map[string]int{}
	for name, content := range parts {
		sizes[name] = len(content)
	}
	manifest, _ := json.Marshal(map[string]any{"description": description, "platform": "web", "appVersion": "2026.11.19",
		"parts": sizes})
	created := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports", token, manifest, "application/json")
	if created.Code != http.StatusCreated {
		return created, ""
	}
	var upload struct {
		ID            string `json:"id"`
		ReferenceCode string `json:"referenceCode"`
		ChunkBytes    int    `json:"chunkBytes"`
	}
	decodeProblemReportJSON(t, created, &upload)
	if upload.ChunkBytes != 768<<10 {
		t.Fatalf("chunkBytes = %d", upload.ChunkBytes)
	}
	for name, content := range parts {
		for offset := 0; offset < len(content); offset += chunk {
			end := min(len(content), offset+chunk)
			response := problemReportCall(t, routes, http.MethodPut,
				fmt.Sprintf("/api/v1/problem-reports/%s/parts/%s?offset=%d", upload.ID, name, offset), token,
				content[offset:end], "application/octet-stream")
			if response.Code != http.StatusOK {
				t.Fatalf("upload %s@%d: %d %s", name, offset, response.Code, response.Body.String())
			}
		}
	}
	finished := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports/"+upload.ID+"/finish", token,
		nil, "")
	return finished, upload.ID
}

func screenshotPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for x := range 40 {
		img.Set(x, x%30, color.RGBA{200, 10, 10, 255})
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

// leakingParts are what a buggy client might send: every secret the design
// names, un-redacted, in every text part and the description.
func leakingParts(t *testing.T) (string, map[string][]byte) {
	logs, _ := json.Marshal(map[string]any{"eventsVersion": 1, "entries": []map[string]any{
		{"time": "2026-11-19T10:00:00Z", "level": "error", "source": "api", "event": "api.request_failed",
			"message": "GET https://alice:hunter2@nas.example.com:8443/api/v1/scenes?api_key=k9 Authorization: Bearer leakedBearerToken123",
			"fields":  map[string]any{"status": 500, "route": "GET https://nas.example.com:8443/api/v1/scenes?api_key=k9"}},
		{"time": "2026-11-19T10:00:01Z", "level": "warn", "source": "console", "event": "console.warning",
			"message": "Cookie: velvet.sid=leakedCookieValue", "fields": map[string]any{"count": 1}},
		{"time": "2026-11-19T10:00:02Z", "level": "info", "event": "token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.c2lnbmF0dXJl from 192.168.7.20"},
	}})
	errorsPart, _ := json.Marshal(map[string]any{"entries": []map[string]any{
		{"time": "2026-11-19T10:00:03Z", "source": "server", "code": "pin_rejected", "message": "PIN 482913 for jane@example.com rejected",
			"requestId": "6f1c2a9e8b7d4c3f2e1d0c9b8a7f6e5d", "status": 401},
	}})
	device, _ := json.Marshal(map[string]any{"platform": "web", "appVersion": "2026.11.19", "browser": "Safari",
		"userAgent": "Mozilla/5.0 (Macintosh) host media.example.org"})
	return "It froze at /Users/jane/Movies on my-nas.local after code abcd-efgh-jkmn", map[string][]byte{
		"logs": logs, "errors": errorsPart, "device": device, "screenshot": screenshotPNG(t)}
}

var leakedSecrets = []string{"hunter2", "alice:", "nas.example.com", "8443", "api_key", "k9", "leakedBearerToken123",
	"leakedCookieValue", "eyJhbGciOiJIUzI1NiJ9", "192.168.7.20", "482913", "jane@example.com", "media.example.org",
	"/Users/jane", "my-nas.local", "abcd-efgh-jkmn"}

func TestProblemReportServerDropsWhatAClientLeakedAndCountsIt(t *testing.T) {
	routes, database := newProblemReportHandler(t, true)
	description, parts := leakingParts(t)
	finished, reportID := sendProblemReport(t, routes, "alice", description, parts, 768<<10)
	if finished.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
	var receipt struct {
		ReferenceCode    string   `json:"referenceCode"`
		Parts            []string `json:"parts"`
		ServerRedactions int      `json:"serverRedactions"`
	}
	decodeProblemReportJSON(t, finished, &receipt)
	if receipt.ServerRedactions < 10 || len(receipt.Parts) != 4 || !strings.HasPrefix(receipt.ReferenceCode, "VLV-") {
		t.Fatalf("receipt = %+v", receipt)
	}
	// Nothing an administrator can read or download holds a secret.
	report, err := database.GetProblemReport(context.Background(), reportID)
	if err != nil {
		t.Fatal(err)
	}
	stored := report.Description + report.SnapshotJSON
	for _, part := range []string{"logs", "errors", "device", "screenshot"} {
		content, err := database.ProblemReportPartContent(context.Background(), reportID, part)
		if err != nil {
			t.Fatalf("%s: %v", part, err)
		}
		stored += string(content.Content)
	}
	download := problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports/"+reportID+"/download", "admin", nil, "")
	if download.Code != http.StatusOK || download.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("download: %d %s", download.Code, download.Body.String())
	}
	archive, err := zip.NewReader(bytes.NewReader(download.Body.Bytes()), int64(download.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range archive.File {
		handle, _ := file.Open()
		content, _ := io.ReadAll(handle)
		_ = handle.Close()
		stored += string(content)
	}
	for _, secret := range leakedSecrets {
		if strings.Contains(stored, secret) {
			t.Errorf("stored or downloaded report still contains %q", secret)
		}
	}
	// A request id Core never issued to the sender names nothing on the
	// server and is dropped (an issued one stays: see
	// TestAClientChosenRequestIDNeverReachesAReport).
	if strings.Contains(stored, "6f1c2a9e8b7d4c3f2e1d0c9b8a7f6e5d") {
		t.Error("a request id Core never issued was kept")
	}
	if report.OwnerDigest == "" || strings.Contains(stored, "alice") {
		t.Error("the report names its sender")
	}
}

func TestProblemReportChunksLargePartsAndResumesAtTheReceivedOffset(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	entries := make([]map[string]any, 0, 1800)
	for index := range 1800 {
		entries = append(entries, map[string]any{"level": "info", "event": "tick", "message": strings.Repeat("x", 450) + strconv.Itoa(index)})
	}
	logs, _ := json.Marshal(map[string]any{"entries": entries})
	if len(logs) <= 768<<10 {
		t.Fatalf("fixture is only %d bytes", len(logs))
	}
	manifest, _ := json.Marshal(map[string]any{"platform": "web", "parts": map[string]int{"logs": len(logs)}})
	created := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports", "alice", manifest, "application/json")
	var upload struct{ ID string }
	decodeProblemReportJSON(t, created, &upload)
	put := func(offset, end int) *httptest.ResponseRecorder {
		return problemReportCall(t, routes, http.MethodPut,
			fmt.Sprintf("/api/v1/problem-reports/%s/parts/logs?offset=%d", upload.ID, offset), "alice",
			logs[offset:end], "application/octet-stream")
	}
	if response := put(0, 768<<10); response.Code != http.StatusOK {
		t.Fatalf("first chunk: %d %s", response.Code, response.Body.String())
	}
	tooLarge := problemReportCall(t, routes, http.MethodPut,
		fmt.Sprintf("/api/v1/problem-reports/%s/parts/logs?offset=%d", upload.ID, 768<<10), "alice",
		bytes.Repeat([]byte("y"), 768<<10+1), "application/octet-stream")
	if tooLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized chunk: %d", tooLarge.Code)
	}
	gap := put(768<<10+5, len(logs))
	var conflict struct {
		Error struct {
			Code    string
			Details struct {
				ReceivedBytes int64 `json:"receivedBytes"`
			}
		}
	}
	decodeProblemReportJSON(t, gap, &conflict)
	if gap.Code != http.StatusConflict || conflict.Error.Code != "problem_report_offset_mismatch" ||
		conflict.Error.Details.ReceivedBytes != 768<<10 {
		t.Fatalf("gap: %d %s", gap.Code, gap.Body.String())
	}
	early := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports/"+upload.ID+"/finish", "alice", nil, "")
	if early.Code != http.StatusConflict {
		t.Fatalf("finishing early: %d", early.Code)
	}
	if response := put(768<<10, len(logs)); response.Code != http.StatusOK {
		t.Fatalf("last chunk: %d %s", response.Code, response.Body.String())
	}
	wrongType := problemReportCall(t, routes, http.MethodPut,
		fmt.Sprintf("/api/v1/problem-reports/%s/parts/logs?offset=0", upload.ID), "alice", []byte("{}"), "application/json")
	if wrongType.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("JSON chunk: %d", wrongType.Code)
	}
	finished := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports/"+upload.ID+"/finish", "alice", nil, "")
	if finished.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
}

func TestProblemReportsAreTheSendersOwnAndOnlyAdministratorsReadThem(t *testing.T) {
	routes, database := newProblemReportHandler(t, true)
	device, _ := json.Marshal(map[string]any{"platform": "web"})
	finished, reportID := sendProblemReport(t, routes, "alice", "first", map[string][]byte{"device": device}, 768<<10)
	if finished.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
	var receipt struct{ ReferenceCode string }
	decodeProblemReportJSON(t, finished, &receipt)
	// The sender lists it; someone else does not, and cannot delete it.
	var own struct {
		Reports []struct{ ReferenceCode string }
	}
	decodeProblemReportJSON(t, problemReportCall(t, routes, http.MethodGet, "/api/v1/problem-reports", "alice", nil, ""), &own)
	if len(own.Reports) != 1 || own.Reports[0].ReferenceCode != receipt.ReferenceCode {
		t.Fatalf("alice's list = %+v", own)
	}
	decodeProblemReportJSON(t, problemReportCall(t, routes, http.MethodGet, "/api/v1/problem-reports", "bob", nil, ""), &own)
	if len(own.Reports) != 0 {
		t.Fatalf("bob sees %+v", own)
	}
	if response := problemReportCall(t, routes, http.MethodDelete, "/api/v1/problem-reports/"+receipt.ReferenceCode, "bob", nil, ""); response.Code != http.StatusNotFound {
		t.Fatalf("bob deleting alice's report: %d", response.Code)
	}
	// Only administrators read, download and delete.
	for _, target := range []string{"/api/v1/admin/problem-reports", "/api/v1/admin/problem-reports/" + reportID,
		"/api/v1/admin/problem-reports/" + reportID + "/parts/device", "/api/v1/admin/problem-reports/" + reportID + "/download",
		"/api/v1/admin/problem-reports/settings"} {
		if response := problemReportCall(t, routes, http.MethodGet, target, "alice", nil, ""); response.Code != http.StatusForbidden {
			t.Errorf("a user read %s: %d", target, response.Code)
		}
	}
	var page struct {
		Reports []struct {
			ID, Account, ReferenceCode string
		}
		Usage map[string]int64
	}
	decodeProblemReportJSON(t, problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports", "admin", nil, ""), &page)
	if len(page.Reports) != 1 || page.Reports[0].ID != reportID || len(page.Reports[0].Account) != 12 || page.Usage["reports"] != 1 {
		t.Fatalf("admin list = %+v", page)
	}
	detail := problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports/"+reportID, "admin", nil, "")
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"description":"first"`) ||
		strings.Contains(detail.Body.String(), "alice") {
		t.Fatalf("detail: %d %s", detail.Code, detail.Body.String())
	}
	part := problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports/"+reportID+"/parts/device", "admin", nil, "")
	if part.Code != http.StatusOK || part.Header().Get("Content-Type") != "application/json" || part.Body.String() != `{"platform":"web"}` {
		t.Fatalf("part: %d %s %s", part.Code, part.Header().Get("Content-Type"), part.Body.String())
	}
	if response := problemReportCall(t, routes, http.MethodDelete, "/api/v1/admin/problem-reports/"+reportID, "admin", nil, ""); response.Code != http.StatusNoContent {
		t.Fatalf("admin delete: %d", response.Code)
	}
	if response := problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports/"+reportID, "admin", nil, ""); response.Code != http.StatusNotFound {
		t.Fatalf("deleted report: %d", response.Code)
	}
	events, err := database.ListAuthorizationAuditEvents(context.Background(), 200)
	if err != nil {
		t.Fatal(err)
	}
	audited := map[string]bool{}
	for _, event := range events {
		if event.Target == reportID {
			audited[event.Action] = true
		}
	}
	for _, action := range []string{"problem_report.read", "problem_report.read_part", "problem_report.delete"} {
		if !audited[action] {
			t.Errorf("no %s audit event (have %v)", action, audited)
		}
	}
}

func TestProblemReportSendersAreSignedInPeopleNotPlayers(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	status := func(token string) (int, string) {
		response := problemReportCall(t, routes, http.MethodGet, "/api/v1/problem-reports/status", token, nil, "")
		var body struct {
			Enabled bool
			Reason  string
		}
		decodeProblemReportJSON(t, response, &body)
		return response.Code, body.Reason
	}
	if code, reason := status("alice"); code != http.StatusOK || reason != "" {
		t.Fatalf("alice status: %d %q", code, reason)
	}
	// A media player credential and, with OIDC configured, a device token
	// may not send.
	for _, token := range []string{"player", "device"} {
		if code, reason := status(token); code != http.StatusOK || reason != "not_permitted" {
			t.Errorf("%s status: %d %q", token, code, reason)
		}
		response, _ := sendProblemReport(t, routes, token, "x", map[string][]byte{"device": []byte(`{}`)}, 768<<10)
		if response.Code != http.StatusForbidden {
			t.Errorf("%s sent a report: %d", token, response.Code)
		}
	}
	if response := problemReportCall(t, routes, http.MethodGet, "/api/v1/problem-reports/status", "", nil, ""); response.Code != http.StatusUnauthorized {
		t.Errorf("anonymous status: %d", response.Code)
	}
	// Without OIDC the app's device token is the person's sign-in.
	withoutOIDC, _ := newProblemReportHandler(t, false)
	response, _ := sendProblemReport(t, withoutOIDC, "device", "x", map[string][]byte{"device": []byte(`{}`)}, 768<<10)
	if response.Code != http.StatusOK {
		t.Errorf("device token without OIDC: %d %s", response.Code, response.Body.String())
	}
}

func TestProblemReportSettingsTurnReportsOffAndBoundRetention(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	put := func(body string) *httptest.ResponseRecorder {
		return problemReportCall(t, routes, http.MethodPut, "/api/v1/admin/problem-reports/settings", "admin", []byte(body), "application/json")
	}
	if response := put(`{"enabled":true,"retentionDays":91,"maxReportsPerAccount":20,"maxTotalBytes":524288000}`); response.Code != http.StatusBadRequest {
		t.Fatalf("91 days: %d", response.Code)
	}
	if response := put(`{"enabled":false,"retentionDays":3,"maxReportsPerAccount":20,"maxTotalBytes":524288000}`); response.Code != http.StatusOK {
		t.Fatalf("turn off: %d %s", response.Code, response.Body.String())
	}
	response := problemReportCall(t, routes, http.MethodGet, "/api/v1/problem-reports/status", "alice", nil, "")
	if !strings.Contains(response.Body.String(), `"enabled":false`) || !strings.Contains(response.Body.String(), `"reason":"turned_off"`) {
		t.Fatalf("status = %s", response.Body.String())
	}
	created, _ := sendProblemReport(t, routes, "alice", "x", map[string][]byte{"device": []byte(`{}`)}, 768<<10)
	if created.Code != http.StatusForbidden || !strings.Contains(created.Body.String(), "problem_reports_disabled") {
		t.Fatalf("create while off: %d %s", created.Code, created.Body.String())
	}
}

func TestProblemReportsAreRateLimitedPerAccount(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	for index := range 5 {
		response, _ := sendProblemReport(t, routes, "alice", "n"+strconv.Itoa(index), map[string][]byte{"device": []byte(`{}`)}, 768<<10)
		if response.Code != http.StatusOK {
			t.Fatalf("report %d: %d %s", index, response.Code, response.Body.String())
		}
	}
	refused, _ := sendProblemReport(t, routes, "alice", "sixth", map[string][]byte{"device": []byte(`{}`)}, 768<<10)
	if refused.Code != http.StatusTooManyRequests || refused.Header().Get("Retry-After") == "" ||
		!strings.Contains(refused.Body.String(), "problem_report_rate_limited") {
		t.Fatalf("sixth: %d %s", refused.Code, refused.Body.String())
	}
	if response, _ := sendProblemReport(t, routes, "bob", "mine", map[string][]byte{"device": []byte(`{}`)}, 768<<10); response.Code != http.StatusOK {
		t.Fatalf("another account is limited too: %d", response.Code)
	}
}

func TestProblemReportSnapshotCarriesTheSendersRecentServerErrors(t *testing.T) {
	routes, database := newProblemReportHandler(t, true)
	// Two failing requests: alice's and bob's.
	mine := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports/0195f3a2-1111-7000-8000-000000000001/finish", "alice", nil, "")
	if mine.Code != http.StatusNotFound {
		t.Fatalf("setup: %d", mine.Code)
	}
	problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports", "bob", nil, "")
	playback, _ := json.Marshal(map[string]any{"current": map[string]any{"sessionId": "0195f3a2-2222-7000-8000-000000000002", "sceneId": "scene-1"}})
	finished, reportID := sendProblemReport(t, routes, "alice", "", map[string][]byte{"playback": playback}, 768<<10)
	if finished.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
	report, err := database.GetProblemReport(context.Background(), reportID)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot problemreports.Snapshot
	if err := json.Unmarshal([]byte(report.SnapshotJSON), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.ServerErrors) != 1 || snapshot.ServerErrors[0].Code != "problem_report_not_found" ||
		snapshot.ServerErrors[0].Route != "POST /api/v1/problem-reports/{reportId}/finish" ||
		snapshot.ServerErrors[0].RequestID != mine.Header().Get("Velvet-Diagnostic-ID") {
		t.Fatalf("server errors = %+v", snapshot.ServerErrors)
	}
	if snapshot.Server == nil || snapshot.Jobs == nil {
		t.Fatalf("snapshot sections missing: %+v", snapshot)
	}
	// The named session is not alice's (it does not exist): the snapshot names
	// no session, and the stored part keeps neither its id nor its scene.
	if len(snapshot.Sessions) != 0 {
		t.Fatalf("sessions = %+v", snapshot.Sessions)
	}
	stored, err := database.ProblemReportPartContent(context.Background(), reportID, "playback")
	if err != nil || strings.Contains(string(stored.Content), "0195f3a2-2222") || strings.Contains(string(stored.Content), "scene-1") {
		t.Fatalf("stored playback = %s, %v", stored.Content, err)
	}
}

func TestProblemReportRefusesUnknownPartsAndOversizedManifests(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	for name, body := range map[string]string{
		"unknown part":    `{"platform":"web","parts":{"cookies":10}}`,
		"nothing at all":  `{"platform":"web","parts":{}}`,
		"text too large":  `{"platform":"web","parts":{"logs":1048577}}`,
		"unknown field":   `{"platform":"web","parts":{"logs":1},"email":"x"}`,
		"unknown client":  `{"platform":"fridge","parts":{"logs":1}}`,
		"long manifest":   `{"platform":"web","parts":{"logs":1},"description":"` + strings.Repeat("a", 70<<10) + `"}`,
		"too much detail": `{"platform":"web","parts":{"logs":1},"description":"` + strings.Repeat("é", 2001) + `"}`,
	} {
		response := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports", "alice", []byte(body), "application/json")
		if response.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, response.Code, response.Body.String())
		}
	}
	// A part that fails its checks is left out; the rest of the report stays.
	finished, _ := sendProblemReport(t, routes, "alice", "kept", map[string][]byte{
		"device": []byte(`{"platform":"web"}`), "logs": []byte(`["not an object"]`), "screenshot": []byte("not an image")}, 768<<10)
	var receipt struct {
		Parts, DroppedParts []string
	}
	decodeProblemReportJSON(t, finished, &receipt)
	if finished.Code != http.StatusOK || len(receipt.Parts) != 1 || len(receipt.DroppedParts) != 2 {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
}

// Without a store the feature answers one stable "unavailable", and clients
// hide "Report a problem".
func TestProblemReportsWithoutAStoreAreUnavailable(t *testing.T) {
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: problemReportPrincipals}).Routes()
	status := problemReportCall(t, routes, http.MethodGet, "/api/v1/problem-reports/status", "alice", nil, "")
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"reason":"unavailable"`) ||
		!strings.Contains(status.Body.String(), `"enabled":false`) {
		t.Fatalf("status: %d %s", status.Code, status.Body.String())
	}
	created := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports", "alice",
		[]byte(`{"platform":"web","parts":{"device":2}}`), "application/json")
	if created.Code != http.StatusServiceUnavailable || !strings.Contains(created.Body.String(), "problem_reports_unavailable") {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
}

// A person may switch every part off and send only what happened.
func TestProblemReportMaySendOnlyADescription(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	finished, _ := sendProblemReport(t, routes, "alice", "Playback froze on every scene tonight", map[string][]byte{}, 768<<10)
	var receipt struct{ Parts []string }
	decodeProblemReportJSON(t, finished, &receipt)
	if finished.Code != http.StatusOK || len(receipt.Parts) != 0 {
		t.Fatalf("description only: %d %s", finished.Code, finished.Body.String())
	}
}

// A report names the sender's own playback session and its scene, and never
// another account's, whatever ids the client sends.
func TestProblemReportKeepsOnlyTheSendersOwnPlaybackSessions(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	routes := problemReportRoutesOn(t, database, true)
	graph, err := database.GetCanonicalSceneGraph(ctx, scene.ID)
	if err != nil {
		t.Fatal(err)
	}
	edition := graph.Editions[0]
	presentation := edition.Presentations[0]
	rendition := presentation.Renditions[0]
	session := func(owner httpapi.Principal) storage.PlaybackSession {
		created, err := database.CreatePlaybackSession(ctx, storage.CreatePlaybackSessionParams{
			LibraryID: library.ID, SceneID: scene.ID, EditionID: edition.Edition.ID,
			PresentationID: presentation.Presentation.ID, RenditionID: rendition.Rendition.ID,
			BlobID: rendition.Rendition.BlobID, SelectedLocationID: rendition.Availability.AvailableLocations[0].ID,
			OwnerSubjectDigest: httpapi.PrincipalIdentityDigest(owner), Intent: "transcode", Executor: "vaapi",
			ExecutorDevice: "/dev/dri/renderD128", Lifetime: 6 * time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	mine, theirs := session(problemReportPrincipals["alice"]), session(problemReportPrincipals["bob"])
	playback, _ := json.Marshal(map[string]any{
		"current":        map[string]any{"sessionId": mine.ID, "sceneId": scene.ID, "playerState": "failed"},
		"recentSessions": []any{map[string]any{"sessionId": theirs.ID, "sceneId": scene.ID, "intent": "transcode"}},
	})
	finished, reportID := sendProblemReport(t, routes, "alice", "", map[string][]byte{"playback": playback}, 768<<10)
	if finished.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
	report, err := database.GetProblemReport(ctx, reportID)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot problemreports.Snapshot
	_ = json.Unmarshal([]byte(report.SnapshotJSON), &snapshot)
	if len(snapshot.Sessions) != 1 || snapshot.Sessions[0].SessionID != mine.ID || !snapshot.Sessions[0].Found ||
		snapshot.Sessions[0].Executor != "vaapi" || snapshot.Sessions[0].ExecutorDevice != "vaapi#0" {
		t.Fatalf("sessions = %+v", snapshot.Sessions)
	}
	stored, err := database.ProblemReportPartContent(ctx, reportID, "playback")
	if err != nil {
		t.Fatal(err)
	}
	text := string(stored.Content)
	if !strings.Contains(text, mine.ID) || strings.Contains(text, theirs.ID) || strings.Count(text, scene.ID) != 1 {
		t.Fatalf("stored playback = %s", text)
	}
}

// Sizes are bounded one by one before they are added: two huge parts cannot
// wrap the sum below the limit.
func TestProblemReportManifestSizesCannotOverflow(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	body := `{"platform":"web","parts":{"logs":9223372036854775807,"errors":9223372036854775807}}`
	if response := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports", "alice", []byte(body),
		"application/json"); response.Code != http.StatusBadRequest {
		t.Fatalf("overflowing manifest: %d %s", response.Code, response.Body.String())
	}
}

// Every answer names the account it was made for; the stored owner and the
// administrator's label are keyed pseudonyms no stored digest computes.
func TestProblemReportAnswersNameTheirAccountAndOwnersArePseudonymous(t *testing.T) {
	routes, database := newProblemReportHandler(t, true)
	finished, reportID := sendProblemReport(t, routes, "alice", "x", map[string][]byte{"device": []byte(`{}`)}, 768<<10)
	if finished.Code != http.StatusOK || finished.Header().Get(httpapi.AccountHeader) == "" {
		t.Fatalf("finish: %d, account %q", finished.Code, finished.Header().Get(httpapi.AccountHeader))
	}
	for _, call := range []struct{ target, token string }{
		{"/api/v1/problem-reports", "alice"}, {"/api/v1/problem-reports/status", "alice"},
		{"/api/v1/admin/problem-reports", "admin"}, {"/api/v1/admin/problem-reports/" + reportID, "admin"},
	} {
		response := problemReportCall(t, routes, http.MethodGet, call.target, call.token, nil, "")
		if response.Code != http.StatusOK || response.Header().Get(httpapi.AccountHeader) == "" {
			t.Errorf("%s: %d, account %q", call.target, response.Code, response.Header().Get(httpapi.AccountHeader))
		}
	}
	if alice, admin := problemReportCall(t, routes, http.MethodGet, "/api/v1/problem-reports", "alice", nil, ""),
		problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports", "admin", nil, ""); alice.Header().Get(httpapi.AccountHeader) == admin.Header().Get(httpapi.AccountHeader) {
		t.Error("two accounts' answers name the same account")
	}
	report, err := database.GetProblemReport(context.Background(), reportID)
	if err != nil {
		t.Fatal(err)
	}
	digest := httpapi.PrincipalIdentityDigest(problemReportPrincipals["alice"])
	if report.OwnerDigest == digest || report.OwnerDigest == storage.SubjectDigest(digest) {
		t.Fatal("the stored owner is the principal digest other tables hold")
	}
	var page struct{ Reports []struct{ Account string } }
	decodeProblemReportJSON(t, problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports", "admin", nil, ""), &page)
	unkeyed := sha256.Sum256([]byte("velvet-problem-report-account\x00" + digest))
	if len(page.Reports) != 1 || page.Reports[0].Account == hex.EncodeToString(unkeyed[:6]) ||
		strings.HasPrefix(digest, page.Reports[0].Account) || strings.HasPrefix(report.OwnerDigest, page.Reports[0].Account) {
		t.Fatalf("label %+v is computable without the key", page.Reports)
	}
}

// A finish whose answer was lost, sent again, gets the same receipt; one
// byte chunks are refused; and the largest page is served.
func TestProblemReportRetriedFinishShortChunksAndTheLargestPage(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	finished, reportID := sendProblemReport(t, routes, "alice", "x", map[string][]byte{"device": []byte(`{}`)}, 768<<10)
	var first, again struct{ ReferenceCode string }
	decodeProblemReportJSON(t, finished, &first)
	retried := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports/"+reportID+"/finish", "alice", nil, "")
	decodeProblemReportJSON(t, retried, &again)
	if retried.Code != http.StatusOK || again.ReferenceCode != first.ReferenceCode {
		t.Fatalf("retried finish: %d %s", retried.Code, retried.Body.String())
	}
	manifest, _ := json.Marshal(map[string]any{"platform": "web", "parts": map[string]int{"logs": 1 << 20}})
	created := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports", "bob", manifest, "application/json")
	var upload struct{ ID string }
	decodeProblemReportJSON(t, created, &upload)
	short := problemReportCall(t, routes, http.MethodPut, "/api/v1/problem-reports/"+upload.ID+"/parts/logs?offset=0",
		"bob", []byte("x"), "application/octet-stream")
	if short.Code != http.StatusBadRequest || !strings.Contains(short.Body.String(), "problem_report_chunk_size") {
		t.Fatalf("one-byte chunk: %d %s", short.Code, short.Body.String())
	}
	if page := problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports?limit=200", "admin", nil, ""); page.Code != http.StatusOK {
		t.Fatalf("limit=200: %d %s", page.Code, page.Body.String())
	}
}

// A draft belongs to the account that wrote it: a send pinned to another
// account (the cookie switched in another tab) writes nothing at all.
func TestProblemReportSendsAreRefusedForAnotherAccountBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()
	routes, database := newProblemReportHandler(t, true)
	manifest := func(pin any) []byte {
		body := map[string]any{"description": "Alice's description", "platform": "web", "parts": map[string]int{"logs": 2}}
		if pin != nil {
			body["expectedAccount"] = pin
		}
		encoded, _ := json.Marshal(body)
		return encoded
	}
	// Bob's cookie now, Alice's draft.
	if response := problemReportCallRaw(t, routes, http.MethodPost, "/api/v1/problem-reports", "bob",
		manifest(problemReportPin("alice")), "application/json"); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "account_mismatch") {
		t.Fatalf("create for another account: %d %s", response.Code, response.Body.String())
	}
	if response := problemReportCallRaw(t, routes, http.MethodPost, "/api/v1/problem-reports", "bob", manifest(nil),
		"application/json"); response.Code != http.StatusBadRequest {
		t.Fatalf("create naming no account: %d %s", response.Code, response.Body.String())
	}
	if usage, err := database.ProblemReportUsage(ctx); err != nil || usage.Reports != 0 {
		t.Fatalf("a refused create stored something: %+v, %v", usage, err)
	}
	if _, found, _ := database.ServerSetting(ctx, "problem-reports.key.v1"); found {
		t.Fatal("a refused create made the installation's key")
	}
	// An upload Alice started is not continued, finished or deleted for Bob's
	// session under Alice's pin, nor for Alice's session under Bob's.
	created := problemReportCall(t, routes, http.MethodPost, "/api/v1/problem-reports", "alice", manifest(nil), "application/json")
	var upload struct {
		ID            string `json:"id"`
		ReferenceCode string `json:"referenceCode"`
	}
	decodeProblemReportJSON(t, created, &upload)
	for _, call := range []struct{ method, target string }{
		{http.MethodPut, "/api/v1/problem-reports/" + upload.ID + "/parts/logs?offset=0&expectedAccount=" + problemReportPin("bob")},
		{http.MethodPost, "/api/v1/problem-reports/" + upload.ID + "/finish?expectedAccount=" + problemReportPin("bob")},
		{http.MethodDelete, "/api/v1/problem-reports/" + upload.ReferenceCode + "?expectedAccount=" + problemReportPin("bob")},
	} {
		response := problemReportCallRaw(t, routes, call.method, call.target, "alice", []byte("{}"), "application/octet-stream")
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "account_mismatch") {
			t.Errorf("%s %s: %d %s", call.method, call.target, response.Code, response.Body.String())
		}
	}
	if response := problemReportCallRaw(t, routes, http.MethodPut, "/api/v1/problem-reports/"+upload.ID+"/parts/logs?offset=0",
		"alice", []byte("{}"), "application/octet-stream"); response.Code != http.StatusBadRequest {
		t.Errorf("chunk naming no account: %d %s", response.Code, response.Body.String())
	}
	report, err := database.GetProblemReport(ctx, upload.ID)
	if err != nil || report.State != "receiving" || report.Parts[0].ReceivedBytes != 0 {
		t.Fatalf("a refused send changed the upload: %+v, %v", report, err)
	}
}

// An owned session vouches only for its own scene and rendition: whatever the
// client wrote next to it is replaced by what Core holds.
func TestProblemReportOwnedSessionsNameTheirOwnSceneAndRendition(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	routes := problemReportRoutesOn(t, database, true)
	graph, err := database.GetCanonicalSceneGraph(ctx, scene.ID)
	if err != nil {
		t.Fatal(err)
	}
	edition := graph.Editions[0]
	presentation := edition.Presentations[0]
	rendition := presentation.Renditions[0]
	mine, err := database.CreatePlaybackSession(ctx, storage.CreatePlaybackSessionParams{
		LibraryID: library.ID, SceneID: scene.ID, EditionID: edition.Edition.ID,
		PresentationID: presentation.Presentation.ID, RenditionID: rendition.Rendition.ID,
		BlobID: rendition.Rendition.BlobID, SelectedLocationID: rendition.Availability.AvailableLocations[0].ID,
		OwnerSubjectDigest: httpapi.PrincipalIdentityDigest(problemReportPrincipals["alice"]), Intent: "direct",
		Executor: "client", Lifetime: 6 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	forgedScene, forgedRendition := "9a3e5c2b-7d4f-4a8e-9b6c-2d5e8f3a7b9c", "0195f3a2-9999-7000-8000-000000000009"
	playback, _ := json.Marshal(map[string]any{
		"current": map[string]any{"sessionId": mine.ID, "sceneId": forgedScene, "renditionId": forgedRendition},
		"recentSessions": []any{
			map[string]any{"sessionId": mine.ID, "sceneId": forgedScene, "intent": "direct"},
			// An id smuggled in a shape the schema does not have.
			map[string]any{"sessionId": map[string]any{"id": mine.ID}, "sceneId": forgedScene},
		},
	})
	finished, reportID := sendProblemReport(t, routes, "alice", "", map[string][]byte{"playback": playback}, 768<<10)
	if finished.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
	stored, err := database.ProblemReportPartContent(ctx, reportID, "playback")
	if err != nil {
		t.Fatal(err)
	}
	text := string(stored.Content)
	if strings.Contains(text, forgedScene) || strings.Contains(text, forgedRendition) ||
		strings.Count(text, scene.ID) != 2 || !strings.Contains(text, rendition.Rendition.ID) {
		t.Fatalf("stored playback = %s", text)
	}
}

// The manifest's appVersion, the description and every part never carry the
// server's own names, or an address passed off as a version.
func TestProblemReportMetadataAndTheServersOwnNamesAreRedacted(t *testing.T) {
	routes, database := newProblemReportHandler(t, true)
	manifest, _ := json.Marshal(map[string]any{"description": "velvet.test stopped loading on nas.box",
		"platform": "web", "appVersion": "192.168.2.3", "parts": map[string]int{}, "expectedAccount": problemReportPin("alice")})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/problem-reports", bytes.NewReader(manifest))
	request.Host = "nas.box:8080"
	request.Header.Set("Velvet-Public-Host", "velvet.test")
	request.Header.Set("Authorization", "Bearer alice")
	request.Header.Set("Content-Type", "application/json")
	created := httptest.NewRecorder()
	routes.ServeHTTP(created, request)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	var upload struct {
		ID string `json:"id"`
	}
	decodeProblemReportJSON(t, created, &upload)
	report, err := database.GetProblemReport(context.Background(), upload.ID)
	if err != nil {
		t.Fatal(err)
	}
	if report.AppVersion != "unknown" || report.Description != "[server] stopped loading on [server]" {
		t.Fatalf("stored appVersion %q, description %q", report.AppVersion, report.Description)
	}
}

// A report the server failed answers 410 to every later chunk and finish, so
// the client sends it again as a new one instead of retrying a dead upload.
func TestProblemReportFailedUploadAnswersGone(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	finished, reportID := sendProblemReport(t, routes, "alice", "", map[string][]byte{"logs": []byte("not json")}, 768<<10)
	if finished.Code != http.StatusUnprocessableEntity {
		t.Fatalf("finish of nothing valid: %d %s", finished.Code, finished.Body.String())
	}
	for _, call := range []struct{ method, target string }{
		{http.MethodPost, "/api/v1/problem-reports/" + reportID + "/finish"},
		{http.MethodPut, "/api/v1/problem-reports/" + reportID + "/parts/logs?offset=0"},
	} {
		response := problemReportCall(t, routes, call.method, call.target, "alice", []byte("not json"), "application/octet-stream")
		if response.Code != http.StatusGone || !strings.Contains(response.Body.String(), "problem_report_failed") {
			t.Errorf("%s after failure: %d %s", call.method, response.Code, response.Body.String())
		}
	}
}

// Reading the (empty) report pages makes no key: a restore would otherwise
// find a row its backup does not hold.
func TestProblemReportReadsNeverMakeTheKey(t *testing.T) {
	routes, database := newProblemReportHandler(t, true)
	for _, call := range []struct{ target, token string }{
		{"/api/v1/problem-reports", "alice"}, {"/api/v1/admin/problem-reports", "admin"},
	} {
		if response := problemReportCall(t, routes, http.MethodGet, call.target, call.token, nil, ""); response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", call.target, response.Code, response.Body.String())
		}
	}
	if _, found, _ := database.ServerSetting(context.Background(), "problem-reports.key.v1"); found {
		t.Fatal("an empty read made the installation's key")
	}
}

// The next page still follows after the report its cursor names is deleted.
func TestProblemReportPagesSurviveTheCursorsReportBeingDeleted(t *testing.T) {
	routes, _ := newProblemReportHandler(t, true)
	for range 3 {
		if finished, _ := sendProblemReport(t, routes, "alice", "slow", map[string][]byte{}, 768<<10); finished.Code != http.StatusOK {
			t.Fatalf("send: %d %s", finished.Code, finished.Body.String())
		}
	}
	var page struct {
		Reports []struct {
			ID string `json:"id"`
		} `json:"reports"`
		NextCursor *string `json:"nextCursor"`
	}
	decodeProblemReportJSON(t, problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports?limit=1", "admin", nil, ""), &page)
	if len(page.Reports) != 1 || page.NextCursor == nil {
		t.Fatalf("first page = %+v", page)
	}
	if response := problemReportCall(t, routes, http.MethodDelete, "/api/v1/admin/problem-reports/"+page.Reports[0].ID, "admin", nil, ""); response.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", response.Code, response.Body.String())
	}
	next := problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports?limit=5&cursor="+*page.NextCursor, "admin", nil, "")
	var rest struct {
		Reports []json.RawMessage `json:"reports"`
	}
	decodeProblemReportJSON(t, next, &rest)
	if next.Code != http.StatusOK || len(rest.Reports) != 2 {
		t.Fatalf("page after the cursor's report was deleted: %d, %d reports", next.Code, len(rest.Reports))
	}
}

// A request id is the client's to choose: one that is an address or a host
// never reaches the server snapshot, whether or not the errors part is sent.
func TestProblemReportSnapshotLeavesOutRequestIDsThatAreNotIDs(t *testing.T) {
	routes, database := newProblemReportHandler(t, true)
	for _, id := range []string{"192.168.2.3", "nas.alice.example"} {
		request := httptest.NewRequest(http.MethodPost,
			"/api/v1/problem-reports/0195f3a2-1111-7000-8000-000000000001/finish?expectedAccount="+problemReportPin("alice"), nil)
		request.Header.Set("Authorization", "Bearer alice")
		request.Header.Set("X-Request-ID", id)
		failed := httptest.NewRecorder()
		routes.ServeHTTP(failed, request)
		if failed.Code != http.StatusNotFound {
			t.Fatalf("setup: %d", failed.Code)
		}
	}
	finished, reportID := sendProblemReport(t, routes, "alice", "slow", map[string][]byte{}, 768<<10)
	if finished.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
	report, err := database.GetProblemReport(context.Background(), reportID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(report.SnapshotJSON, "192.168.2.3") || strings.Contains(report.SnapshotJSON, "nas.alice.example") {
		t.Fatalf("snapshot carries a client-chosen address: %s", report.SnapshotJSON)
	}
}

// The manifest's appVersion is redacted with the server's own names too; a
// host that is longer than DNS allows is no name at all, and costs nothing.
func TestProblemReportAppVersionKnowsTheServersNames(t *testing.T) {
	routes, database := newProblemReportHandler(t, true)
	create := func(publicHost, appVersion string) storage.ProblemReport {
		t.Helper()
		manifest, _ := json.Marshal(map[string]any{"description": "slow on velvet.homelab", "platform": "web",
			"appVersion": appVersion, "parts": map[string]int{}, "expectedAccount": problemReportPin("alice")})
		request := httptest.NewRequest(http.MethodPost, "/api/v1/problem-reports", bytes.NewReader(manifest))
		request.Header.Set("Velvet-Public-Host", publicHost)
		request.Header.Set("Authorization", "Bearer alice")
		request.Header.Set("Content-Type", "application/json")
		created := httptest.NewRecorder()
		routes.ServeHTTP(created, request)
		if created.Code != http.StatusCreated {
			t.Fatalf("create: %d %s", created.Code, created.Body.String())
		}
		var upload struct {
			ID string `json:"id"`
		}
		decodeProblemReportJSON(t, created, &upload)
		report, err := database.GetProblemReport(context.Background(), upload.ID)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	if report := create("velvet.homelab", "velvet.homelab"); report.AppVersion != "unknown" ||
		report.Description != "slow on [server]" {
		t.Fatalf("appVersion %q, description %q", report.AppVersion, report.Description)
	}
	huge := strings.Repeat("a", 64<<10)
	started := time.Now()
	if report := create(huge, "2026.11.19"); report.AppVersion != "2026.11.19" {
		t.Fatalf("appVersion %q", report.AppVersion)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("an over-long host took %s", elapsed)
	}
}

// A stored report never holds the server's own domain or address:
// its names, in every form the rules read, sent in every field a report has,
// survive nowhere in what is stored or downloaded.
func TestAStoredReportNeverHoldsTheServersOwnNames(t *testing.T) {
	ctx := context.Background()
	database, library, scene := createHTTPCatalogFixture(t)
	// The server is 192.168.1.20 to the request, velvet.homelab to the
	// person (through the gateway), and its identity provider is пример.рф.
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Audit: database, Identity: problemReportPrincipals,
		ProblemReports: database, ServerErrors: problemreports.NewErrorRing(), PlaybackSessions: database,
		Authentication: httpapi.AuthenticationCapabilities{OIDCConfigured: true,
			OIDCIssuer: "https://xn--e1afmkfd.xn--p1ai"}})
	routes := handler.Routes()
	send := func(method, target, token string, body []byte, contentType, requestID string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, target, bytes.NewReader(body))
		request.Host = "192.168.1.20:8443"
		request.Header.Set("Velvet-Public-Host", "Velvet.Homelab.")
		request.Header.Set("Authorization", "Bearer "+token)
		if contentType != "" {
			request.Header.Set("Content-Type", contentType)
		}
		if requestID != "" {
			request.Header.Set("X-Request-ID", requestID)
		}
		response := httptest.NewRecorder()
		routes.ServeHTTP(response, request)
		return response
	}
	pin := "?expectedAccount=" + problemReportPin("alice")
	forms := []string{
		"velvet.homelab", "VELVET.HOMELAB", "Velvet.Homelab.", "velvet.homelab:8443",
		"https://velvet.homelab:8443/api/v1/x", "https://admin:secret@velvet.homelab/", "admin@velvet.homelab",
		"https%3A%2F%2Fvelvet.homelab%2Fx", "https%253A%252F%252Fvelvet.homelab%252Fx", `https:\/\/velvet.homelab\/x`,
		"ｖｅｌｖｅｔ．ｈｏｍｅｌａｂ", `\\velvet.homelab\share`, "пример.рф", "ПРИМЕР.РФ:8443", "xn--e1afmkfd.xn--p1ai",
		`пример.рф`, "192.168.1.20", "192.168.1.20:8443",
		"http://192.168.1.20/x", "[::ffff:192.168.1.20]",
		// Format characters hidden in the name, and the address as every
		// number inet_aton reads.
		"velvet\u00ad.homelab", "vel\u200evet.home\u202elab", "velvet.home\u034flab:8443",
		"3232235796", "0xc0a80114", "0300.0250.1.024", "http://3232235796/x", "::ffff:c0a8:114",
	}
	all := strings.Join(forms, " ")
	// Core's side: an error answer under a request id that is the server's
	// name, and a session whose device names it.
	if failed := send(http.MethodPost, "/api/v1/problem-reports/0195f3a2-1111-7000-8000-000000000001/finish"+pin,
		"alice", nil, "", "velvet.homelab"); failed.Code != http.StatusNotFound {
		t.Fatalf("setup: %d", failed.Code)
	}
	graph, err := database.GetCanonicalSceneGraph(ctx, scene.ID)
	if err != nil {
		t.Fatal(err)
	}
	rendition := graph.Editions[0].Presentations[0].Renditions[0]
	session, err := database.CreatePlaybackSession(ctx, storage.CreatePlaybackSessionParams{
		LibraryID: library.ID, SceneID: scene.ID, EditionID: graph.Editions[0].Edition.ID,
		PresentationID: graph.Editions[0].Presentations[0].Presentation.ID, RenditionID: rendition.Rendition.ID,
		BlobID: rendition.Rendition.BlobID, SelectedLocationID: rendition.Availability.AvailableLocations[0].ID,
		OwnerSubjectDigest: httpapi.PrincipalIdentityDigest(problemReportPrincipals["alice"]), Intent: "transcode",
		Executor: "remote", ExecutorDevice: "gpu0@velvet.homelab", Lifetime: 6 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]any{
		"device": map[string]any{"platform": "web", "userAgent": "Mozilla/5.0 " + all, "locale": all, "build": all,
			"appVersion": "1.0+velvet.homelab", "capabilities": map[string]any{"h264": all}},
		"logs": map[string]any{"entries": []any{map[string]any{"time": "2026-11-19T10:00:00Z", "level": "error",
			"event": all, "message": all, "fields": map[string]any{"url": all, "route": all, "code": all,
				"requestId": "velvet.homelab", "reason": all}}}},
		"errors": map[string]any{"entries": []any{map[string]any{"time": "2026-11-19T10:00:00Z", "source": "server",
			"code": all, "message": all, "route": all, "requestId": "velvet.homelab"}}},
		"playback": map[string]any{"current": map[string]any{"sessionId": session.ID, "playerState": "failed",
			"lastError": all}},
	}
	contents := map[string][]byte{}
	sizes := map[string]int{}
	for name, value := range parts {
		encoded, _ := json.Marshal(value)
		contents[name], sizes[name] = encoded, len(encoded)
	}
	manifest, _ := json.Marshal(map[string]any{"description": all, "platform": "web",
		"appVersion": "1.0+velvet.homelab", "parts": sizes, "expectedAccount": problemReportPin("alice")})
	created := send(http.MethodPost, "/api/v1/problem-reports", "alice", manifest, "application/json", "")
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	var upload struct {
		ID string `json:"id"`
	}
	decodeProblemReportJSON(t, created, &upload)
	for name, content := range contents {
		if response := send(http.MethodPut, fmt.Sprintf("/api/v1/problem-reports/%s/parts/%s%s&offset=0", upload.ID,
			name, pin), "alice", content, "application/octet-stream", ""); response.Code != http.StatusOK {
			t.Fatalf("upload %s: %d %s", name, response.Code, response.Body.String())
		}
	}
	if finished := send(http.MethodPost, "/api/v1/problem-reports/"+upload.ID+"/finish"+pin, "alice", nil, "", ""); finished.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
	report, err := database.GetProblemReport(ctx, upload.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := []string{report.Description, report.AppVersion, report.Platform, report.SnapshotJSON}
	for name := range parts {
		part, err := database.ProblemReportPartContent(ctx, upload.ID, name)
		if err != nil {
			t.Fatal(err)
		}
		stored = append(stored, string(part.Content))
	}
	download := send(http.MethodGet, "/api/v1/admin/problem-reports/"+upload.ID+"/download", "admin", nil, "", "")
	if download.Code != http.StatusOK {
		t.Fatalf("download: %d", download.Code)
	}
	archive, err := zip.NewReader(bytes.NewReader(download.Body.Bytes()), int64(download.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, _ := io.ReadAll(reader)
		_ = reader.Close()
		stored = append(stored, string(content))
	}
	for index, text := range stored {
		// Format characters dropped, so none hides a needle.
		seen := strings.ToLower(strings.Map(func(character rune) rune {
			if unicode.Is(unicode.Cf, character) || character == 0x034f || character == 0x00ad {
				return -1
			}
			return character
		}, norm.NFKC.String(text)))
		for _, needle := range []string{"homelab", "пример", "xn--e1afmkfd", "192.168.1.20", "u043f", "3232235796",
			"c0a80114", "0300.0250", "c0a8:114"} {
			if strings.Contains(seen, needle) {
				t.Errorf("stored value %d holds %q: %s", index, needle, text)
			}
		}
	}
}

// A request id the client chooses never reaches a report. Core
// answers every request with its own diagnostic id; the snapshot names only
// those, and a part keeps a request id only when it is one Core issued to the
// sender. The reviewer's input: X-Request-ID: alice-private-token.
func TestAClientChosenRequestIDNeverReachesAReport(t *testing.T) {
	routes, database := newProblemReportHandler(t, true)
	failed := httptest.NewRequest(http.MethodGet, "/api/v1/admin/problem-reports", nil)
	failed.Header.Set("Authorization", "Bearer alice")
	failed.Header.Set("X-Request-ID", "alice-private-token")
	answer := httptest.NewRecorder()
	routes.ServeHTTP(answer, failed)
	if answer.Code < 400 {
		t.Fatalf("setup: %d", answer.Code)
	}
	diagnostic := answer.Header().Get("Velvet-Diagnostic-ID")
	if answer.Header().Get("X-Request-ID") != "alice-private-token" || len(diagnostic) < 16 ||
		diagnostic == "alice-private-token" {
		t.Fatalf("ids = %q, %q", answer.Header().Get("X-Request-ID"), diagnostic)
	}
	errorsPart, _ := json.Marshal(map[string]any{"entries": []any{
		map[string]any{"time": "2026-11-19T10:00:00Z", "source": "server", "code": "forbidden", "status": answer.Code,
			"requestId": "alice-private-token"},
		map[string]any{"time": "2026-11-19T10:00:01Z", "source": "server", "code": "forbidden", "status": answer.Code,
			"requestId": diagnostic},
		map[string]any{"time": "2026-11-19T10:00:02Z", "source": "server", "code": "forbidden",
			"requestId": "0123456789abcdef0123456789abcdef"},
	}})
	finished, reportID := sendProblemReport(t, routes, "alice", "", map[string][]byte{"errors": errorsPart}, 768<<10)
	if finished.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", finished.Code, finished.Body.String())
	}
	report, err := database.GetProblemReport(context.Background(), reportID)
	if err != nil {
		t.Fatal(err)
	}
	part, err := database.ProblemReportPartContent(context.Background(), reportID, "errors")
	if err != nil {
		t.Fatal(err)
	}
	download := problemReportCall(t, routes, http.MethodGet, "/api/v1/admin/problem-reports/"+reportID+"/download", "admin", nil, "")
	stored := report.SnapshotJSON + string(part.Content) + download.Body.String()
	if strings.Contains(stored, "alice-private-token") || strings.Contains(stored, "0123456789abcdef0123456789abcdef") {
		t.Errorf("a client-chosen request id was stored: %s %s", report.SnapshotJSON, part.Content)
	}
	var snapshot problemreports.Snapshot
	_ = json.Unmarshal([]byte(report.SnapshotJSON), &snapshot)
	if len(snapshot.ServerErrors) == 0 || snapshot.ServerErrors[0].RequestID != diagnostic {
		t.Errorf("snapshot errors = %+v, want Core's id %s", snapshot.ServerErrors, diagnostic)
	}
	if strings.Count(string(part.Content), diagnostic) != 1 {
		t.Errorf("the issued id was lost: %s", part.Content)
	}
}
