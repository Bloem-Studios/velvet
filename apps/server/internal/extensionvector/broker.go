package extensionvector

import (
	"context"
	"io"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
)

const (
	maximumBatchQueries = 100
	maximumBatchResults = 200
)

type Broker struct {
	store Store
}

type Store interface {
	Prepare(context.Context, string) error
	DeleteNamespace(context.Context, string) error
	Compact(context.Context, string, string, int) (int64, bool, error)
	UpsertReference(context.Context, string, Model, Reference) error
	TombstoneReference(context.Context, string, Model, string) error
	Search(context.Context, string, Model, []float32, int, int) ([]Match, error)
	ExportNamespace(context.Context, string, io.Writer) error
	ImportNamespace(context.Context, string, io.Reader) error
}

func (broker *Broker) ExportExtensionData(ctx context.Context, extensionID string, destination io.Writer) error {
	if broker == nil || broker.store == nil || destination == nil {
		return ErrInvalid
	}
	return broker.store.ExportNamespace(ctx, extensionID, destination)
}

func (broker *Broker) ImportExtensionData(ctx context.Context, extensionID string, source io.Reader) error {
	if broker == nil || broker.store == nil || source == nil {
		return ErrInvalid
	}
	return broker.store.ImportNamespace(ctx, extensionID, source)
}

func (broker *Broker) DeleteExtensionData(ctx context.Context, extensionID string) error {
	if broker == nil || broker.store == nil {
		return ErrInvalid
	}
	return broker.store.DeleteNamespace(ctx, extensionID)
}

type SearchQuery struct {
	ID             string    `json:"id"`
	Vector         []float32 `json:"vector"`
	PerformerLimit int       `json:"performerLimit"`
	ResultLimit    int       `json:"resultLimit"`
}

type SearchResult struct {
	ID      string  `json:"id"`
	Matches []Match `json:"matches"`
}

func NewBroker(store Store) (*Broker, error) {
	if store == nil {
		return nil, ErrInvalid
	}
	return &Broker{store: store}, nil
}

// Operations are the vector-store:own broker operations. Each operation
// prepares the calling extension's namespace before its domain call.
func (broker *Broker) Operations() []extensions.BrokerOperation {
	return []extensions.BrokerOperation{
		extensions.Operation("prepare", broker.prepare),
		extensions.Operation("upsert-reference", broker.upsertReference),
		extensions.Operation("tombstone-reference", broker.tombstoneReference),
		extensions.Operation("compact", broker.compact),
		extensions.Operation("tombstone-batch", broker.tombstoneBatch),
		extensions.Operation("search-batch", broker.searchBatch),
	}
}

func (broker *Broker) prepareNamespace(ctx context.Context, extensionID string) error {
	if broker == nil || broker.store == nil {
		return extensions.ErrBrokerDenied
	}
	return broker.store.Prepare(ctx, extensionID)
}

func (broker *Broker) prepare(ctx context.Context, call extensions.BrokerCall, _ struct{}) (any, error) {
	if err := broker.prepareNamespace(ctx, call.ExtensionID); err != nil {
		return nil, err
	}
	return map[string]bool{"prepared": true}, nil
}

type upsertReferenceRequest struct {
	Model     Model     `json:"model"`
	Reference Reference `json:"reference"`
}

func (broker *Broker) upsertReference(ctx context.Context, call extensions.BrokerCall,
	request upsertReferenceRequest) (any, error) {
	if err := broker.prepareNamespace(ctx, call.ExtensionID); err != nil {
		return nil, err
	}
	if err := broker.store.UpsertReference(ctx, call.ExtensionID, request.Model, request.Reference); err != nil {
		return nil, err
	}
	return map[string]bool{"updated": true}, nil
}

type referenceTarget struct {
	Model       Model  `json:"model"`
	ReferenceID string `json:"referenceId"`
}

func (broker *Broker) tombstoneReference(ctx context.Context, call extensions.BrokerCall,
	request referenceTarget) (any, error) {
	if err := broker.prepareNamespace(ctx, call.ExtensionID); err != nil {
		return nil, err
	}
	if err := broker.store.TombstoneReference(ctx, call.ExtensionID, request.Model, request.ReferenceID); err != nil {
		return nil, err
	}
	return map[string]bool{"tombstoned": true}, nil
}

type compactRequest struct {
	Limit int `json:"limit"`
}

func (broker *Broker) compact(ctx context.Context, call extensions.BrokerCall, request compactRequest) (any, error) {
	if err := broker.prepareNamespace(ctx, call.ExtensionID); err != nil {
		return nil, err
	}
	if request.Limit < 1 || request.Limit > 1000 {
		return nil, ErrInvalid
	}
	removed, remaining, err := broker.store.Compact(ctx, call.ExtensionID, call.RequestID, request.Limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{"removed": removed, "remaining": remaining}, nil
}

type tombstoneBatchRequest struct {
	Items []referenceTarget `json:"items"`
}

func (broker *Broker) tombstoneBatch(ctx context.Context, call extensions.BrokerCall,
	request tombstoneBatchRequest) (any, error) {
	if err := broker.prepareNamespace(ctx, call.ExtensionID); err != nil {
		return nil, err
	}
	if len(request.Items) == 0 || len(request.Items) > 100 {
		return nil, ErrInvalid
	}
	seen := make(map[string]struct{}, len(request.Items))
	for _, item := range request.Items {
		key := modelKey(item.Model) + "\x00" + item.ReferenceID
		if _, duplicate := seen[key]; duplicate {
			return nil, ErrInvalid
		}
		seen[key] = struct{}{}
		if err := broker.store.TombstoneReference(ctx, call.ExtensionID, item.Model, item.ReferenceID); err != nil {
			return nil, err
		}
	}
	return map[string]any{"tombstoned": len(request.Items)}, nil
}

type searchBatchRequest struct {
	Model   Model         `json:"model"`
	Queries []SearchQuery `json:"queries"`
}

func (broker *Broker) searchBatch(ctx context.Context, call extensions.BrokerCall,
	request searchBatchRequest) (any, error) {
	if err := broker.prepareNamespace(ctx, call.ExtensionID); err != nil {
		return nil, err
	}
	if len(request.Queries) == 0 || len(request.Queries) > maximumBatchQueries {
		return nil, ErrInvalid
	}
	results := make([]SearchResult, 0, len(request.Queries))
	seen := map[string]struct{}{}
	for _, query := range request.Queries {
		if _, duplicate := seen[query.ID]; duplicate || !safeIdentifier.MatchString(query.ID) {
			return nil, ErrInvalid
		}
		seen[query.ID] = struct{}{}
		matches, err := broker.store.Search(ctx, call.ExtensionID, request.Model, query.Vector,
			query.PerformerLimit, query.ResultLimit)
		if err != nil {
			return nil, err
		}
		if len(matches) > maximumBatchResults {
			return nil, ErrInvalid
		}
		results = append(results, SearchResult{ID: query.ID, Matches: matches})
	}
	return map[string]any{"results": results}, nil
}
