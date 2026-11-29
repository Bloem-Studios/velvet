package extensions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

var (
	ErrRecoveryRequired = fmt.Errorf("extension invocation recovery required: %w", ErrConflict)
	ErrRecoveryConflict = fmt.Errorf("extension invocation recovery conflict: %w", ErrConflict)
	ErrRecoveryBusy     = fmt.Errorf("extension invocation recovery busy: %w", ErrConflict)
	ErrInvalidRecovery  = errors.New("extension recovery request invalid")
)

type AbortInvocationRequest struct {
	ExpectedDigest              string    `json:"expectedDigest"`
	ExpectedUpdatedAt           time.Time `json:"expectedUpdatedAt"`
	JournalToken                string    `json:"journalToken"`
	AcknowledgePreservedEffects bool      `json:"acknowledgePreservedEffects"`
}

type InvocationAbortReceipt struct {
	ExtensionID       string    `json:"extensionId"`
	ExpectedDigest    string    `json:"expectedDigest"`
	ExpectedUpdatedAt time.Time `json:"expectedUpdatedAt"`
	JournalToken      string    `json:"journalToken"`
	Outcome           string    `json:"outcome"`
	Effects           string    `json:"effects"`
	RecordedAt        time.Time `json:"recordedAt"`
	StateAtResolution State     `json:"stateAtResolution"`
}

type storedInvocationAbort struct {
	InvocationAbortReceipt
	AcknowledgePreservedEffects bool `json:"acknowledgePreservedEffects"`
}

type InvocationRecovery struct {
	Status       string `json:"status"`
	Phase        string `json:"phase,omitempty"`
	JournalToken string `json:"journalToken,omitempty"`
}

func recoveryLiveData(root *os.Root, id string) error {
	name := path.Join("installed", id, "data")
	if err := recoveryParents(root, name); err != nil {
		return err
	}
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrRecoveryConflict
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrRecoveryConflict
	}
	return nil
}

func noProtectedRestore(root *os.Root, id string) error {
	exists, err := recoveryEntryExists(root, protectedRestoreName(id))
	if err != nil {
		return err
	}
	if exists {
		return ErrRecoveryConflict
	}
	return nil
}

// InspectInvocationRecovery is an admin-only projection. It never changes the
// registry or interprets diagnostic phase as execution authority. A stale list
// generation is omitted rather than paired with newly inspected evidence.
func (registry *Registry) InspectInvocationRecovery(ctx context.Context, item Installation) *InvocationRecovery {
	if item.State != StateDisabled {
		return nil
	}
	lock := registry.workspaceLock(item.Manifest.ID)
	// Listing is observational: an export, migration, or other long-running
	// operation must not make the entire admin list wait on this workspace.
	if !lock.TryLock() {
		return nil
	}
	defer lock.Unlock()
	items, err := registry.List(ctx)
	if err != nil {
		return &InvocationRecovery{Status: "invalid"}
	}
	index := findInstallation(items, item.Manifest.ID)
	if index < 0 || !sameInvocationAuthority(items[index], item) {
		return nil
	}
	root, err := registry.openRecoveryRoot()
	invalid := &InvocationRecovery{Status: "invalid"}
	if err != nil {
		return invalid
	}
	defer root.Close()
	exists, err := recoveryEntryExists(root, invocationName(item.Manifest.ID))
	if err != nil {
		return invalid
	}
	if !exists {
		return nil
	}
	if noProtectedRestore(root, item.Manifest.ID) != nil || recoveryLiveData(root, item.Manifest.ID) != nil {
		return invalid
	}
	file, _, err := openRecoveryRegular(root, invocationName(item.Manifest.ID))
	if err != nil {
		return invalid
	}
	defer file.Close()
	token, err := hashRecoveryFile(ctx, file)
	if err != nil {
		return invalid
	}
	invalid.JournalToken = token
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return invalid
	}
	payload, err := io.ReadAll(io.LimitReader(file, 2<<20+1))
	if err != nil || len(payload) > 2<<20 {
		return invalid
	}
	var diagnostic struct {
		Phase string `json:"phase"`
	}
	if json.Unmarshal(payload, &diagnostic) != nil {
		return invalid
	}
	switch diagnostic.Phase {
	case "module-pending", "broker-pending", "resume":
		return &InvocationRecovery{Status: "required", Phase: diagnostic.Phase, JournalToken: token}
	default:
		return invalid
	}
}

func abortReceiptMatches(stored storedInvocationAbort, id string, input AbortInvocationRequest) bool {
	return stored.ExtensionID == id && stored.ExpectedDigest == input.ExpectedDigest &&
		stored.ExpectedUpdatedAt.Equal(input.ExpectedUpdatedAt) && stored.JournalToken == input.JournalToken &&
		stored.AcknowledgePreservedEffects && stored.Outcome == "aborted_preserving_effects" &&
		stored.Effects == "unknown_or_partial" && stored.StateAtResolution == StateDisabled && !stored.RecordedAt.IsZero()
}

