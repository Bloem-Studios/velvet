package extensions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// MaximumEventTrace bounds causal participants, including durable jobs.
const MaximumEventTrace = 16

// Event queues are host-owned and separate from a plugin's owned-data quota.
// The count also bounds the cost of reading pending sequence receipts.
const (
	maximumEventQueueBytes = 32 << 20
	maximumEventQueueFiles = 2048
	maximumEventQueueAge   = 30 * 24 * time.Hour
)

// EventQueueGap is an administrator-visible record that this subscription did
// not receive at least one committed event. The normal cursor never advances
// for a skipped event, because it represents guest acknowledgement.
type EventQueueGap struct {
	Reason              string     `json:"reason"`
	FirstEventDigest    string     `json:"firstEventDigest"`
	FirstSequence       int64      `json:"firstSequence"`
	LastSkippedSequence int64      `json:"lastSkippedSequence"`
	DetectedAt          time.Time  `json:"detectedAt"`
	PendingCount        int        `json:"pendingCount"`
	DeadCount           int        `json:"deadCount"`
	RetainedBytes       int64      `json:"retainedBytes"`
	RecoveryStartedAt   *time.Time `json:"recoveryStartedAt,omitempty"`
	DiscardedPending    int        `json:"discardedPending,omitempty"`
	DiscardedDead       int        `json:"discardedDead,omitempty"`
	ResolvedAt          *time.Time `json:"resolvedAt,omitempty"`
}

func (gap *EventQueueGap) active() bool { return gap != nil && gap.ResolvedAt == nil }

type eventQueueUsage struct {
	pending, dead int
	bytes         int64
	oldest        time.Time
}

func (registry *Registry) eventQueueUsage(id string) (eventQueueUsage, error) {
	var usage eventQueueUsage
	for _, bucket := range []string{"pending", "dead"} {
		directory := filepath.Join(registry.extensionRoot(id), "runtime", "events", bucket)
		entries, err := os.ReadDir(directory)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return usage, fmt.Errorf("read extension event %s queue: %w", bucket, err)
		}
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				return usage, fmt.Errorf("inspect extension event queue: %w", err)
			}
			if !info.Mode().IsRegular() {
				return usage, fmt.Errorf("extension event queue contains a non-file: %w", ErrInvalid)
			}
			if bucket == "pending" {
				usage.pending++
			} else {
				usage.dead++
			}
			usage.bytes += info.Size()
			if usage.oldest.IsZero() || info.ModTime().Before(usage.oldest) {
				usage.oldest = info.ModTime()
			}
		}
	}
	return usage, nil
}

func (usage eventQueueUsage) overflow(payloadBytes int, now time.Time) string {
	if usage.bytes+int64(payloadBytes) > maximumEventQueueBytes {
		return "retained_bytes"
	}
	if usage.pending+usage.dead+1 > maximumEventQueueFiles {
		return "retained_count"
	}
	if !usage.oldest.IsZero() && now.Sub(usage.oldest) > maximumEventQueueAge {
		return "retention_age"
	}
	return ""
}

// The installation registry persists the first gap before fanout reports a
// successful handoff to the SQL outbox. A retry sees the marker and is safe.
func (registry *Registry) quarantineEventSubscriber(id string, event Event, reason string, usage eventQueueUsage) error {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	items, err := registry.load()
	if err != nil {
		return err
	}
	index := findInstallation(items, id)
	if index < 0 {
		return nil
	}
	if items[index].EventQueueGap.active() {
		if event.Sequence > items[index].EventQueueGap.LastSkippedSequence {
			items[index].EventQueueGap.LastSkippedSequence = event.Sequence
			return registry.save(items)
		}
		return nil
	}
	digest := sha256.Sum256([]byte(event.ID))
	items[index].EventQueueGap = &EventQueueGap{
		Reason: reason, FirstEventDigest: hex.EncodeToString(digest[:]),
		FirstSequence: event.Sequence, LastSkippedSequence: event.Sequence, DetectedAt: time.Now().UTC(),
		PendingCount: usage.pending, DeadCount: usage.dead, RetainedBytes: usage.bytes,
	}
	if err := registry.save(items); err != nil {
		return fmt.Errorf("record extension event delivery gap: %w", err)
	}
	slog.Warn("extension event subscriber quarantined", "extension_id", id, "reason", reason)
	return nil
}

// Catalog outbox sequences are global and increasing. Keep the greatest
// skipped sequence durable before its SQL row may be acknowledged, so a retry
// after administrator resolution cannot enqueue a previously skipped event.
func (registry *Registry) recordSkippedEvent(id string, sequence int64) error {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	items, err := registry.load()
	if err != nil {
		return err
	}
	index := findInstallation(items, id)
	if index < 0 || !items[index].EventQueueGap.active() ||
		sequence <= items[index].EventQueueGap.LastSkippedSequence {
		return nil
	}
	items[index].EventQueueGap.LastSkippedSequence = sequence
	return registry.save(items)
}

