package extensions

import (
	"context"

	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// admitSystemTask refuses a system-only task on the generic task path unless
// the invocation is the extension's own system actor. Core decides this
// before the credential is resolved or the runner is invoked, so the plugin
// never sees the call, and records the refusal on the task's audit surface
// like the catalog's other pre-runner failures. Which tasks are system-only
// is declared by the userdata catalog, which owns those task contracts.
func (registry *Registry) admitSystemTask(ctx context.Context, manifest Manifest, kind, name string, invocation Invocation) error {
	if kind != "task" && kind != "migration" || manifest.ID != UserDataPluginID {
		return nil
	}
	operation, systemOnly := userdata.SystemTask(name, invocation.Payload)
	if !systemOnly || invocation.Role == "system" && invocation.Subject == "system:extension:"+manifest.ID {
		return nil
	}
	refusal := registry.beginReleaseInvocation(manifest.ID, name, operation)
	refusal.rejected()
	refusal.finish(ctx)
	return ErrInvalid
}
