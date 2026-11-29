package extensions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// The handoff's evidence reads the plugin's files as the plugin does. An
// account the plugin never saw, and a freshly established one (all zeros,
// high-water 0), show every category never cleared; the reported case, counters
// lost after an erase (high-water 100) and older all-zero counters restored,
// shows none, and so do a non-zero category and lost counters.
func TestUserDataClearEvidence(t *testing.T) {
	registry := restorableUserDataProvider(t)
	ctx := context.Background()
	subject := ActorSubject(true, "https://issuer.example", "alice")
	actor, err := registry.extensionActor(UserDataPluginID, subject, "user")
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := registry.UserDataClearEvidence(ctx, subject)
	if err != nil || !evidence.NeverCleared(userdata.CategoryResume) || evidence.Established {
		t.Fatalf("an unknown account: %#v %v", evidence, err)
	}
	writeOwned(t, registry.Registry, "clear-generations/"+actor.ID+".json", countersFile(nil))
	writeOwned(t, registry.Registry, "clear-generations-established/"+actor.ID+".json", `{"highWater":0}`)
	evidence, err = registry.UserDataClearEvidence(ctx, subject)
	if err != nil || !evidence.NeverCleared(userdata.CategoryResume) || !evidence.NeverCleared(userdata.CategorySceneFavorites) {
		t.Fatalf("a freshly established account: %#v %v", evidence, err)
	}

	// Lost counters behind a tombstone, then a restore of older zeros.
	if err := registry.importOwnedData(ctx, UserDataPluginID, ownedArchive(t, map[string]string{
		"data/clear-generations-established/" + actor.ID + ".json": `{"highWater":100}`})); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(registry.extensionRoot(UserDataPluginID), "data", "clear-generations", actor.ID+".json")); err != nil {
		t.Fatal(err)
	}
	evidence, err = registry.UserDataClearEvidence(ctx, subject)
	if err != nil || evidence.NeverCleared(userdata.CategoryResume) {
		t.Fatalf("lost counters: %#v %v", evidence, err)
	}
	if err := registry.importOwnedData(ctx, UserDataPluginID, ownedArchive(t, map[string]string{
		"data/clear-generations/" + actor.ID + ".json":             countersFile(nil),
		"data/clear-generations-established/" + actor.ID + ".json": `{"highWater":0}`})); err != nil {
		t.Fatal(err)
	}
	evidence, err = registry.UserDataClearEvidence(ctx, subject)
	if err != nil || evidence.HighWater != 100 || evidence.Counters[userdata.CategoryResume] != 0 ||
		evidence.NeverCleared(userdata.CategoryResume) || evidence.NeverCleared(userdata.CategorySceneFavorites) {
		t.Fatalf("restored zeros under a higher high-water mark: %#v %v", evidence, err)
	}

	writeOwned(t, registry.Registry, "clear-generations/"+actor.ID+".json", countersFile(map[string]int64{"scene_favorites": 100}))
	evidence, err = registry.UserDataClearEvidence(ctx, subject)
	if err != nil || !evidence.NeverCleared(userdata.CategoryResume) || evidence.NeverCleared(userdata.CategorySceneFavorites) {
		t.Fatalf("one cleared category: %#v %v", evidence, err)
	}
	writeOwned(t, registry.Registry, "clear-generations/"+actor.ID+".json", "{")
	if _, err := registry.UserDataClearEvidence(ctx, subject); err == nil {
		t.Fatal("a malformed counter file is an error")
	}
}

// A tombstone's restore record must have the plugin's exact format; anything
// else fails the restore before it is published.
func TestARestoreRefusesAMalformedTombstoneRestoreID(t *testing.T) {
	registry := restorableUserDataProvider(t)
	before := ownedFiles(t, registry.Registry)
	for _, tombstone := range []string{`{"highWater":7,"advancedFor":" "}`, `{"highWater":7,"advancedFor":"-x"}`,
		`{"highWater":7,"advancedFor":"a b"}`, `{"highWater":7,"advancedFor":""}`} {
		err := registry.ImportOwnedData(context.Background(), UserDataPluginID, ownedArchive(t, map[string]string{
			"data/clear-generations-established/" + restoreActorA + ".json": tombstone,
			"data/home-rails/actor.json":                                    "replaced"}))
		if !errors.Is(err, ErrInvalid) || !mapsEqual(ownedFiles(t, registry.Registry), before) {
			t.Fatalf("%s: %v", tombstone, err)
		}
	}
	if err := registry.ImportOwnedData(context.Background(), UserDataPluginID, ownedArchive(t, map[string]string{
		"data/clear-generations-established/" + restoreActorA + ".json": `{"highWater":7,"advancedFor":"restore-0a1.b:c_d-e"}`})); err != nil {
		t.Fatalf("a well-formed restore record: %v", err)
	}
}

// A repeated bundle restore over a malformed current counter file reports it
// as invalid rather than as a conflict.
func TestARepeatedBundleRestoreReportsMalformedCurrentCounters(t *testing.T) {
	ctx := context.Background()
	source := restorableUserDataProvider(t)
	writeOwned(t, source.Registry, "clear-generations/"+restoreActorA+".json", countersFile(map[string]int64{"history": 4}))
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
	writeOwned(t, base, "clear-generations/"+restoreActorA+".json", "{")
	if err := restore(); !errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) {
		t.Fatalf("a malformed current counter file: %v", err)
	}
}