// ResolveEventQueueGap is an explicit administrator acknowledgement that
// undelivered events and dead letters for this subscriber will be discarded.
// The durable recovery-start receipt keeps the subscriber quarantined through
// a crash or partial deletion. Later events can be queued only after the final
// resolved receipt is saved.
func (registry *Registry) ResolveEventQueueGap(ctx context.Context, id, expectedEventDigest string,
	acknowledgeLostEvents bool) (Installation, error) {
	if !acknowledgeLostEvents || !validDigest(expectedEventDigest) {
		return Installation{}, ErrInvalid
	}
	registry.deliveryMu.Lock()
	defer registry.deliveryMu.Unlock()
	workspaceLock := registry.workspaceLock(id)
	if err := lockContext(ctx, workspaceLock); err != nil {
		return Installation{}, err
	}
	defer workspaceLock.Unlock()
	registry.mu.Lock()
	defer registry.mu.Unlock()
	items, err := registry.load()
	if err != nil {
		return Installation{}, err
	}
	index := findInstallation(items, id)
	if index < 0 {
		return Installation{}, ErrNotFound
	}
	item := items[index]
	if err := updateOwned(ctx, item); err != nil {
		return Installation{}, err
	}
	gap := item.EventQueueGap
	if gap == nil || gap.FirstEventDigest != expectedEventDigest {
		return Installation{}, ErrConflict
	}
	if gap.ResolvedAt != nil {
		return item, nil
	}
	if gap.RecoveryStartedAt == nil {
		usage, err := registry.eventQueueUsage(id)
		if err != nil {
			return Installation{}, err
		}
		now := time.Now().UTC()
		gap.RecoveryStartedAt = &now
		gap.DiscardedPending = usage.pending
		gap.DiscardedDead = usage.dead
		items[index] = item
		if err := registry.save(items); err != nil {
			return Installation{}, fmt.Errorf("record extension event gap recovery: %w", err)
		}
	}
	for _, bucket := range []string{"pending", "dead"} {
		directory := filepath.Join(registry.extensionRoot(id), "runtime", "events", bucket)
		entries, err := os.ReadDir(directory)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Installation{}, err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return Installation{}, err
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() {
				return Installation{}, ErrInvalid
			}
			if err := os.Remove(filepath.Join(directory, entry.Name())); err != nil {
				return Installation{}, fmt.Errorf("discard acknowledged extension event: %w", err)
			}
		}
		if err := syncDirectory(directory); err != nil {
			return Installation{}, err
		}
	}
	now := time.Now().UTC()
	gap.ResolvedAt = &now
	items[index] = item
	if err := registry.save(items); err != nil {
		return Installation{}, fmt.Errorf("record resolved extension event gap: %w", err)
	}
	slog.Warn("extension event gap acknowledged", "extension_id", id,
		"discarded_pending", gap.DiscardedPending, "discarded_dead", gap.DiscardedDead)
	return item, nil
}

type eventTraceKey struct{}

// WithEventTrace attaches host-owned ancestry to catalog work. Callers
// must never derive this metadata from an extension request payload.
func WithEventTrace(ctx context.Context, trace []string) (context.Context, error) {
	if len(trace) > MaximumEventTrace {
		return nil, errors.New("catalog event ancestry exceeds its safe bound")
	}
	for _, id := range trace {
		if id == "" || len(id) > 160 {
			return nil, errors.New("catalog event ancestry is invalid")
		}
	}
	return context.WithValue(ctx, eventTraceKey{}, append([]string(nil), trace...)), nil
}

// EventTrace returns an independent copy so a broker cannot change its
// caller's ancestry or another continuation's metadata.
func EventTrace(ctx context.Context) []string {
	trace, _ := ctx.Value(eventTraceKey{}).([]string)
	return append([]string(nil), trace...)
}

type EventDelivery struct {
	Event       Event     `json:"event"`
	Attempts    int       `json:"attempts"`
	NextAttempt time.Time `json:"nextAttempt"`
}

func (registry *Registry) deliverAll(ctx context.Context) {
	items, err := registry.List(ctx)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("list extension event deliveries", "error", err)
		}
		return
	}
	for _, item := range items {
		if item.State != StateEnabled || !permissionsSubset([]Permission{PermissionEventsRead}, item.GrantedPermissions) {
			continue
		}
		if _, err := registry.DeliverEvents(ctx, item.Manifest.ID); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("deliver extension events", "extension_id", item.Manifest.ID, "error", err)
		}
	}
}

