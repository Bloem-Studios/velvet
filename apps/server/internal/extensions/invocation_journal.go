package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const durableInvocationJournalVersion = "extension-invocation-v1"

type durableInvocationJournal struct {
	Version       string         `json:"version"`
	ExtensionID   string         `json:"extensionId"`
	PackageDigest string         `json:"packageDigest"`
	Installation  time.Time      `json:"installationUpdatedAt"`
	ExpectedState State          `json:"expectedState"`
	Workspace     string         `json:"workspace"`
	Phase         string         `json:"phase"`
	Request       Request        `json:"request"`
	PendingBroker *BrokerRequest `json:"pendingBroker,omitempty"`
	Trace         []string       `json:"eventTrace,omitempty"`
}

func (registry *Registry) durableInvocationPath(id string) string {
	return filepath.Join(registry.extensionRoot(id), "runtime", "invocation.json")
}

func (registry *Registry) ensureNoDurableInvocation(id string) error {
	root, err := registry.openRecoveryRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	exists, err := recoveryEntryExists(root, invocationName(id))
	if err != nil {
		return err
	}
	if exists {
		return ErrRecoveryRequired
	}
	return nil
}

func (registry *Registry) writeDurableInvocation(item Installation, state State, workspace, phase string,
	request Request, pending *BrokerRequest) error {
	workspaceName := filepath.Base(workspace)
	if workspaceName == "." || workspaceName == string(filepath.Separator) ||
		!identifierPattern.MatchString(workspaceName) {
		return ErrInvalid
	}
	payload, err := json.Marshal(durableInvocationJournal{Version: durableInvocationJournalVersion,
		ExtensionID: item.Manifest.ID, PackageDigest: item.Digest, Installation: item.UpdatedAt,
		ExpectedState: state, Workspace: workspaceName, Phase: phase, Request: request, PendingBroker: pending, Trace: request.eventTrace})
	if err != nil {
		return err
	}
	path := registry.durableInvocationPath(item.Manifest.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicWriteFile(path, payload, 0o600)
}

func (registry *Registry) stageDurableInvocation(ctx context.Context, item Installation, workspace string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root := registry.extensionRoot(item.Manifest.ID)
	data, backup := filepath.Join(root, "data"), filepath.Join(root, "runtime", "previous-data")
	if err := os.RemoveAll(backup); err != nil {
		return err
	}
	if err := os.Rename(data, backup); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(workspace, data); err != nil {
		_ = os.Rename(backup, data)
		return err
	}
	return nil
}

func (registry *Registry) finishDurableInvocation(item Installation) error {
	root := registry.extensionRoot(item.Manifest.ID)
	if err := os.RemoveAll(filepath.Join(root, "runtime", "previous-data")); err != nil {
		return err
	}
	path := registry.durableInvocationPath(item.Manifest.ID)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (registry *Registry) rollbackDurableInvocation(item Installation) error {
	root := registry.extensionRoot(item.Manifest.ID)
	data, backup := filepath.Join(root, "data"), filepath.Join(root, "runtime", "previous-data")
	if _, err := os.Stat(backup); err == nil {
		if err := os.RemoveAll(data); err != nil {
			return err
		}
		if err := os.Rename(backup, data); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := registry.durableInvocationPath(item.Manifest.ID)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (registry *Registry) readDurableInvocation(item Installation, state State) (durableInvocationJournal, bool, error) {
	payload, err := registry.readRecoveryFile(invocationName(item.Manifest.ID), 64<<20)
	if errors.Is(err, os.ErrNotExist) {
		return durableInvocationJournal{}, false, nil
	}
	var journal durableInvocationJournal
	if err != nil || json.Unmarshal(payload, &journal) != nil || journal.Version != durableInvocationJournalVersion ||
		journal.ExtensionID != item.Manifest.ID || journal.PackageDigest != item.Digest ||
		!journal.Installation.Equal(item.UpdatedAt) || journal.ExpectedState != state ||
		!identifierPattern.MatchString(journal.Workspace) || journal.Request.Version != ContractVersion ||
		journal.Request.RequestID == "" {
		return durableInvocationJournal{}, false, fmt.Errorf("recover durable extension invocation: %w", ErrInvalid)
	}
	return journal, true, nil
}
