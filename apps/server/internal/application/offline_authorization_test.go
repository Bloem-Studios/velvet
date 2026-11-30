package application_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/application"
	"github.com/Velvet-Project/velvet-server/internal/buildinfo"
	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

func TestOfflineAuthorizationKeyFailureKeepsCoreReadyAndDeniesOfflineIssuance(t *testing.T) {
	root := t.TempDir()
	assets := filepath.Join(root, "generated")
	if err := os.MkdirAll(assets, 0700); err != nil {
		t.Fatal(err)
	}
	// A deterministic storage fault, independent of OS screen-lock or user permissions.
	if err := os.WriteFile(filepath.Join(assets, ".authorization"), []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	app, err := application.NewWithOptions(context.Background(), config.Config{HTTPAddress: ":8080", ShutdownTimeout: time.Second,
		DatabaseDriver: "postgres", DatabaseDSN: storagetest.DSN(t), GeneratedAssetRoot: assets, LogLevel: "info",
	}, buildinfo.Info{Version: "offline-conformance"}, application.Options{IdentityResolver: adminIdentityResolver{}})
	if err != nil {
		t.Fatalf("optional signing-key failure prevented Core startup: %v", err)
	}
	defer app.Close()
	ready := httptest.NewRecorder()
	app.Handler().ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if ready.Code != 200 {
		t.Fatalf("Core readiness lost: %d", ready.Code)
	}
	grant := httptest.NewRecorder()
	app.Handler().ServeHTTP(grant, httptest.NewRequest(http.MethodGet, "/api/v1/offline-authorization", nil))
	if grant.Code != 503 || !strings.Contains(grant.Body.String(), "offline_authorization_unavailable") {
		t.Fatalf("unavailable signer admitted offline context: %d %s", grant.Code, grant.Body.String())
	}
}