// PublishCommitted queues an event only after the caller's catalog transaction
// has committed. Admitted deliveries are durable, at-least-once, and ordered
// per extension by sequence. A quarantined subscription has an explicit gap.
// Disabled or ungranted extensions receive nothing.
func (registry *Registry) PublishCommitted(ctx context.Context, event Event) error {
	if err := event.ValidateFor(""); err != nil {
		return err
	}
	registry.deliveryMu.Lock()
	defer registry.deliveryMu.Unlock()
	return registry.publishCommittedLocked(ctx, event)
}

func (registry *Registry) publishCommittedLocked(ctx context.Context, event Event) error {
	items, err := registry.List(ctx)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.State != StateEnabled || !containsString(item.Manifest.Events, event.Type) ||
			!permissionsSubset([]Permission{PermissionEventsRead}, item.GrantedPermissions) {
			continue
		}
		if err := event.ValidateFor(item.Manifest.ID); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			continue
		}
		if item.EventQueueGap.active() {
			if err := registry.recordSkippedEvent(item.Manifest.ID, event.Sequence); err != nil {
				return fmt.Errorf("record skipped extension event: %w", err)
			}
			continue
		}
		if item.EventQueueGap != nil && item.EventQueueGap.ResolvedAt != nil &&
			event.Sequence <= item.EventQueueGap.LastSkippedSequence {
			continue
		}
		cursors, err := registry.loadEventCursors(item.Manifest.ID)
		if err != nil {
			return err
		}
		if event.Sequence <= cursors[event.OrderingKey] {
			continue
		}
		delivery := EventDelivery{Event: event, NextAttempt: time.Now().UTC()}
		payload, _ := json.Marshal(delivery)
		directory := filepath.Join(registry.extensionRoot(item.Manifest.ID), "runtime", "events", "pending")
		digest := sha256.Sum256([]byte(event.ID))
		name := fmt.Sprintf("%020d-%s.json", event.Sequence, hex.EncodeToString(digest[:8]))
		queuedPath := filepath.Join(directory, name)
		if info, err := os.Lstat(queuedPath); err == nil {
			if !info.Mode().IsRegular() || info.Size() > 2<<20 {
				return ErrInvalid
			}
			previous, err := os.ReadFile(queuedPath)
			if err != nil {
				return fmt.Errorf("read queued extension event: %w", err)
			}
			var queued EventDelivery
			if json.Unmarshal(previous, &queued) != nil || queued.Event.ValidateFor(item.Manifest.ID) != nil ||
				queued.Event.ID != event.ID || queued.Event.Sequence != event.Sequence ||
				queued.Event.OrderingKey != event.OrderingKey {
				return ErrInvalid
			}
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("inspect queued extension event: %w", err)
		}
		usage, err := registry.eventQueueUsage(item.Manifest.ID)
		if err != nil {
			return err
		}
		if reason := usage.overflow(len(payload), time.Now()); reason != "" {
			if err := registry.quarantineEventSubscriber(item.Manifest.ID, event, reason, usage); err != nil {
				return err
			}
			continue
		}
		pendingSequences, err := registry.pendingEventSequences(item.Manifest.ID)
		if err != nil {
			return err
		}
		if event.Sequence <= pendingSequences[event.OrderingKey] {
			continue
		}
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return fmt.Errorf("create extension event queue: %w", err)
		}
		if err := writeExclusive(queuedPath, payload); err != nil {
			return fmt.Errorf("queue extension event: %w", err)
		}
	}
	return nil
}

func (registry *Registry) pendingEventSequences(id string) (map[string]int64, error) {
	directory := filepath.Join(registry.extensionRoot(id), "runtime", "events", "pending")
	entries, err := os.ReadDir(directory)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]int64{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read pending extension events: %w", err)
	}
	sequences := map[string]int64{}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		payload, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil {
			return nil, err
		}
		var delivery EventDelivery
		if json.Unmarshal(payload, &delivery) != nil {
			return nil, errors.New("extension event queue contains an invalid event")
		}
		sequences[delivery.Event.OrderingKey] = max(sequences[delivery.Event.OrderingKey], delivery.Event.Sequence)
	}
	return sequences, nil
}

