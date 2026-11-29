package extensionrelationships

import (
	"context"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const maximumProposalBatch = 100

type Repository interface {
	UpsertExtensionRelationshipProposal(context.Context, storage.UpsertExtensionRelationshipProposalParams) (storage.ExtensionRelationshipProposal, error)
	ResolveExtensionRelationshipProposalGeneration(context.Context, string, string, string, string) error
}

type Broker struct{ repository Repository }

func NewBroker(repository Repository) (*Broker, error) {
	if repository == nil {
		return nil, extensions.ErrBrokerDenied
	}
	return &Broker{repository: repository}, nil
}

// Operations are the relationship-proposal:write broker operations.
func (broker *Broker) Operations() []extensions.BrokerOperation {
	return []extensions.BrokerOperation{
		extensions.Operation("write-batch", broker.writeBatch),
		extensions.Operation("activate-generation", broker.resolveGeneration("activate")),
		extensions.Operation("invalidate-generation", broker.resolveGeneration("invalidate")),
	}
}

type generationRequest struct {
	LibraryID, GenerationID string
}

func (broker *Broker) resolveGeneration(decision string) func(context.Context, extensions.BrokerCall,
	generationRequest) (any, error) {
	return func(ctx context.Context, call extensions.BrokerCall, request generationRequest) (any, error) {
		if broker == nil || broker.repository == nil {
			return nil, extensions.ErrBrokerDenied
		}
		if err := broker.repository.ResolveExtensionRelationshipProposalGeneration(ctx, call.ExtensionID,
			request.LibraryID, request.GenerationID, decision); err != nil {
			return nil, err
		}
		return map[string]any{"generationId": request.GenerationID, "status": decision + "d"}, nil
	}
}

type writeBatchRequest struct {
	Proposals []struct {
		LibraryID, TargetKind, TargetID, EntityID, DetectionID, EvidenceDigest, Status string
		Confidence, Separation                                                         float64
		GenerationID                                                                   string
	} `json:"proposals"`
}

func (broker *Broker) writeBatch(ctx context.Context, call extensions.BrokerCall, request writeBatchRequest) (any, error) {
	if broker == nil || broker.repository == nil || len(request.Proposals) == 0 ||
		len(request.Proposals) > maximumProposalBatch {
		return nil, extensions.ErrBrokerDenied
	}
	type result struct {
		ID             string `json:"id"`
		EvidenceDigest string `json:"evidenceDigest"`
		Status         string `json:"status"`
	}
	results := make([]result, 0, len(request.Proposals))
	seen := map[string]struct{}{}
	for _, item := range request.Proposals {
		if _, duplicate := seen[item.EvidenceDigest]; duplicate {
			return nil, extensions.ErrBrokerDenied
		}
		seen[item.EvidenceDigest] = struct{}{}
		proposal, err := broker.repository.UpsertExtensionRelationshipProposal(ctx,
			storage.UpsertExtensionRelationshipProposalParams{ExtensionID: call.ExtensionID,
				LibraryID: item.LibraryID, TargetKind: item.TargetKind, TargetID: item.TargetID,
				EntityID: item.EntityID, DetectionID: item.DetectionID, EvidenceDigest: item.EvidenceDigest,
				Status: item.Status, GenerationID: item.GenerationID,
				Confidence: item.Confidence, Separation: item.Separation})
		if err != nil {
			return nil, err
		}
		results = append(results, result{ID: proposal.ID, EvidenceDigest: proposal.EvidenceDigest, Status: proposal.Status})
	}
	return map[string]any{"proposals": results}, nil
}
