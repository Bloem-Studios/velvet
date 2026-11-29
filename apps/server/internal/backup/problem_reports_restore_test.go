package backup_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/backup"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// olderReleaseStore writes installation backups as releases before problem
// reports were left out of them did: with the report tables in.
type olderReleaseStore struct{ *storage.Database }

func (store olderReleaseStore) ExportInstallationDatabase(ctx context.Context) (storage.InstallationDatabaseSnapshot, error) {
	snapshot, err := store.Database.ExportInstallationDatabase(ctx)
	if err != nil {
		return snapshot, err
	}
	for _, name := range []string{"problem_reports", "problem_report_parts", "problem_report_chunks"} {
		table, err := store.Database.ExportInstallationTable(ctx, name)
		if err != nil {
			return snapshot, err
		}
		snapshot.Tables = append(snapshot.Tables, table)
	}
	return storage.FinalizeInstallationDatabase(snapshot)
}

func openRestoreFixture(t *testing.T) *storage.Database {
	database, _ := openRestoreFixtureAt(t)
	return database
}

func openRestoreFixtureAt(t *testing.T) (*storage.Database, string) {
	t.Helper()
	dsn := storagetest.DSN(t)
	database, err := storage.Open(context.Background(), storage.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database, dsn
}

func sendFinishedReport(t *testing.T, database *storage.Database, owner, code string) storage.ProblemReport {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	key, err := database.ProblemReportSecret(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	report, err := database.CreateProblemReport(ctx, storage.CreateProblemReportParams{ReferenceCode: code,
		OwnerDigest: owner, Key: key, Description: "it broke", Platform: "web", Parts: map[string]int64{"logs": 2},
		TextParts: map[string]bool{"logs": true}, Now: now, ReceiveWindow: 30 * time.Minute,
		Limits: storage.ProblemReportLimits{MaxPartBytes: 1 << 20, MaxTextBytes: 1 << 20, MaxReportBytes: 4 << 20,
			MaxInFlightAll: 3, MaxStagingBytes: 16 << 20}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.AppendProblemReportPart(ctx, report.ID, owner, "logs", 0, []byte("{}"), 4, now); err != nil {
		t.Fatal(err)
	}
	claim, err := database.ClaimProblemReport(ctx, report.ID, owner, now, storage.ProblemReportClaimLease)
	if err != nil {
		t.Fatal(err)
	}
	ready, err := database.CompleteProblemReport(ctx, storage.CompleteProblemReportParams{ID: report.ID,
		OwnerDigest: owner, ClaimToken: claim.Token, Parts: map[string]storage.StoredProblemReportPart{
			"logs": {Content: []byte("{}"), ContentType: "application/json"}},
		SnapshotJSON: "{}", CompletedAt: now, ExpiresAt: now.Add(14 * 24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return ready
}

func TestRestoringAnArchiveFromBeforeTheExclusionNeverBringsADeletedReportBack(t *testing.T) {
	ctx := context.Background()
	database := openRestoreFixture(t)
	owner := storage.SubjectDigest("restore-sender")
	if _, err := database.ProblemReportSecret(ctx, true); err != nil {
		t.Fatal(err)
	}
	report := sendFinishedReport(t, database, owner, "VLV-REST-0001")
	root := t.TempDir()
	older, err := backup.New(olderReleaseStore{database}, backup.Config{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	created, err := older.Create(ctx, libraryID, backup.CreateRequest{})
	if err != nil {
		t.Fatalf("older-release backup: %v", err)
	}
	// The sender deletes the report after that backup was taken.
	if err := database.DeleteOwnProblemReport(ctx, owner, report.ReferenceCode); err != nil {
		t.Fatal(err)
	}
	service, err := backup.New(database, backup.Config{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := service.PlanRestore(ctx, libraryID, created.ID, backup.RestoreRequest{})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plan.Conflicts) != 0 {
		t.Fatalf("conflicts: %v", plan.Conflicts)
	}
	if _, err := service.ApplyRestore(ctx, libraryID, plan.RestoreID, plan.Confirmation); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, err := database.GetProblemReport(ctx, report.ID); !errors.Is(err, storage.ErrProblemReportNotFound) {
		t.Fatalf("the restore brought a deleted report back: %v", err)
	}
}

func TestStorageRefusesASnapshotCarryingReportsBeforeWriting(t *testing.T) {
	ctx := context.Background()
	database := openRestoreFixture(t)
	report := sendFinishedReport(t, database, storage.SubjectDigest("refuse-sender"), "VLV-REST-0002")
	snapshot, err := olderReleaseStore{database}.ExportInstallationDatabase(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.DeleteProblemReport(ctx, report.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ApplyInstallationDatabase(ctx, snapshot); !errors.Is(err, storage.ErrInstallationSnapshotCarriesReports) {
		t.Fatalf("apply of a snapshot with reports: %v", err)
	}
	if _, err := database.GetProblemReport(ctx, report.ID); !errors.Is(err, storage.ErrProblemReportNotFound) {
		t.Fatalf("the refused restore wrote the report: %v", err)
	}
}

func TestRestoreAdoptsTheBackedUpReportKeyOnlyWhenNoReportWouldBeOrphaned(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source := openRestoreFixture(t)
	sourceKey, err := source.ProblemReportSecret(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	creator, _ := backup.New(source, backup.Config{Root: root})
	created, err := creator.Create(ctx, libraryID, backup.CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// The target made its own key first (a report sent, then deleted), and
	// holds no report now.
	target := openRestoreFixture(t)
	targetKey, err := target.ProblemReportSecret(ctx, true)
	if err != nil || string(targetKey) == string(sourceKey) {
		t.Fatalf("target key = %x, %v", targetKey, err)
	}
	restorer, _ := backup.New(target, backup.Config{Root: root})
	plan, err := restorer.PlanRestore(ctx, libraryID, created.ID, backup.RestoreRequest{})
	if err != nil || len(plan.Conflicts) != 0 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if _, err := restorer.ApplyRestore(ctx, libraryID, plan.RestoreID, plan.Confirmation); err != nil {
		t.Fatalf("a target key blocked the restore: %v", err)
	}
	adopted, err := target.ProblemReportSecret(ctx, false)
	if err != nil || string(adopted) != string(sourceKey) {
		t.Fatalf("the backed-up key was not adopted: %x, %v", adopted, err)
	}
}

func TestRestoreKeepsTheTargetsKeyBesideItsOwnReportsAndAcceptsABackupWithoutOne(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	// A backup from before the key existed.
	source := openRestoreFixture(t)
	creator, _ := backup.New(source, backup.Config{Root: root})
	created, err := creator.Create(ctx, libraryID, backup.CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	target := openRestoreFixture(t)
	targetKey, err := target.ProblemReportSecret(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	sendFinishedReport(t, target, storage.SubjectDigest("target-sender"), "VLV-REST-0003")
	restorer, _ := backup.New(target, backup.Config{Root: root})
	plan, err := restorer.PlanRestore(ctx, libraryID, created.ID, backup.RestoreRequest{})
	if err != nil || len(plan.Conflicts) != 0 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if _, err := restorer.ApplyRestore(ctx, libraryID, plan.RestoreID, plan.Confirmation); err != nil {
		t.Fatalf("apply: %v", err)
	}
	kept, err := target.ProblemReportSecret(ctx, false)
	if err != nil || string(kept) != string(targetKey) {
		t.Fatalf("the target's key changed: %x, %v", kept, err)
	}
}

func TestRestoreNeverReplacesAKeyItsReportsDependOn(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source := openRestoreFixture(t)
	if _, err := source.ProblemReportSecret(ctx, true); err != nil {
		t.Fatal(err)
	}
	creator, _ := backup.New(source, backup.Config{Root: root})
	created, err := creator.Create(ctx, libraryID, backup.CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	target := openRestoreFixture(t)
	targetKey, err := target.ProblemReportSecret(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	sendFinishedReport(t, target, storage.SubjectDigest("kept-sender"), "VLV-REST-0004")
	restorer, _ := backup.New(target, backup.Config{Root: root})
	plan, err := restorer.PlanRestore(ctx, libraryID, created.ID, backup.RestoreRequest{})
	if err != nil || len(plan.Conflicts) != 0 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if _, err := restorer.ApplyRestore(ctx, libraryID, plan.RestoreID, plan.Confirmation); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if kept, err := target.ProblemReportSecret(ctx, false); err != nil || string(kept) != string(targetKey) {
		t.Fatalf("the key the target's reports depend on was replaced: %x, %v", kept, err)
	}
}

// Reports whose key went missing stay unreachable: a restore never installs
// an unrelated backed-up key beside them, which would orphan them for good.
func TestRestoreNeverInstallsAKeyBesideReportsThatLostTheirs(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source := openRestoreFixture(t)
	if _, err := source.ProblemReportSecret(ctx, true); err != nil {
		t.Fatal(err)
	}
	creator, _ := backup.New(source, backup.Config{Root: root})
	created, err := creator.Create(ctx, libraryID, backup.CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	target, dsn := openRestoreFixtureAt(t)
	report := sendFinishedReport(t, target, storage.SubjectDigest("orphan-sender"), "VLV-REST-0005")
	// The key goes missing (deleted by hand) while the report exists.
	raw, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.ExecContext(ctx, `DELETE FROM server_settings WHERE key='problem-reports.key.v1'`); err != nil {
		t.Fatal(err)
	}
	restorer, _ := backup.New(target, backup.Config{Root: root})
	plan, err := restorer.PlanRestore(ctx, libraryID, created.ID, backup.RestoreRequest{})
	if err != nil || len(plan.Conflicts) != 0 {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	if _, err := restorer.ApplyRestore(ctx, libraryID, plan.RestoreID, plan.Confirmation); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, err := target.ProblemReportSecret(ctx, false); !errors.Is(err, storage.ErrProblemReportKeyMissing) {
		t.Fatalf("a key was installed beside reports made under another: %v", err)
	}
	if _, err := target.GetProblemReport(ctx, report.ID); err != nil {
		t.Fatalf("the target's report: %v", err)
	}
}
