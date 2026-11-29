package metadata_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestProviderPermanentHTTPFailuresAreClassifiedWithoutRetries(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{
		{401, "authentication_failed"}, {403, "permission_denied"}, {400, "request_invalid"},
		{429, "rate_limited"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			attempts := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts++
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			repository := &providerRepositoryStub{
				provider: storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1", Key: "test", Version: "1",
					Endpoint: server.URL, Enabled: true, OutboundEnabled: true, AllowedFields: []string{"name"},
					Timeout: time.Second, MaxResultBytes: 1024, MaxRetries: 2},
				entity: storage.CatalogEntityGraph{Entity: storage.CatalogEntity{ID: "entity-1", LibraryID: "library-1", Kind: storage.CatalogEntityTag, Name: "Local"}},
			}
			service := metadata.New(repository, metadata.Config{HTTPClient: server.Client(), Secrets: secretResolverStub{}})
			_, err := service.Run(context.Background(), "provider-1", "entity-1", "operator-1")
			code, _ := metadata.FailureCode(err)
			if code != tc.code || attempts != 1 {
				t.Fatalf("code=%q attempts=%d err=%v", code, attempts, err)
			}
			if tc.status == 429 {
				_, err = service.Run(context.Background(), "provider-1", "entity-1", "operator-1")
				code, _ = metadata.FailureCode(err)
				if code != "rate_limited" || attempts != 1 {
					t.Fatalf("provider cooldown did not prevent another outbound request: code=%s attempts=%d", code, attempts)
				}
			}
		})
	}
}
