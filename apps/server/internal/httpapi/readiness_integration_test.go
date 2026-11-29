package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestReadinessReflectsRealDatabaseAvailability(t *testing.T) {
	database, err := storage.Open(context.Background(), storage.Config{
		DSN: storagetest.DSN(t),
	})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}

	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{Readiness: []httpapi.ReadinessCheck{database.Ready}}).Routes()

	readyResponse := httptest.NewRecorder()
	handler.ServeHTTP(readyResponse, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if readyResponse.Code != http.StatusOK {
		t.Fatalf("expected healthy database readiness status %d, got %d", http.StatusOK, readyResponse.Code)
	}

	if err := database.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	unavailableResponse := httptest.NewRecorder()
	handler.ServeHTTP(unavailableResponse, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if unavailableResponse.Code != http.StatusServiceUnavailable {
		t.Fatalf(
			"expected unavailable database readiness status %d, got %d",
			http.StatusServiceUnavailable,
			unavailableResponse.Code,
		)
	}
	if body := unavailableResponse.Body.String(); body != "{\"status\":\"not_ready\"}\n" {
		t.Fatalf("unexpected safe readiness body: %q", body)
	}
}
