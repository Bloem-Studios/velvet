package extensions

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// restorableUserDataProvider is a home-rails.v6 user-data store that declares
// the clear-generations system task.
func restorableUserDataProvider(t *testing.T) *userDataTestHost {
	t.Helper()
	manifest := userDataProviderManifest(UserDataPluginID)
	manifest.ResourceContracts = map[string][]string{UserDataResource: {userdata.ContractV6}}
	manifest.Tasks = []string{userdata.ClearGenerationsTask}
	registry, _ := enabledUserDataProviderWith(t, manifest, []Permission{PermissionUserData})
	return registry
}

func ownedArchive(t *testing.T, files map[string]string) *bytes.Reader {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for name, content := range files {
		writer, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buffer.Bytes())
}

func writeOwned(t *testing.T, registry *Registry, relative, content string) {
	t.Helper()
	path := filepath.Join(registry.extensionRoot(UserDataPluginID), "data", filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readOwned(registry *Registry, relative string) string {
	content, err := os.ReadFile(filepath.Join(registry.extensionRoot(UserDataPluginID), "data", filepath.FromSlash(relative)))
	if err != nil {
		return "<absent>"
	}
	return string(content)
}

// advanceCalls are the clear-generations task payloads the fake received.
func advanceCalls(t *testing.T, registry *Registry) []map[string]string {
	t.Helper()
	calls := []map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(readOwned(registry, "clear-generations-calls.log")), "\n") {
		if line == "" || line == "<absent>" {
			continue
		}
		var call map[string]string
		if err := json.Unmarshal([]byte(line), &call); err != nil {
			t.Fatalf("call %q: %v", line, err)
		}
		calls = append(calls, call)
	}
	return calls
}

// A restore of the user-data plugin's owned data never rewinds the accounts'
// clear generations: files in the counter directories that are
// not an actor's are kept from the current data only (actor files are merged
// upward, TestARestoreMergesClearGenerationsUpward), and before any user data
// is served again the plugin's clear-generations task runs, as its system
// actor, with one fresh restore ID until no account remains.
func TestUserDataRestoreKeepsTheCurrentClearGenerationsAndAdvancesThem(t *testing.T) {
	registry := restorableUserDataProvider(t)
	writeOwned(t, registry.Registry, "clear-generations/actor.json", "current")
	writeOwned(t, registry.Registry, "clear-generations-established/actor", "current-established")
	writeOwned(t, registry.Registry, "home-rails/actor.json", "before")
	archive := ownedArchive(t, map[string]string{
		"data/clear-generations/actor.json":          "archived",
		"data/clear-generations/archived-only.json":  "archived",
		"data/clear-generations-established/actor":   "archived",
		"data/clear-generations-established/another": "archived",
		"data/home-rails/actor.json":                 "restored",
	})
	if err := registry.ImportOwnedData(context.Background(), UserDataPluginID, archive); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"clear-generations/actor.json":          "current",
		"clear-generations/archived-only.json":  "<absent>",
		"clear-generations-established/actor":   "current-established",
		"clear-generations-established/another": "<absent>",
		"home-rails/actor.json":                 "restored",
	} {
		if got := readOwned(registry.Registry, path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
	calls := advanceCalls(t, registry.Registry)
	if len(calls) != 2 || calls[0]["restoreId"] == "" || calls[0]["restoreId"] != calls[1]["restoreId"] ||
		calls[0]["contract"] != userdata.ContractV6 || calls[0]["operation"] != userdata.OpAdvanceAllClearGenerations {
		t.Fatalf("advance calls: %v", calls)
	}
	if _, err := os.Stat(registry.clearGenerationsMarker(UserDataPluginID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the advance is still pending: %v", err)
	}
	if _, err := registry.InvokeUserData(context.Background(), ActorSubject(true, "issuer", "subject"), "user",
		listContinueRequest("library-a")); err != nil {
		t.Fatalf("user data after the advance: %v", err)
	}

	// A second restore advances under its own restore ID. (The calls log is
	// plugin data, which the archive replaces, so it holds this restore's
	// calls only.)
	first := calls[0]["restoreId"]
	archive = ownedArchive(t, map[string]string{"data/home-rails/actor.json": "again"})
	if err := registry.ImportOwnedData(context.Background(), UserDataPluginID, archive); err != nil {
		t.Fatal(err)
	}
	calls = advanceCalls(t, registry.Registry)
	if len(calls) != 2 || calls[0]["restoreId"] == "" || calls[0]["restoreId"] == first || calls[1]["restoreId"] != calls[0]["restoreId"] {
		t.Fatalf("second restore calls: %v", calls)
	}
	if readOwned(registry.Registry, "clear-generations/actor.json") != "current" {
		t.Fatal("a second restore lost the current counters")
	}
}

// A plugin that refuses the advance (ok:false, for example over a malformed
// counter file) fails the restore and keeps user data unavailable; once the
// cause is gone, the next user-data use completes the advance under the same
// restore ID, and only then is user data served.
func TestAFailedClearGenerationsAdvanceKeepsUserDataUnavailable(t *testing.T) {
	registry := restorableUserDataProvider(t)
	writeOwned(t, registry.Registry, "clear-generations/corrupt", "{")
	err := registry.ImportOwnedData(context.Background(), UserDataPluginID, ownedArchive(t, map[string]string{
		"data/home-rails/actor.json": "restored"}))
	if !errors.Is(err, errClearGenerationsAdvance) {
		t.Fatalf("a refused advance must fail the restore: %v", err)
	}
	subject := ActorSubject(true, "issuer", "subject")
	for range 2 {
		if _, err := registry.InvokeUserData(context.Background(), subject, "user", listContinueRequest("library-a")); !errors.Is(err, userdata.ErrUnavailable) ||
			errors.Is(err, userdata.ErrUpgradeRequired) {
			t.Fatalf("user data before the advance: %v", err)
		}
		if _, err := registry.UserDataProvider(context.Background()); !errors.Is(err, userdata.ErrUnavailable) {
			t.Fatalf("provider before the advance: %v", err)
		}
	}
	if readOwned(registry.Registry, "home-rails/actor.json") != "restored" {
		t.Fatal("the restored data was not published")
	}
	// A refused invocation publishes nothing, so the plugin kept no trace of
	// it; the pending restore ID is Core's.
	marker, err := os.ReadFile(registry.clearGenerationsMarker(UserDataPluginID))
	var pending clearGenerationsRestore
	if err != nil || json.Unmarshal(marker, &pending) != nil || pending.RestoreID == "" || len(advanceCalls(t, registry.Registry)) != 0 {
		t.Fatalf("pending advance: %s %v", marker, err)
	}
	if err := os.Remove(filepath.Join(registry.extensionRoot(UserDataPluginID), "data", "clear-generations", "corrupt")); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.InvokeUserData(context.Background(), subject, "user", listContinueRequest("library-a")); err != nil {
		t.Fatalf("user data after the cause is fixed: %v", err)
	}
	calls := advanceCalls(t, registry.Registry)
	if len(calls) != 2 || calls[0]["restoreId"] != pending.RestoreID || calls[1]["restoreId"] != pending.RestoreID {
		t.Fatalf("the advance must be retried under the restore's ID %s: %v", pending.RestoreID, calls)
	}
	if _, err := os.Stat(registry.clearGenerationsMarker(UserDataPluginID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the advance is still pending: %v", err)
	}
}

func ownedFiles(t *testing.T, registry *Registry) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := filepath.Join(registry.extensionRoot(UserDataPluginID), "data")
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		relative, _ := filepath.Rel(root, path)
		files[filepath.ToSlash(relative)] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// Repeating the restore of the same backup bundle is a no-op even though the
// archive's clear generations were dropped: the comparison leaves the counter
// directories out and checks everything else exactly. The repeat changes no
// data and needs no new advance; the pending one runs on first use once the
// installation is enabled, and user data is served after it.
func TestARepeatedUserDataBundleRestoreIsANoOp(t *testing.T) {
	ctx := context.Background()
	source := restorableUserDataProvider(t)
	writeOwned(t, source.Registry, "clear-generations/actor.json", "archived")
	writeOwned(t, source.Registry, "clear-generations-established/actor", "archived")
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
	digest := hex.EncodeToString(sum[:])
	base, err := NewRegistry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := userDataCatalogFor(base)
	if err := target.RestoreIdentity(ctx, bytes.NewReader(identity.Bytes())); err != nil {
		t.Fatal(err)
	}
	restore := func() error {
		return target.RestoreBackupBundle(ctx, bytes.NewReader(packageArchive.Bytes()), bytes.NewReader(ownedData.Bytes()), digest)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	restored := ownedFiles(t, target.Registry)
	if restored["home-rails/actor.json"] != "rows" || restored["clear-generations/actor.json"] != "" ||
		restored["clear-generations-established/actor"] != "" {
		t.Fatalf("restored data: %v", restored)
	}
	marker, err := os.ReadFile(target.clearGenerationsMarker(UserDataPluginID))
	if err != nil {
		t.Fatalf("the restore must leave an advance pending: %v", err)
	}

	if err := restore(); err != nil {
		t.Fatalf("a repeated identical restore: %v", err)
	}
	again, _ := os.ReadFile(target.clearGenerationsMarker(UserDataPluginID))
	if files := ownedFiles(t, target.Registry); !reflect.DeepEqual(files, restored) || string(again) != string(marker) {
		t.Fatalf("a repeated restore changed the data or the pending advance: %v %s", files, again)
	}

	// Anything else that differs still conflicts.
	writeOwned(t, target.Registry, "home-rails/actor.json", "changed")
	if err := restore(); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed owned data: %v", err)
	}
	writeOwned(t, target.Registry, "home-rails/actor.json", "rows")

	items, err := target.List(ctx)
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	if _, _, err := target.Activate(ctx, UserDataPluginID, items[0].Digest, []Permission{PermissionUserData}); err != nil {
		t.Fatal(err)
	}
	if _, err := target.CompleteActivation(ctx, UserDataPluginID); err != nil {
		t.Fatal(err)
	}
	target.SetUserDataTimeout(successDeadline(userdata.DefaultTimeout))
	if _, err := target.InvokeUserData(ctx, ActorSubject(true, "issuer", "subject"), "user", listContinueRequest("library-a")); err != nil {
		t.Fatalf("user data after activation: %v", err)
	}
	var pending clearGenerationsRestore
	_ = json.Unmarshal(marker, &pending)
	calls := advanceCalls(t, target.Registry)
	if len(calls) != 2 || calls[0]["restoreId"] != pending.RestoreID || calls[1]["restoreId"] != pending.RestoreID {
		t.Fatalf("advance calls %v for %s", calls, pending.RestoreID)
	}
	if _, err := os.Stat(target.clearGenerationsMarker(UserDataPluginID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the advance is still pending: %v", err)
	}
}

// The clear-generations task is system-only: the generic task path refuses it
// for every caller, and other plugins' restores are untouched.
func TestTheClearGenerationsTaskIsSystemOnly(t *testing.T) {
	registry := restorableUserDataProvider(t)
	payload := json.RawMessage(`{"contract":"home-rails.v6","operation":"advance_all_clear_generations","restoreId":"r"}`)
	for _, invocation := range []Invocation{
		{Method: "POST", Subject: "alice", Role: "user", Payload: payload},
		{Method: "POST", Subject: "alice", Role: "admin", Payload: payload},
		{Method: "POST", Subject: "system", Role: "system", Payload: payload},
		{Method: "POST", Payload: payload},
		{Method: "POST", Subject: "alice", Role: "admin", Payload: json.RawMessage(`{"operation":"something_else"}`)},
	} {
		if _, err := registry.InvokeCapability(context.Background(), UserDataPluginID, "task", userdata.ClearGenerationsTask, invocation); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%#v: %v", invocation, err)
		}
	}
	if len(advanceCalls(t, registry.Registry)) != 0 {
		t.Fatal("the generic task path reached the plugin")
	}
	if operation, systemOnly := userdata.SystemTask(userdata.ClearGenerationsTask, payload); !systemOnly ||
		operation != userdata.OpAdvanceAllClearGenerations {
		t.Fatalf("SystemTask: %q %v", operation, systemOnly)
	}
}
