package extensionevidence

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
)

type evidenceRepositoryStub struct {
	verified bool
	err      error
}

func (stub evidenceRepositoryStub) ValidateProviderPortraitEvidence(context.Context, string, string, string, string) (bool, error) {
	return stub.verified, stub.err
}

func TestBrokerVerifiesProviderPortraitEvidence(t *testing.T) {
	evidence, err := NewBroker(evidenceRepositoryStub{verified: true})
	if err != nil {
		t.Fatal(err)
	}
	broker := extensions.NewCapabilityMux()
	if err := broker.Register(extensions.BrokerMetadataEvidenceRead, evidence.Operations()...); err != nil {
		t.Fatal(err)
	}
	result, err := broker.Do(context.Background(), "people-identification", "evidence-1", extensions.BrokerMetadataEvidenceRead,
		"verify-provider-portrait", json.RawMessage(`{"libraryId":"library-1","imageId":"image-1","performerId":"performer-1","evidenceDigest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`))
	if err != nil || string(result) != `{"verified":true}` {
		t.Fatalf("verify evidence: %s, %v", result, err)
	}
	if _, err := broker.Do(context.Background(), "people-identification", "evidence-2", extensions.BrokerMetadataEvidenceRead,
		"verify-provider-portrait", json.RawMessage(`{"libraryId":"library-1","unexpected":true}`)); !errors.Is(err, extensions.ErrBrokerDenied) {
		t.Fatalf("unknown field was not denied: %v", err)
	}
}
