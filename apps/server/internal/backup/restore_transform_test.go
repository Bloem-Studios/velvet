package backup

import (
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestPrepareDatabaseRestoreStalesMissingGeneratedBytes(t *testing.T) {
	row := []storage.InstallationDatabaseValue{
		textValue("asset"), textValue("ready"), textValue("asset.jpg"), textValue("abc"),
		integerValue("12"), textValue("job"), {Kind: "null"},
		textValue("2026-01-01T00:00:00Z"), textValue("2026-01-01T00:00:00Z"),
	}
	snapshot := storage.InstallationDatabaseSnapshot{SchemaVersion: 20260813004000, Tables: []storage.InstallationDatabaseTable{{
		Name: "generated_assets", Columns: []string{"id", "status", "storage_key", "checksum", "size_bytes", "job_id", "stale_at", "completed_at", "updated_at"}, Rows: [][]storage.InstallationDatabaseValue{row},
	}}}
	snapshot, _ = storage.FinalizeInstallationDatabase(snapshot)
	prepared, err := prepareDatabaseRestore(snapshot, RestoreRequest{})
	if err != nil {
		t.Fatal(err)
	}
	row = prepared.Tables[0].Rows[0]
	if row[1].Value != "stale" || row[2].Kind != "null" || row[3].Kind != "null" || row[4].Kind != "null" || row[5].Kind != "null" || row[6].Value != "2026-01-01T00:00:00Z" || row[7].Kind != "null" {
		t.Fatalf("generated asset did not degrade safely: %#v", row)
	}
}

func TestPrepareDatabaseRestoreUsesTargetSourcesAndPathRemaps(t *testing.T) {
	snapshot := storage.InstallationDatabaseSnapshot{SchemaVersion: 20260813004000, Tables: []storage.InstallationDatabaseTable{
		{Name: "library_sources", Columns: []string{"id"}, Rows: [][]storage.InstallationDatabaseValue{{textValue("old-source")}}},
		{Name: "file_locations", Columns: []string{"source_id", "relative_path"}, Rows: [][]storage.InstallationDatabaseValue{{textValue("old-source"), textValue("old/folder/scene.mp4")}}},
		{Name: "catalog_records", Columns: []string{"source_id", "relative_path"}, Rows: [][]storage.InstallationDatabaseValue{{textValue("old-source"), textValue("old/folder/scene.mp4")}}},
	}}
	snapshot, _ = storage.FinalizeInstallationDatabase(snapshot)
	prepared, err := prepareDatabaseRestore(snapshot, RestoreRequest{SourceRemap: map[string]string{"old-source": "new-source"}, PathRemap: map[string]string{"old": "new"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.Tables) != 1 || prepared.Tables[0].Rows[0][0].Value != "new-source" || prepared.Tables[0].Rows[0][1].Value != "new/folder/scene.mp4" {
		t.Fatalf("remap was not applied safely: %#v", prepared.Tables)
	}
}

func TestPrepareDatabaseRestoreDoesNotReviveGeneratedPlaybackPackages(t *testing.T) {
	snapshot := storage.InstallationDatabaseSnapshot{SchemaVersion: 20260813004000, Tables: []storage.InstallationDatabaseTable{
		{Name: "playback_sessions", Columns: []string{"id", "status"}, Rows: [][]storage.InstallationDatabaseValue{{textValue("session"), textValue("ready")}}},
		{Name: "playback_resources", Columns: []string{"id", "storage_key"}, Rows: [][]storage.InstallationDatabaseValue{{textValue("resource"), textValue("playback/session/master.m3u8")}}},
	}}
	snapshot, _ = storage.FinalizeInstallationDatabase(snapshot)
	prepared, err := prepareDatabaseRestore(snapshot, RestoreRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.Tables) != 2 || len(prepared.Tables[0].Rows) != 0 || len(prepared.Tables[1].Rows) != 0 {
		t.Fatalf("ephemeral playback state survived restore: %#v", prepared.Tables)
	}
}

func textValue(value string) storage.InstallationDatabaseValue {
	return storage.InstallationDatabaseValue{Kind: "string", Value: value}
}
func integerValue(value string) storage.InstallationDatabaseValue {
	return storage.InstallationDatabaseValue{Kind: "integer", Value: value}
}