func readAbortReceipt(root *os.Root, name string) (storedInvocationAbort, error) {
	file, _, err := openRecoveryRegular(root, name)
	if err != nil {
		return storedInvocationAbort{}, err
	}
	defer file.Close()
	payload, err := io.ReadAll(io.LimitReader(file, 16385))
	if err != nil {
		return storedInvocationAbort{}, err
	}
	var stored storedInvocationAbort
	if len(payload) > 16384 || json.Unmarshal(payload, &stored) != nil {
		return stored, ErrRecoveryConflict
	}
	return stored, nil
}

func cleanAbortTemps(root *os.Root, directory string) error {
	// Only our own incomplete temp entries are cleaned; no evidence is removed.
	handle, err := root.Open(directory)
	if err != nil {
		return err
	}
	entries, err := handle.ReadDir(-1)
	closeErr := handle.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".receipt-") {
			if !entry.Type().IsRegular() {
				return ErrRecoveryConflict
			}
			if err := root.Remove(path.Join(directory, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeAbortReceipt(root *os.Root, directory string, stored storedInvocationAbort) error {
	var err error
	var closeErr error
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	name := path.Join(directory, ".receipt-"+hex.EncodeToString(nonce[:]))
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	payload, err := json.Marshal(stored)
	if err == nil {
		_, err = file.Write(payload)
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr = file.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return err
	}
	if err = root.Rename(name, path.Join(directory, "receipt.json")); err != nil {
		return err
	}
	return syncRecoveryDirectory(root, directory)
}

// AbortInvocation abandons only the live continuation. It never launches a
// guest, dispatches a broker, restores a workspace, or changes owned data.
// The journal rename is the single commit; receipt-only evidence is inert.
func (registry *Registry) AbortInvocation(ctx context.Context, id string, input AbortInvocationRequest) (InvocationAbortReceipt, error) {
	if !identifierPattern.MatchString(id) || !validDigest(input.ExpectedDigest) || !validDigest(input.JournalToken) ||
		input.ExpectedUpdatedAt.IsZero() || !input.AcknowledgePreservedEffects {
		return InvocationAbortReceipt{}, ErrInvalidRecovery
	}
	lock := registry.workspaceLock(id)
	if err := lockContext(ctx, lock); err != nil {
		return InvocationAbortReceipt{}, err
	}
	defer lock.Unlock()
	registry.mu.Lock()
	defer registry.mu.Unlock()
	items, err := registry.load()
	if err != nil {
		return InvocationAbortReceipt{}, err
	}
	// Completed retries can outlive uninstall-retain or a later approval.
	root, err := registry.openRecoveryRoot()
	if err != nil {
		return InvocationAbortReceipt{}, err
	}
	defer root.Close()
	live := invocationName(id)
	directory := path.Join("recovery", id, input.JournalToken)
	archive := path.Join(directory, "invocation.json")
	liveExists, err := recoveryEntryExists(root, live)
	if err != nil {
		return InvocationAbortReceipt{}, err
	}
	archiveExists, err := recoveryEntryExists(root, archive)
	if err != nil {
		return InvocationAbortReceipt{}, err
	}
	runner := registry.sharedRunner()
	runner.mu.Lock()
	active := runner.active[id]
	runner.mu.Unlock()
	if archiveExists {
		if liveExists {
			return InvocationAbortReceipt{}, ErrRecoveryConflict
		}
		file, _, err := openRecoveryRegular(root, archive)
		if err != nil {
			return InvocationAbortReceipt{}, err
		}
		token, hashErr := hashRecoveryFile(ctx, file)
		closeErr := file.Close()
		if err = errors.Join(hashErr, closeErr); err != nil {
			return InvocationAbortReceipt{}, err
		}
		if token != input.JournalToken {
			return InvocationAbortReceipt{}, ErrRecoveryConflict
		}
		stored, err := readAbortReceipt(root, path.Join(directory, "receipt.json"))
		if errors.Is(err, fs.ErrNotExist) {
			err = ErrRecoveryConflict
		}
		if err != nil {
			return InvocationAbortReceipt{}, err
		}
		if !abortReceiptMatches(stored, id, input) {
			return InvocationAbortReceipt{}, ErrRecoveryConflict
		}
		if err = noProtectedRestore(root, id); err != nil {
			return InvocationAbortReceipt{}, err
		}
		if active != 0 {
			return InvocationAbortReceipt{}, ErrRecoveryBusy
		}
		if err = syncAbortDirectories(root, live, directory); err != nil {
			return InvocationAbortReceipt{}, err
		}
		return stored.InvocationAbortReceipt, nil
	}
	index := findInstallation(items, id)
	if index < 0 {
		retained, err := recoveryEntryExists(root, path.Join(directory, "receipt.json"))
		if err != nil {
			return InvocationAbortReceipt{}, err
		}
		if retained {
			return InvocationAbortReceipt{}, ErrRecoveryConflict
		}
		return InvocationAbortReceipt{}, ErrNotFound
	}
	item := items[index]
	if item.State != StateDisabled || item.Digest != input.ExpectedDigest || !item.UpdatedAt.Equal(input.ExpectedUpdatedAt) || !liveExists {
		return InvocationAbortReceipt{}, ErrRecoveryConflict
	}
	if active != 0 {
		return InvocationAbortReceipt{}, ErrRecoveryBusy
	}
	if err = noProtectedRestore(root, id); err != nil {
		return InvocationAbortReceipt{}, err
	}
	if err = recoveryLiveData(root, id); err != nil {
		return InvocationAbortReceipt{}, err
	}
	file, info, err := openRecoveryRegular(root, live)
	if err != nil {
		return InvocationAbortReceipt{}, err
	}
	defer file.Close()
	token, err := hashRecoveryFile(ctx, file)
	if err != nil {
		return InvocationAbortReceipt{}, err
	}
	if token != input.JournalToken {
		return InvocationAbortReceipt{}, ErrRecoveryConflict
	}
	// New evidence directories are named by the server-computed descriptor hash.
	directory = path.Join("recovery", id, token)
	if info.Mode().Perm() != 0o600 {
		if err = file.Chmod(0o600); err != nil {
			return InvocationAbortReceipt{}, err
		}
	}
	if err = file.Sync(); err != nil {
		return InvocationAbortReceipt{}, err
	}
	if err = makeRecoveryDirectory(root, directory); err != nil {
		return InvocationAbortReceipt{}, err
	}
	if err = cleanAbortTemps(root, directory); err != nil {
		return InvocationAbortReceipt{}, err
	}
	receiptName := path.Join(directory, "receipt.json")
	stored, readErr := readAbortReceipt(root, receiptName)
	if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
		return InvocationAbortReceipt{}, readErr
	}
	if !abortReceiptMatches(stored, id, input) {
		stored = storedInvocationAbort{InvocationAbortReceipt: InvocationAbortReceipt{ExtensionID: id, ExpectedDigest: input.ExpectedDigest,
			ExpectedUpdatedAt: input.ExpectedUpdatedAt, JournalToken: token, Outcome: "aborted_preserving_effects", Effects: "unknown_or_partial",
			RecordedAt: time.Now().UTC(), StateAtResolution: StateDisabled}, AcknowledgePreservedEffects: true}
		if err = writeAbortReceipt(root, directory, stored); err != nil {
			return InvocationAbortReceipt{}, err
		}
	} else if err = syncRecoveryDirectory(root, directory); err != nil {
		return InvocationAbortReceipt{}, err
	}
	if err = ctx.Err(); err != nil {
		return InvocationAbortReceipt{}, err
	}
	current, err := root.Lstat(live)
	if err != nil {
		return InvocationAbortReceipt{}, err
	}
	if !current.Mode().IsRegular() || !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return InvocationAbortReceipt{}, ErrRecoveryConflict
	}
	// No copy/delete fallback, including EXDEV. Do not undo a visible commit
	// if either subsequent directory sync fails.
	if err = root.Rename(live, archive); err != nil {
		return InvocationAbortReceipt{}, err
	}
	if err = syncAbortDirectories(root, live, directory); err != nil {
		return InvocationAbortReceipt{}, err
	}
	return stored.InvocationAbortReceipt, nil
}

func syncAbortDirectories(root *os.Root, live, directory string) error {
	source := path.Dir(live)
	_, err := recoveryEntryExists(root, path.Join(source, ".sync"))
	if err != nil {
		return err
	}
	// Runtime may have been removed by a later authorized lifecycle operation.
	if _, err := root.Lstat(source); err == nil {
		if err = syncRecoveryDirectory(root, source); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return syncRecoveryDirectory(root, directory)
}

// Permanent deletion removes raw journals, retaining only the redacted outcome.
// A receipt without an archive is inert, so a retry after purge conflicts.
func (registry *Registry) purgeInvocationEvidence(ctx context.Context, id string) error {
	root, err := registry.openRecoveryRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	directory := path.Join("recovery", id)
	if err := recoveryParents(root, path.Join(directory, ".entry")); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	handle, err := root.Open(directory)
	if err != nil {
		return err
	}
	entries, err := handle.ReadDir(-1)
	closeErr := handle.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !validDigest(entry.Name()) || !entry.IsDir() {
			return ErrRecoveryConflict
		}
		name := path.Join(directory, entry.Name(), "invocation.json")
		exists, err := recoveryEntryExists(root, name)
		if err != nil {
			return err
		}
		if exists {
			info, err := root.Lstat(name)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return ErrRecoveryConflict
			}
			if err := root.Remove(name); err != nil {
				return err
			}
		}
		if err := syncRecoveryDirectory(root, path.Dir(name)); err != nil {
			return err
		}
	}
	return nil
}
