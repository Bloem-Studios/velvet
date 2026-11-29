package extensionevidence

import (
	"context"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
)

type Repository interface {
	ValidateProviderPortraitEvidence(context.Context, string, string, string, string) (bool, error)
}

type Broker struct{ repository Repository }

func NewBroker(repository Repository) (*Broker, error) {
	if repository == nil {
		return nil, extensions.ErrBrokerDenied
	}
	return &Broker{repository: repository}, nil
}

// Operations are the metadata-evidence:read broker operations.
func (broker *Broker) Operations() []extensions.BrokerOperation {
	return []extensions.BrokerOperation{
		extensions.Operation("verify-provider-portrait", broker.verifyProviderPortrait).WithPayloadLimit(64 << 10),
	}
}

type portraitRequest struct {
	LibraryID      string `json:"libraryId"`
	ImageID        string `json:"imageId"`
	PerformerID    string `json:"performerId"`
	EvidenceDigest string `json:"evidenceDigest"`
}

func (broker *Broker) verifyProviderPortrait(ctx context.Context, _ extensions.BrokerCall,
	request portraitRequest) (any, error) {
	if broker == nil || broker.repository == nil {
		return nil, extensions.ErrBrokerDenied
	}
	verified, err := broker.repository.ValidateProviderPortraitEvidence(ctx, request.LibraryID,
		request.ImageID, request.PerformerID, request.EvidenceDigest)
	if err != nil {
		return nil, err
	}
	return map[string]bool{"verified": verified}, nil
}
