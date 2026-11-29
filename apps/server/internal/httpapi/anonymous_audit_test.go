package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type countingAuditStore struct {
	recorded int
}

func (store *countingAuditStore) RecordAuthorizationAuditEvent(context.Context,
	storage.RecordAuthorizationAuditEventParams) (storage.AuthorizationAuditEvent, error) {
	store.recorded++
	return storage.AuthorizationAuditEvent{}, nil
}

func (store *countingAuditStore) ListAuthorizationAuditEvents(context.Context, int) ([]storage.AuthorizationAuditEvent, error) {
	return nil, nil
}

func TestAnonymousAuthorizationAuditSampling(t *testing.T) {
	store := &countingAuditStore{}
	handler := NewTestHandler(t, Dependencies{
		Audit: store,
	})
	for range 20 {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/libraries", nil)
		request.RemoteAddr = "192.0.2.10:12345"
		handler.Routes().ServeHTTP(httptest.NewRecorder(), request)
	}
	if store.recorded != anonymousAuditBurst {
		t.Fatalf("anonymous audit writes = %d, want burst %d", store.recorded, anonymousAuditBurst)
	}
	for range anonymousAuditBurst {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/libraries", nil)
		request.RemoteAddr = "192.0.2.11:12345"
		handler.Routes().ServeHTTP(httptest.NewRecorder(), request)
	}
	if store.recorded != 2*anonymousAuditBurst {
		t.Fatalf("independent client audit writes = %d, want %d", store.recorded, 2*anonymousAuditBurst)
	}
}

func TestAnonymousAuditSamplerBoundsClients(t *testing.T) {
	sampler := newAnonymousAuditSampler()
	now := time.Now()
	for index := range maxAnonymousAuditClients + 1 {
		sampler.allow(fmt.Sprintf("192.0.2.%d:12345", index), now.Add(time.Duration(index)*time.Second))
	}
	if len(sampler.clients) != maxAnonymousAuditClients {
		t.Fatalf("tracked clients = %d, want %d", len(sampler.clients), maxAnonymousAuditClients)
	}
}

func TestAnonymousAuditSamplerBoundsWritesAcrossManyAddresses(t *testing.T) {
	sampler := newAnonymousAuditSampler()
	now := time.Now()
	admitted := 0
	for index := range 5000 {
		address := fmt.Sprintf("198.51.%d.%d:443", index/256, index%256)
		if allowed, _ := sampler.allow(address, now); allowed {
			admitted++
		}
	}
	if admitted != anonymousAuditGlobalBurst {
		t.Fatalf("distributed flood admitted %d audit writes, want global burst %d", admitted, anonymousAuditGlobalBurst)
	}
	if allowed, _ := sampler.allow("203.0.113.9:443", now.Add(anonymousAuditRefill)); !allowed {
		t.Fatal("global anonymous audit budget did not refill")
	}
}

func TestAnonymousAuditSamplerGroupsIPv6Subnets(t *testing.T) {
	sampler := newAnonymousAuditSampler()
	now := time.Now()
	admitted := 0
	for index := range 50 {
		if allowed, _ := sampler.allow(fmt.Sprintf("[2001:db8:1:2::%x]:443", index+1), now); allowed {
			admitted++
		}
	}
	if admitted != anonymousAuditBurst {
		t.Fatalf("rotating addresses within one /64 admitted %d writes, want %d", admitted, anonymousAuditBurst)
	}
}
