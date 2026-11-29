package extensionrelationships_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensionrelationships"
	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type generationDecision struct {
	extensionID, libraryID, generationID, decision string
}

type recordingRepository struct {
	upserts     []storage.UpsertExtensionRelationshipProposalParams
	decisions   []generationDecision
	upsertErr   error
	decisionErr error
}

func (repository *recordingRepository) UpsertExtensionRelationshipProposal(_ context.Context,
	params storage.UpsertExtensionRelationshipProposalParams) (storage.ExtensionRelationshipProposal, error) {
	if repository.upsertErr != nil {
		return storage.ExtensionRelationshipProposal{}, repository.upsertErr
	}
	repository.upserts = append(repository.upserts, params)
	return storage.ExtensionRelationshipProposal{ID: fmt.Sprintf("proposal-%d", len(repository.upserts)),
		EvidenceDigest: params.EvidenceDigest, Status: "pending"}, nil
}

func (repository *recordingRepository) ResolveExtensionRelationshipProposalGeneration(_ context.Context,
	extensionID, libraryID, generationID, decision string) error {
	repository.decisions = append(repository.decisions, generationDecision{extensionID, libraryID, generationID, decision})
	return repository.decisionErr
}

// newBroker serves the broker through the capability mux, the only way
// extensions reach it.
func newBroker(t *testing.T, repository extensionrelationships.Repository) *extensions.CapabilityMux {
	t.Helper()
	broker, err := extensionrelationships.NewBroker(repository)
	if err != nil {
		t.Fatalf("create relationship broker: %v", err)
	}
	return serve(t, broker)
}

func serve(t *testing.T, broker *extensionrelationships.Broker) *extensions.CapabilityMux {
	t.Helper()
	mux := extensions.NewCapabilityMux()
	if err := mux.Register(extensions.BrokerRelationshipProposalWrite, broker.Operations()...); err != nil {
		t.Fatalf("register relationship broker: %v", err)
	}
	return mux
}

func proposalBatch(digests ...string) json.RawMessage {
	proposals := make([]map[string]any, len(digests))
	for index, digest := range digests {
		proposals[index] = map[string]any{"libraryId": "library-1", "targetKind": "scene", "targetId": "scene-1",
			"entityId": "performer-1", "detectionId": "detection-1", "evidenceDigest": digest, "status": "pending",
			"confidence": 0.91, "separation": 0.2, "generationId": "generation-1"}
	}
	encoded, _ := json.Marshal(map[string]any{"proposals": proposals})
	return encoded
}

func TestNewBrokerRequiresRepository(t *testing.T) {
	if _, err := extensionrelationships.NewBroker(nil); !errors.Is(err, extensions.ErrBrokerDenied) {
		t.Fatalf("nil repository was accepted: %v", err)
	}
}

func TestWriteBatchPersistsProposalsUnderCallingExtension(t *testing.T) {
	repository := &recordingRepository{}
	response, err := newBroker(t, repository).Do(context.Background(), "face-extension", "ignored-grant",
		extensions.BrokerRelationshipProposalWrite, "write-batch", proposalBatch("digest-a", "digest-b"))
	if err != nil {
		t.Fatalf("write proposal batch: %v", err)
	}
	if len(repository.upserts) != 2 {
		t.Fatalf("expected two upserts, got %#v", repository.upserts)
	}
	first := repository.upserts[0]
	if first.ExtensionID != "face-extension" || first.LibraryID != "library-1" || first.TargetKind != "scene" ||
		first.TargetID != "scene-1" || first.EntityID != "performer-1" || first.DetectionID != "detection-1" ||
		first.EvidenceDigest != "digest-a" || first.Status != "pending" || first.GenerationID != "generation-1" ||
		first.Confidence != 0.91 || first.Separation != 0.2 {
		t.Fatalf("proposal fields were not forwarded: %#v", first)
	}
	var decoded struct {
		Proposals []struct{ ID, EvidenceDigest, Status string } `json:"proposals"`
	}
	if err := json.Unmarshal(response, &decoded); err != nil {
		t.Fatalf("decode broker response: %v", err)
	}
	if len(decoded.Proposals) != 2 || decoded.Proposals[0].ID != "proposal-1" ||
		decoded.Proposals[1].EvidenceDigest != "digest-b" || decoded.Proposals[1].Status != "pending" {
		t.Fatalf("broker response drifted: %s", response)
	}
}

