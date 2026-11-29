package application_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/application"
	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestNewApplicationIsReadyWithPostgresStorage(t *testing.T) {
	app, err := application.New(context.Background(), config.Config{
		HTTPAddress:     ":8080",
		ShutdownTimeout: time.Second,
		DatabaseDriver:  "postgres",
		DatabaseDSN:     storagetest.DSN(t),
		LogLevel:        "info",
	}, buildinfo.Info{Version: "test"})
	if err != nil {
		t.Fatalf("create application: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })

	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, newAuthenticatedRequest(http.MethodGet, "/readyz", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("expected application readiness status %d, got %d", http.StatusOK, response.Code)
	}
}

// A startup that fails after opening storage, the scanner, the inspector, and
// the job service must release all of them; the process may keep running when
// a supervisor retries startup.
func TestFailedStartupReleasesEverythingItOpened(t *testing.T) {
	before := runtime.NumGoroutine()
	_, err := application.New(context.Background(), config.Config{
		HTTPAddress:     ":8080",
		ShutdownTimeout: time.Second,
		DatabaseDriver:  "postgres",
		DatabaseDSN:     storagetest.DSN(t),
		ExtensionRoot:   t.TempDir(),
		// A relative model root is rejected while extension brokers register,
		// after every long-lived component has started.
		FaceInferenceModelRoot: "relative-models",
		LogLevel:               "info",
	}, buildinfo.Info{Version: "test"})
	if err == nil {
		t.Fatal("expected startup to fail on a relative face model root")
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before {
		buffer := make([]byte, 1<<16)
		t.Fatalf("failed startup left %d goroutines running:\n%s", after-before, buffer[:runtime.Stack(buffer, true)])
	}
}

func TestAutomationTokenOnlyReachesWebhookRoutes(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	app, err := application.New(context.Background(), config.Config{
		HTTPAddress: ":8080", ShutdownTimeout: time.Second, DatabaseDriver: "postgres",
		DatabaseDSN: storagetest.DSN(t), LogLevel: "info",
		AutomationDeviceToken: token,
	}, buildinfo.Info{Version: "test"})
	if err != nil {
		t.Fatalf("create application: %v", err)
	}
	t.Cleanup(func() { _ = app.Close() })

	for path, body := range map[string]string{
		"library-change": `{"event":"test"}`,
		"whisparr":       `{"eventType":"Test"}`,
	} {
		request := httptest.NewRequest(http.MethodPost,
			"/api/v1/libraries/00000000-0000-4000-8000-000000000001/webhooks/"+path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("automation token could not deliver a %s connection test: %d %s", path, response.Code, response.Body.String())
		}
	}

	request := httptest.NewRequest(http.MethodGet,
		"/api/v1/libraries/00000000-0000-4000-8000-000000000001/jobs", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	app.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("automation token escaped its scan trigger scope: %d %s", response.Code, response.Body.String())
	}
}
