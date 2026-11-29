package extensions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

const (
	restoreActorA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	restoreActorB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func countersFile(values map[string]int64) string {
	counters := clearCounters{}
	for _, category := range userdata.Categories {
		counters[category] = values[category]
	}
	return string(counters.encode())
}

func pendingRestoreID(t *testing.T, registry *Registry) string {
	t.Helper()
	restoreID, pending, err := registry.readClearGenerationsRestore(UserDataPluginID)
	if err != nil || !pending {
		t.Fatalf("no pending advance: %v", err)
	}
	return restoreID
}

// The archive's counters and tombstones are merged upward into the current
// ones: per actor the larger value of every category and the larger
// high-water mark, for the union of actors; nothing is ever lowered.
func TestARestoreMergesClearGenerationsUpward(t *testing.T) {
	registry := restorableUserDataProvider(t)
	writeOwned(t, registry.Registry, "clear-generations/"+restoreActorA+".json", countersFile(map[string]int64{"history": 7, "playlists": 2}))
	writeOwned(t, registry.Registry, "clear-generations-established/"+restoreActorA+".json", `{"highWater":7,"advancedFor":"restore-old"}`)
	archive := ownedArchive(t, map[string]string{
		"data/clear-generations/" + restoreActorA + ".json":             countersFile(map[string]int64{"history": 3, "resume": 9}),
		"data/clear-generations-established/" + restoreActorA + ".json": `{"highWater":9}`,
		// An erased account that exists only as a tombstone.
		"data/clear-generations-established/" + restoreActorB + ".json": `{"highWater":12}`,
		"data/clear-generations/not-an-actor":                           "archived",
	})
	if err := registry.ImportOwnedData(context.Background(), UserDataPluginID, archive); err != nil {
		t.Fatal(err)
	}
	counters, err := parseClearCounters([]byte(readOwned(registry.Registry, "clear-generations/"+restoreActorA+".json")))
	if err != nil || counters["history"] != 7 || counters["resume"] != 9 || counters["playlists"] != 2 || counters["settings"] != 0 {
		t.Fatalf("merged counters %v %v", counters, err)
	}
	tombstone, err := parseClearTombstone([]byte(readOwned(registry.Registry, "clear-generations-established/"+restoreActorA+".json")))
	if err != nil || tombstone.HighWater != 9 || tombstone.AdvancedFor != "restore-old" {
		t.Fatalf("merged tombstone %#v %v", tombstone, err)
	}
	if readOwned(registry.Registry, "clear-generations-established/"+restoreActorB+".json") != `{"highWater":12}` {
		t.Fatal("an account present only as a tombstone in the archive was lost")
	}
	if readOwned(registry.Registry, "clear-generations/not-an-actor") != "<absent>" {
		t.Fatal("a file that is not an actor's came from the archive")
	}

	// A malformed counter file in the archive fails the restore and changes
	// nothing.
	before := ownedFiles(t, registry.Registry)
	err = registry.ImportOwnedData(context.Background(), UserDataPluginID, ownedArchive(t, map[string]string{
		"data/clear-generations/" + restoreActorA + ".json": `{"generations":{"history":-1}}`,
		"data/home-rails/actor.json":                        "replaced",
	}))
	if !errors.Is(err, ErrInvalid) || !mapsEqual(ownedFiles(t, registry.Registry), before) {
		t.Fatalf("a malformed archive counter: %v", err)
	}
}

func mapsEqual(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

// A fresh install restored from a bundle keeps every account the archive
// knows, including an erased one present only as a tombstone, so the advance
// finds it; and repeating the restore is still a no-op.
func TestAFreshBundleRestoreKeepsTombstonesAndRepeatsAsANoOp(t *testing.T) {
	ctx := context.Background()
	source := restorableUserDataProvider(t)
	writeOwned(t, source.Registry, "clear-generations/"+restoreActorA+".json", countersFile(map[string]int64{"history": 4}))
	writeOwned(t, source.Registry, "clear-generations-established/"+restoreActorA+".json", `{"highWater":4}`)
	writeOwned(t, source.Registry, "clear-generations-established/"+restoreActorB+".json", `{"highWater":11}`)
	writeOwned(t, source.Registry, "home-rails/actor.json", "rows")
	var packageArchive, ownedData, identity bytes.Buffer
	if err := source.ExportBackupPackage(ctx, UserDataPluginID, &packageArchive); err != nil {
		t.Fatal(err)
	}
	if err := source.Export(ctx, UserDataPluginID, &ownedData); err != nil {
		t.Fatal(err)
	}
	if err := source.ExportIdentity(ctx, &identity); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(ownedData.Bytes())
	base, err := NewRegistry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := base.RestoreIdentity(ctx, bytes.NewReader(identity.Bytes())); err != nil {
		t.Fatal(err)
	}
	restore := func() error {
		return base.RestoreBackupBundle(ctx, bytes.NewReader(packageArchive.Bytes()), bytes.NewReader(ownedData.Bytes()), hex.EncodeToString(sum[:]))
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if readOwned(base, "clear-generations-established/"+restoreActorB+".json") != `{"highWater":11}` {
		t.Fatal("the erased account's tombstone was lost on a fresh install")
	}
	before := ownedFiles(t, base)
	marker, _ := os.ReadFile(base.clearGenerationsMarker(UserDataPluginID))
	if err := restore(); err != nil {
		t.Fatalf("a repeated restore: %v", err)
	}
	again, _ := os.ReadFile(base.clearGenerationsMarker(UserDataPluginID))
	if !mapsEqual(ownedFiles(t, base), before) || string(again) != string(marker) {
		t.Fatal("a repeated restore changed the data or the pending advance")
	}
}

// An older settlement never removes a newer restore's marker: the marker is
// removed only while holding the lock restores publish under, and only when it
// still names the restore just advanced.
func TestAnOlderSettlementKeepsANewerRestoresMarker(t *testing.T) {
	registry := restorableUserDataProvider(t)
	if err := registry.importOwnedData(context.Background(), UserDataPluginID, ownedArchive(t, map[string]string{
		"data/home-rails/actor.json": "first"})); err != nil {
		t.Fatal(err)
	}
	first := pendingRestoreID(t, registry.Registry)
	newer, _ := json.Marshal(clearGenerationsRestore{RestoreID: "restore-newer"})
	previous := clearGenerationsAdvancedHook
	clearGenerationsAdvancedHook = func(r *Registry, id string) {
		// A newer restore's marker appears after the older advance finished.
		if err := atomicWriteFile(r.clearGenerationsMarker(id), newer, 0o600); err != nil {
			t.Error(err)
		}
	}
	item, err := registry.userDataStore(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	err = registry.settleRestoredClearGenerations(context.Background(), item, true)
	clearGenerationsAdvancedHook = previous
	if !errors.Is(err, errClearGenerationsAdvance) || pendingRestoreID(t, registry.Registry) != "restore-newer" {
		t.Fatalf("the newer marker was removed or not reported: %v", err)
	}
	// The next use runs the newer restore's advance.
	if _, err := registry.InvokeUserData(context.Background(), ActorSubject(true, "issuer", "subject"), "user",
		listContinueRequest("library-a")); err != nil {
		t.Fatalf("user data after the newer advance: %v", err)
	}
	ids := map[string]int{}
	for _, call := range advanceCalls(t, registry.Registry) {
		ids[call["restoreId"]]++
	}
	if ids[first] != 2 || ids["restore-newer"] != 2 || registry.restorePending(UserDataPluginID) {
		t.Fatalf("advances %v", ids)
	}
}

// A restore that starts while an advance runs waits for it, then publishes
// and runs its own advance; neither removes the other's marker.
func TestARestoreDuringAnAdvanceWaitsForIt(t *testing.T) {
	registry := restorableUserDataProvider(t)
	if err := registry.importOwnedData(context.Background(), UserDataPluginID, ownedArchive(t, map[string]string{
		"data/slow-advance": "1", "data/home-rails/actor.json": "first"})); err != nil {
		t.Fatal(err)
	}
	first := pendingRestoreID(t, registry.Registry)
	var settled error
	var group sync.WaitGroup
	group.Add(1)
	go func() {
		defer group.Done()
		_, settled = registry.UserDataProvider(context.Background())
	}()
	time.Sleep(100 * time.Millisecond)
	restored := registry.ImportOwnedData(context.Background(), UserDataPluginID, ownedArchive(t, map[string]string{
		"data/home-rails/actor.json": "second"}))
	group.Wait()
	if restored != nil {
		t.Fatalf("the second restore: %v", restored)
	}
	if settled != nil && !errors.Is(settled, userdata.ErrUnavailable) {
		t.Fatalf("the first settlement: %v", settled)
	}
	if registry.restorePending(UserDataPluginID) || readOwned(registry.Registry, "home-rails/actor.json") != "second" {
		t.Fatal("the second restore's advance did not complete")
	}
	calls := advanceCalls(t, registry.Registry)
	if len(calls) != 2 || calls[0]["restoreId"] == first || calls[0]["restoreId"] != calls[1]["restoreId"] {
		t.Fatalf("the second restore's calls: %v (first %s)", calls, first)
	}
}

// A call that passed the provider lookup before a restore published is still
// refused: the runner checks the pending advance under the workspace lock.
// The advance itself and the legacy handoff are exempt.
func TestTheRunnerRefusesUserDataWhileAnAdvanceIsPending(t *testing.T) {
	registry := restorableUserDataProvider(t)
	provider, err := registry.UserDataHost().Provider(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.importOwnedData(context.Background(), UserDataPluginID, ownedArchive(t, map[string]string{
		"data/home-rails/actor.json": "restored"})); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"contract": userdata.ContractV6, "operation": userdata.OpListContinue,
		"libraryIds": []string{"library-a"}, "limit": 1})
	call := userdata.Call{RequestID: userdata.NewRequestID(), Kind: "resource", Name: UserDataResource,
		Subject: ActorSubject(true, "issuer", "subject"), Role: "user", Method: "GET", Payload: payload}
	if _, err := registry.UserDataHost().Invoke(context.Background(), provider, call); !errors.Is(err, errUserDataRestorePending) {
		t.Fatalf("an admitted call during a pending advance: %v", err)
	}
	if reply, err := registry.UserDataHandoffHost().Invoke(context.Background(), provider, call); err != nil || !reply.OK {
		t.Fatalf("the legacy handoff during a pending advance: %#v %v", reply, err)
	}
	if !registry.restorePending(UserDataPluginID) {
		t.Fatal("the advance must still be pending")
	}
}

// While Core's legacy handoff has rows the advance is held: ordinary user
// data stays unavailable and nothing is advanced, but the handoff reads the
// generations as they were and imports. Once the handoff is done the next
// use advances. A restore is refused while the handoff is pending
// (TestARestoreIsRefusedAcrossTheLegacyHandoff), so here the restore
// publishes first and Core's legacy rows come back afterwards, as a restore
// of Core's database from before its handoff would bring them.
func TestTheAdvanceWaitsForTheLegacyHandoff(t *testing.T) {
	registry := restorableUserDataProvider(t)
	legacyPending := false
	registry.SetUserDataSettlementHold(func(context.Context) bool { return legacyPending })
	if err := registry.importOwnedData(context.Background(), UserDataPluginID, ownedArchive(t, map[string]string{
		"data/home-rails/actor.json": "restored"})); err != nil {
		t.Fatalf("a restore: %v", err)
	}
	legacyPending = true
	subject := ActorSubject(true, "issuer", "subject")
	if _, err := registry.InvokeUserData(context.Background(), subject, "user", listContinueRequest("library-a")); !errors.Is(err, userdata.ErrUnavailable) {
		t.Fatalf("ordinary user data while held: %v", err)
	}
	handoff := userdata.New(registry.UserDataHandoffHost())
	handoff.SetTimeout(successDeadline(userdata.DefaultTimeout))
	status, err := handoff.Invoke(context.Background(), subject, "user", userdata.Request{Operation: userdata.OpGetClearGenerations})
	if err != nil || status.ClearGenerations[userdata.CategoryHistory] != 1 || status.ClearGenerations[userdata.CategoryResume] != 0 {
		t.Fatalf("the handoff reads the generations as they were: %#v %v", status.ClearGenerations, err)
	}
	if _, err := handoff.Invoke(context.Background(), subject, "user", userdata.Request{Operation: userdata.OpImport,
		Resume:           []userdata.Resume{{LibraryID: "library-a", SceneID: "scene-a", PositionMS: 1, DurationMS: 2, UpdatedAt: time.Now()}},
		ClearGenerations: status.ClearGenerations}); err != nil {
		t.Fatalf("the handoff imports while the advance is held: %v", err)
	}
	if len(advanceCalls(t, registry.Registry)) != 0 || !registry.restorePending(UserDataPluginID) {
		t.Fatal("the advance ran while the handoff was pending")
	}
	legacyPending = false
	if _, err := registry.InvokeUserData(context.Background(), subject, "user", listContinueRequest("library-a")); err != nil {
		t.Fatalf("user data after the handoff: %v", err)
	}
	if calls := advanceCalls(t, registry.Registry); len(calls) != 2 || registry.restorePending(UserDataPluginID) {
		t.Fatalf("the held advance did not run: %v", calls)
	}
}
