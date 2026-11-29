package extensionjobs

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/jobs"
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,159}$`)

type Broker struct{ service *jobs.Service }

func NewBroker(service *jobs.Service) (*Broker, error) {
	if service == nil {
		return nil, extensions.ErrBrokerDenied
	}
	return &Broker{service: service}, nil
}

// submitRequest is shared by both operations so their accepted fields stay
// identical: submit-task takes one item inline, submit-batch takes items.
type submitRequest struct {
	LibraryID      string          `json:"libraryId"`
	TaskName       string          `json:"taskName"`
	IdempotencyKey string          `json:"idempotencyKey"`
	Payload        json.RawMessage `json:"payload"`
	Items          []submitItem    `json:"items"`
}

type submitItem struct {
	IdempotencyKey string          `json:"idempotencyKey"`
	Payload        json.RawMessage `json:"payload"`
}

// Operations are the job:submit broker operations.
func (broker *Broker) Operations() []extensions.BrokerOperation {
	return []extensions.BrokerOperation{
		extensions.Operation("submit-task", broker.submitTask),
		extensions.Operation("submit-batch", broker.submitBatch),
	}
}

func (broker *Broker) submitTask(ctx context.Context, call extensions.BrokerCall, request submitRequest) (any, error) {
	if len(request.Items) != 0 {
		return nil, extensions.ErrBrokerDenied
	}
	results, err := broker.submit(ctx, call, request.LibraryID, request.TaskName,
		[]submitItem{{IdempotencyKey: request.IdempotencyKey, Payload: request.Payload}})
	if err != nil {
		return nil, err
	}
	return results[0], nil
}

func (broker *Broker) submitBatch(ctx context.Context, call extensions.BrokerCall, request submitRequest) (any, error) {
	if request.IdempotencyKey != "" || len(request.Payload) != 0 || len(request.Items) == 0 || len(request.Items) > 100 {
		return nil, extensions.ErrBrokerDenied
	}
	results, err := broker.submit(ctx, call, request.LibraryID, request.TaskName, request.Items)
	if err != nil {
		return nil, err
	}
	return map[string]any{"jobs": results}, nil
}

func (broker *Broker) submit(ctx context.Context, call extensions.BrokerCall, libraryID, taskName string,
	items []submitItem) ([]map[string]any, error) {
	extensionID := call.ExtensionID
	if broker == nil || broker.service == nil || !identifier.MatchString(extensionID) ||
		!identifier.MatchString(libraryID) || !identifier.MatchString(taskName) {
		return nil, extensions.ErrBrokerDenied
	}
	results := make([]map[string]any, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		if !identifier.MatchString(item.IdempotencyKey) || len(item.Payload) == 0 || len(item.Payload) > 1<<20 ||
			!json.Valid(item.Payload) {
			return nil, extensions.ErrBrokerDenied
		}
		if _, duplicate := seen[item.IdempotencyKey]; duplicate {
			return nil, extensions.ErrBrokerDenied
		}
		seen[item.IdempotencyKey] = struct{}{}
		job, created, err := broker.service.StartExtensionTask(ctx, libraryID, jobs.StartExtensionTaskParams{
			ExtensionID: extensionID, TaskName: taskName, IdempotencyKey: item.IdempotencyKey,
			Payload: item.Payload, ActorSubject: "system:extension:" + extensionID, ActorRole: "system", EventTrace: call.Trace,
		})
		if err != nil {
			return nil, err
		}
		results = append(results, map[string]any{"jobId": job.ID, "created": created, "status": job.Status})
	}
	return results, nil
}

type Runner struct{ Registry *extensions.Registry }

func (runner Runner) RunExtensionTask(ctx context.Context, extensionID, taskName string, payload json.RawMessage,
	subject, role string) (json.RawMessage, error) {
	if runner.Registry == nil {
		return nil, extensions.ErrInvalid
	}
	response, err := runner.Registry.InvokeCapability(ctx, extensionID, "task", taskName, extensions.Invocation{
		Payload: payload, Subject: subject, Role: role,
	})
	if err != nil {
		return nil, err
	}
	if !response.OK || !json.Valid(response.Payload) {
		return nil, extensions.ErrInvalid
	}
	return response.Payload, nil
}
