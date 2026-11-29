package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type timedActionStoreStub struct {
	track   storage.TimedActionTrack
	set     int
	params  storage.SetTimedActionBindingParams
	deleted []*string
}

type timedActionAuditStore struct {
	events []storage.RecordAuthorizationAuditEventParams
}

func (store *timedActionAuditStore) RecordAuthorizationAuditEvent(_ context.Context,
	params storage.RecordAuthorizationAuditEventParams) (storage.AuthorizationAuditEvent, error) {
	store.events = append(store.events, params)
	return storage.AuthorizationAuditEvent{}, nil
}

func (*timedActionAuditStore) ListAuthorizationAuditEvents(context.Context,
	int) ([]storage.AuthorizationAuditEvent, error) {
	return nil, nil
}

func (stub *timedActionStoreStub) ListRenditionTimedActions(context.Context, string, string) ([]storage.TimedActionTrack, error) {
	return []storage.TimedActionTrack{stub.track}, nil
}

func (stub *timedActionStoreStub) ListTimedActionCandidates(context.Context, string) ([]storage.TimedActionCandidate, error) {
	return []storage.TimedActionCandidate{}, nil
}

func (stub *timedActionStoreStub) SetTimedActionBinding(_ context.Context, _, _ string,
	params storage.SetTimedActionBindingParams) (storage.TimedActionTrack, error) {
	stub.set++
	stub.params = params
	stub.track.AssetID, stub.track.Axis, stub.track.BindingOffsetMS = params.AssetID, params.Axis, params.BindingOffsetMS
	stub.track.Enabled, stub.track.AssociationMethod = params.Enabled, "manual"
	return stub.track, nil
}

func (stub *timedActionStoreStub) DeleteTimedActionBinding(_ context.Context, _, _, _ string, variant *string) error {
	stub.deleted = append(stub.deleted, variant)
	return nil
}

func TestTimedActionBindingsUseVersionedReadAndAdminWriteSeams(t *testing.T) {
	store := &timedActionStoreStub{track: storage.TimedActionTrack{AssetID: "018f4b37-3f0c-7d7f-a3a6-11503f7ce226",
		Axis: "stroke", ParseStatus: "playable", ParserVersion: "funscript-v1", Enabled: true}}
	base := "/api/v1/libraries/018f4b37-3f0c-7d7f-a3a6-11503f7ce227/renditions/018f4b37-3f0c-7d7f-a3a6-11503f7ce228/timed-actions"
	user := httpapi.NewTestHandler(t, httpapi.Dependencies{
		TimedActions: store,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "user-1", Roles: []string{"user"}}},
	})
	read := httptest.NewRecorder()
	user.Routes().ServeHTTP(read, httptest.NewRequest(http.MethodGet, base, nil))
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"axis":"stroke"`) {
		t.Fatalf("user read failed: %d %s", read.Code, read.Body.String())
	}
	denied := httptest.NewRecorder()
	user.Routes().ServeHTTP(denied, httptest.NewRequest(http.MethodPut, base, strings.NewReader(
		`{"assetId":"018f4b37-3f0c-7d7f-a3a6-11503f7ce226","axis":"stroke","bindingOffsetMs":75,"enabled":true}`)))
	if denied.Code != http.StatusForbidden || store.set != 0 {
		t.Fatalf("user mutation was not denied: %d set=%d", denied.Code, store.set)
	}
	audit := &timedActionAuditStore{}
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{
		TimedActions: store,
		Audit:        audit,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "admin-1", Roles: []string{"admin"}}},
	})
	updated := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, base, strings.NewReader(
		`{"assetId":"018f4b37-3f0c-7d7f-a3a6-11503f7ce226","axis":"stroke","bindingOffsetMs":75,"enabled":true}`))
	request.Header.Set("Velvet-API-Version", "v1")
	admin.Routes().ServeHTTP(updated, request)
	if updated.Code != http.StatusOK || store.set != 1 || store.track.BindingOffsetMS != 75 {
		t.Fatalf("admin mutation failed: %d set=%d body=%s", updated.Code, store.set, updated.Body.String())
	}
	if len(audit.events) != 2 || audit.events[0].ActorSubjectDigest == "" ||
		audit.events[0].Outcome != "attempted" || audit.events[1].Outcome != "succeeded" ||
		!strings.Contains(audit.events[1].Action, "/timed-actions") {
		t.Fatalf("timed-action mutation audit was incomplete: %#v", audit.events)
	}
}

func TestTimedActionVariantsPassThroughBindAndDelete(t *testing.T) {
	store := &timedActionStoreStub{track: storage.TimedActionTrack{AssetID: "018f4b37-3f0c-7d7f-a3a6-11503f7ce226",
		Axis: "stroke", ParseStatus: "playable", ParserVersion: "funscript-v1", Enabled: true}}
	base := "/api/v1/libraries/018f4b37-3f0c-7d7f-a3a6-11503f7ce227/renditions/018f4b37-3f0c-7d7f-a3a6-11503f7ce228/timed-actions"
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{TimedActions: store, Audit: &timedActionAuditStore{},
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "admin-1", Roles: []string{"admin"}}}})
	send := func(method, target, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Velvet-API-Version", "v1")
		recorder := httptest.NewRecorder()
		admin.Routes().ServeHTTP(recorder, request)
		return recorder
	}
	bound := send(http.MethodPut, base, `{"assetId":"018f4b37-3f0c-7d7f-a3a6-11503f7ce226","axis":"stroke",`+
		`"variant":"soft","label":"Soft","isDefault":true,"bindingOffsetMs":0,"enabled":true}`)
	if bound.Code != http.StatusOK || store.params.Variant != "soft" || store.params.Label != "Soft" ||
		store.params.Default == nil || !*store.params.Default {
		t.Fatalf("variant bind: %d %+v %s", bound.Code, store.params, bound.Body.String())
	}
	if all := send(http.MethodDelete, base+"/stroke", ""); all.Code != http.StatusNoContent ||
		len(store.deleted) != 1 || store.deleted[0] != nil {
		t.Fatalf("axis delete: %d %v", all.Code, store.deleted)
	}
	if one := send(http.MethodDelete, base+"/stroke?variant=soft", ""); one.Code != http.StatusNoContent ||
		len(store.deleted) != 2 || store.deleted[1] == nil || *store.deleted[1] != "soft" {
		t.Fatalf("variant delete: %d %v", one.Code, store.deleted)
	}
}