// DeliverEvents makes one ordered pass. A failure stops later delivery, keeping
// ordering deterministic; retry receipts survive restart. Exhausted events move
// to dead-letter retention for administrator inspection. The aggregate queue
// bound is enforced before new events are admitted.
func (registry *Registry) DeliverEvents(ctx context.Context, id string) (int, error) {
	registry.deliveryMu.Lock()
	defer registry.deliveryMu.Unlock()
	items, err := registry.List(ctx)
	if err != nil {
		return 0, err
	}
	index := findInstallation(items, id)
	if index < 0 {
		return 0, ErrNotFound
	}
	item := items[index]
	if item.State != StateEnabled || !permissionsSubset([]Permission{PermissionEventsRead}, item.GrantedPermissions) {
		return 0, ErrInvalid
	}
	if item.EventQueueGap.active() {
		return 0, nil
	}
	directory := filepath.Join(registry.extensionRoot(id), "runtime", "events", "pending")
	cursors, err := registry.loadEventCursors(id)
	if err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(directory)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read extension event queue: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	delivered := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return delivered, err
		}
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		filePath := filepath.Join(directory, entry.Name())
		payload, err := os.ReadFile(filePath)
		if err != nil {
			return delivered, fmt.Errorf("read extension event: %w", err)
		}
		var delivery EventDelivery
		if json.Unmarshal(payload, &delivery) != nil || delivery.Event.ValidateFor(id) != nil {
			return delivered, errors.New("extension event queue contains an invalid event")
		}
		if delivery.Event.Sequence <= cursors[delivery.Event.OrderingKey] {
			if err := os.Remove(filePath); err != nil {
				return delivered, fmt.Errorf("remove acknowledged extension event: %w", err)
			}
			continue
		}
		if delivery.NextAttempt.After(time.Now()) {
			break
		}
		eventPayload, _ := json.Marshal(delivery.Event)
		invocationContext, err := WithEventTrace(ctx, delivery.Event.Trace)
		if err != nil {
			return delivered, err
		}
		response, invokeErr := registry.InvokeCapability(invocationContext, id, "event", delivery.Event.Type,
			Invocation{Payload: eventPayload})
		if invokeErr == nil && response.OK {
			cursors[delivery.Event.OrderingKey] = delivery.Event.Sequence
			if err := registry.saveEventCursors(id, cursors); err != nil {
				return delivered, err
			}
			if err := os.Remove(filePath); err != nil {
				return delivered, fmt.Errorf("acknowledge extension event: %w", err)
			}
			delivered++
			continue
		}
		delivery.Attempts++
		if invokeErr != nil {
			slog.Error("extension event invocation failed", "extension_id", id, "event_id", delivery.Event.ID, "error", invokeErr)
		}
		if delivery.Attempts > item.Manifest.Limits.MaxEventRetries {
			dead := filepath.Join(registry.extensionRoot(id), "runtime", "events", "dead")
			if err := os.MkdirAll(dead, 0o700); err != nil {
				return delivered, fmt.Errorf("create extension dead-letter queue: %w", err)
			}
			if err := os.Rename(filePath, filepath.Join(dead, entry.Name())); err != nil {
				return delivered, fmt.Errorf("dead-letter extension event: %w", err)
			}
			continue
		}
		delivery.NextAttempt = time.Now().UTC().Add(time.Duration(1<<min(delivery.Attempts-1, 6)) * time.Second)
		updated, _ := json.Marshal(delivery)
		usage, err := registry.eventQueueUsage(id)
		if err != nil {
			return delivered, err
		}
		if usage.bytes+int64(len(updated)-len(payload)) > maximumEventQueueBytes {
			if err := registry.quarantineEventSubscriber(id, delivery.Event, "retained_bytes", usage); err != nil {
				return delivered, err
			}
			return delivered, nil
		}
		if err := replaceFile(filePath, updated, 0o600); err != nil {
			return delivered, fmt.Errorf("record extension event retry: %w", err)
		}
		break
	}
	return delivered, nil
}

func (registry *Registry) loadEventCursors(id string) (map[string]int64, error) {
	path := filepath.Join(registry.extensionRoot(id), "runtime", "events", "cursors.json")
	payload, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]int64{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read extension event cursors: %w", err)
	}
	cursors := map[string]int64{}
	if err := json.Unmarshal(payload, &cursors); err != nil {
		return nil, fmt.Errorf("decode extension event cursors: %w", err)
	}
	return cursors, nil
}

func (registry *Registry) saveEventCursors(id string, cursors map[string]int64) error {
	directory := filepath.Join(registry.extensionRoot(id), "runtime", "events")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create extension event cursor directory: %w", err)
	}
	payload, _ := json.Marshal(cursors)
	if err := replaceFile(filepath.Join(directory, "cursors.json"), payload, 0o600); err != nil {
		return fmt.Errorf("save extension event cursors: %w", err)
	}
	return nil
}

func writeExclusive(path string, payload []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := file.Write(payload); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return syncDirectory(filepath.Dir(path))
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := directory.Sync(); err != nil {
		_ = directory.Close()
		return err
	}
	return directory.Close()
}

func replaceFile(path string, payload []byte, mode fs.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".replace-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(payload); err == nil {
		err = temporary.Sync()
	}
	closeErr := temporary.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temporaryPath, path)
}
