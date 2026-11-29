package extensions

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensionbroker"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// releaseAuditSource is the performer-releases source's audit surface,
// recorded as a capability operation (extension.capability.<surface>.<operation>)
// beside the userdata catalog's release-following and release-schedule.
const releaseAuditSource = releaseSourceResource

// releaseInvocation is one audited performer-releases source call. It
// records exactly one event when finished, whether the call failed before
// the runner was invoked or after. The event carries the extension, request
// ID, surface, operation and outcome only: never performer or source
// identifiers, URLs or bodies.
type releaseInvocation struct {
	registry    *Registry
	extensionID string
	surface     string
	operation   string
	requestID   string
	outcome     string
}

// beginReleaseInvocation starts an audited call. extensionID is the plugin
// expected to serve it, known before any installation lookup so failures to
// find one are still attributed. operation must come from a closed set.
func (registry *Registry) beginReleaseInvocation(extensionID, surface, operation string) *releaseInvocation {
	return &releaseInvocation{registry: registry, extensionID: extensionID, surface: surface,
		operation: operation, requestID: userdata.NewRequestID(), outcome: "failed"}
}

// rejected marks Core refusing the request; denied marks no serving source.
// Any other early return stays failed.
func (invocation *releaseInvocation) rejected() { invocation.outcome = "rejected" }
func (invocation *releaseInvocation) denied()   { invocation.outcome = "denied" }

// ran classifies the runner's answer. A later decode failure must call
// failed so the audit reflects what the caller received.
func (invocation *releaseInvocation) ran(ctx context.Context, response Response, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (err != nil && ctx.Err() != nil):
		invocation.outcome = "deadline_exceeded"
	case err != nil:
		invocation.outcome = "failed"
	case !response.OK:
		invocation.outcome = "rejected"
	default:
		invocation.outcome = "completed"
	}
}

func (invocation *releaseInvocation) failed() { invocation.outcome = "failed" }

// finish records the event. Audit failure never changes the call's result,
// matching user-data invocations.
func (invocation *releaseInvocation) finish(ctx context.Context) {
	if invocation.registry == nil {
		return
	}
	invocation.registry.hostMu.RLock()
	audit := invocation.registry.capabilityAudit
	invocation.registry.hostMu.RUnlock()
	if audit == nil {
		return
	}
	if err := audit.RecordExtensionBrokerAudit(context.WithoutCancel(ctx), extensionbroker.AuditEvent{
		ContractVersion: extensionbroker.ContractVersion, ExtensionID: invocation.extensionID,
		RequestID: invocation.requestID, Method: invocation.operation, Host: invocation.surface,
		Outcome: invocation.outcome, OccurredAt: time.Now().UTC(),
	}); err != nil {
		slog.Warn("release audit failed", "request_id", invocation.requestID, "outcome", invocation.outcome, "error", err)
	}
}
