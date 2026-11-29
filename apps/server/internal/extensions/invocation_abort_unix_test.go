//go:build linux || darwin

package extensions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestRecoveryRefusesFIFOAndUnreadableEvidenceWithoutBlocking(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"fifo", "unreadable"} {
		t.Run(scenario, func(t *testing.T) {
			registry, item, input := recoveryFixture(t, []byte("evidence"))
			name := registry.durableInvocationPath(item.Manifest.ID)
			if scenario == "fifo" {
				if err := os.Remove(name); err != nil {
					t.Fatal(err)
				}
				if err := unix.Mkfifo(name, 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Chmod(name, 0); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(name, 0600)
				probe, err := os.Open(name)
				if err == nil {
					probe.Close()
					t.Skip("host identity can read mode-000 evidence")
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if _, err := registry.Enable(ctx, item.Manifest.ID); !errors.Is(err, ErrRecoveryRequired) {
				t.Fatalf("special evidence not fenced: %v", err)
			}
			if _, err := registry.AbortInvocation(ctx, item.Manifest.ID, input); err == nil {
				t.Fatal("unsafe evidence archived")
			}
			projection := registry.InspectInvocationRecovery(ctx, item)
			if projection == nil || projection.Status != "invalid" || projection.JournalToken != "" {
				t.Fatalf("unsafe action projected: %+v", projection)
			}
			archive := filepath.Join(registry.root, "recovery", item.Manifest.ID, input.JournalToken, "invocation.json")
			if _, err := os.Lstat(archive); !os.IsNotExist(err) {
				t.Fatalf("unsafe evidence moved: %v", err)
			}
		})
	}
}

func TestDisablePublicationFailureIsAnErrorAndCanBeRetried(t *testing.T) {
	t.Parallel()
	registry, item, _ := recoveryFixture(t, []byte("evidence"))
	ctx := context.Background()
	id := item.Manifest.ID
	if err := os.Remove(registry.durableInvocationPath(id)); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(registry.root, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(registry.root, 0700)
	probe, probeErr := os.CreateTemp(registry.root, ".permission-probe-")
	if probeErr == nil {
		name := probe.Name()
		probe.Close()
		os.Remove(name)
		t.Skip("host identity can publish in a read-only directory")
	}
	if _, err := registry.Disable(ctx, id); err == nil || errors.Is(err, ErrConflict) {
		t.Fatalf("failed publication falsely succeeded or returned a state conflict: %v", err)
	}
	if err := os.Chmod(registry.root, 0700); err != nil {
		t.Fatal(err)
	}
	disabled, err := registry.Disable(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := NewRegistry(registry.root)
	if err != nil {
		t.Fatal(err)
	}
	again, err := reopened.Disable(ctx, id)
	if err != nil || !again.UpdatedAt.Equal(disabled.UpdatedAt) || again.State != StateDisabled {
		t.Fatalf("durable retry changed disabled authority: %+v %v", again, err)
	}
}