func TestWriteBatchRejectsInvalidBatches(t *testing.T) {
	tooMany := make([]string, 101)
	for index := range tooMany {
		tooMany[index] = fmt.Sprintf("digest-%d", index)
	}
	cases := map[string]json.RawMessage{
		"empty batch":        json.RawMessage(`{"proposals":[]}`),
		"unknown field":      json.RawMessage(`{"proposals":[{"libraryId":"library-1","unexpected":true}]}`),
		"oversized batch":    proposalBatch(tooMany...),
		"duplicate evidence": proposalBatch("digest-a", "digest-a"),
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newBroker(t, &recordingRepository{}).Do(context.Background(), "face-extension", "",
				extensions.BrokerRelationshipProposalWrite, "write-batch", payload)
			if !errors.Is(err, extensions.ErrBrokerDenied) {
				t.Fatalf("expected broker denial, got %v", err)
			}
		})
	}
}

func TestBrokerDeniesOtherCapabilitiesAndOperations(t *testing.T) {
	repository := &recordingRepository{}
	broker := newBroker(t, repository)
	if _, err := broker.Do(context.Background(), "face-extension", "", extensions.BrokerJobSubmit,
		"write-batch", proposalBatch("digest-a")); !errors.Is(err, extensions.ErrBrokerDenied) {
		t.Fatalf("other capability was accepted: %v", err)
	}
	if _, err := broker.Do(context.Background(), "face-extension", "", extensions.BrokerRelationshipProposalWrite,
		"delete-everything", proposalBatch("digest-a")); !errors.Is(err, extensions.ErrBrokerDenied) {
		t.Fatalf("unknown operation was accepted: %v", err)
	}
	var nilBroker *extensionrelationships.Broker
	if _, err := serve(t, nilBroker).Do(context.Background(), "face-extension", "", extensions.BrokerRelationshipProposalWrite,
		"write-batch", proposalBatch("digest-a")); !errors.Is(err, extensions.ErrBrokerDenied) {
		t.Fatalf("nil broker was usable: %v", err)
	}
	if len(repository.upserts) != 0 || len(repository.decisions) != 0 {
		t.Fatalf("denied calls reached the repository: %#v", repository)
	}
}

func TestWriteBatchPropagatesRepositoryErrors(t *testing.T) {
	failure := errors.New("proposal store unavailable")
	_, err := newBroker(t, &recordingRepository{upsertErr: failure}).Do(context.Background(), "face-extension", "",
		extensions.BrokerRelationshipProposalWrite, "write-batch", proposalBatch("digest-a"))
	if !errors.Is(err, failure) {
		t.Fatalf("repository error was not propagated: %v", err)
	}
}

func TestGenerationOperationsResolveForCallingExtension(t *testing.T) {
	for operation, decision := range map[string]string{"activate-generation": "activate", "invalidate-generation": "invalidate"} {
		t.Run(operation, func(t *testing.T) {
			repository := &recordingRepository{}
			response, err := newBroker(t, repository).Do(context.Background(), "face-extension", "",
				extensions.BrokerRelationshipProposalWrite, operation,
				json.RawMessage(`{"libraryId":"library-1","generationId":"generation-7"}`))
			if err != nil {
				t.Fatalf("%s: %v", operation, err)
			}
			want := generationDecision{"face-extension", "library-1", "generation-7", decision}
			if len(repository.decisions) != 1 || repository.decisions[0] != want {
				t.Fatalf("generation decision drifted: %#v", repository.decisions)
			}
			var decoded map[string]string
			if err := json.Unmarshal(response, &decoded); err != nil || decoded["generationId"] != "generation-7" ||
				decoded["status"] != decision+"d" {
				t.Fatalf("generation response drifted: %s, %v", response, err)
			}
		})
	}
}

func TestGenerationOperationsRejectInvalidPayloadsAndPropagateErrors(t *testing.T) {
	repository := &recordingRepository{}
	if _, err := newBroker(t, repository).Do(context.Background(), "face-extension", "",
		extensions.BrokerRelationshipProposalWrite, "activate-generation",
		json.RawMessage(`{"libraryId":"library-1","generationId":"g","extensionId":"other"}`)); !errors.Is(err, extensions.ErrBrokerDenied) {
		t.Fatalf("payload naming another extension was accepted: %v", err)
	}
	if len(repository.decisions) != 0 {
		t.Fatalf("invalid generation payload reached the repository: %#v", repository.decisions)
	}
	failure := errors.New("generation not found")
	if _, err := newBroker(t, &recordingRepository{decisionErr: failure}).Do(context.Background(), "face-extension", "",
		extensions.BrokerRelationshipProposalWrite, "invalidate-generation",
		json.RawMessage(`{"libraryId":"library-1","generationId":"g"}`)); !errors.Is(err, failure) {
		t.Fatalf("generation error was not propagated: %v", err)
	}
}
