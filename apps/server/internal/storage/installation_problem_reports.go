package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Problem reports and installation backups. Reports are
// short-lived diagnostics a sender may delete, so no installation backup
// carries them and no restore writes them: an archive made before they were
// left out is refused at this boundary rather than bringing a deleted report
// back. The problem-report rows of server_settings (the key the pseudonyms
// come from, and the administrator's settings) do travel, but a restore never
// treats them as conflicting state: the target's own rows win, except that
// the backed-up key is adopted when the target holds no report its own key
// would orphan.

// ErrInstallationSnapshotCarriesReports refuses a snapshot that holds problem
// report tables (an archive made before they were left out). The backup
// service strips them first; a snapshot reaching storage with them is refused
// before anything is written.
var ErrInstallationSnapshotCarriesReports = errors.New("installation snapshot carries problem reports")

// InstallationSnapshotExcludesTable reports a table no installation backup
// carries and no restore writes.
func InstallationSnapshotExcludesTable(name string) bool {
	return strings.HasPrefix(name, "problem_report")
}

const problemReportSettingPrefix = "problem-reports."

func refuseProblemReportTables(snapshot InstallationDatabaseSnapshot) error {
	for _, table := range snapshot.Tables {
		if InstallationSnapshotExcludesTable(table.Name) {
			return fmt.Errorf("%w: %s", ErrInstallationSnapshotCarriesReports, table.Name)
		}
	}
	return nil
}

// splitProblemReportSettings separates the problem-report rows of a
// server_settings table from the rest, by key. Any other table is returned
// as it is.
func splitProblemReportSettings(table InstallationDatabaseTable) (InstallationDatabaseTable, map[string][]InstallationDatabaseValue) {
	if table.Name != "server_settings" {
		return table, nil
	}
	keyIndex := -1
	for index, column := range table.Columns {
		if column == "key" {
			keyIndex = index
		}
	}
	if keyIndex < 0 {
		return table, nil
	}
	rest := table
	rest.Rows = make([][]InstallationDatabaseValue, 0, len(table.Rows))
	owned := map[string][]InstallationDatabaseValue{}
	for _, row := range table.Rows {
		if key := row[keyIndex].Value; strings.HasPrefix(key, problemReportSettingPrefix) {
			owned[key] = row
			continue
		}
		rest.Rows = append(rest.Rows, row)
	}
	return rest, owned
}

// WithoutProblemReportState is snapshot without what a restore handles on its
// own terms (problem report tables, and the problem-report rows of
// server_settings), finalized: what a restored database is checked against.
func WithoutProblemReportState(snapshot InstallationDatabaseSnapshot) (InstallationDatabaseSnapshot, error) {
	filtered := snapshot
	filtered.Tables = make([]InstallationDatabaseTable, 0, len(snapshot.Tables))
	for _, table := range snapshot.Tables {
		if InstallationSnapshotExcludesTable(table.Name) {
			continue
		}
		rest, _ := splitProblemReportSettings(table)
		filtered.Tables = append(filtered.Tables, rest)
	}
	return FinalizeInstallationDatabase(filtered)
}

// problemReportSettingPlan is what a restore does with the backed-up
// problem-report settings rows: insert those the target lacks, and adopt the
// backed-up key, but the key only while the target holds no report. With
// reports present, a key the target lacks stays missing (they are unreachable
// until an administrator puts their own key back; see docs/problem-reports.md)
// and a key it has stays.
type problemReportSettingPlan struct {
	insert [][]InstallationDatabaseValue
	adopt  []InstallationDatabaseValue
}

func (database *Database) planProblemReportSettings(ctx context.Context, query interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, wanted, current map[string][]InstallationDatabaseValue) (problemReportSettingPlan, error) {
	plan := problemReportSettingPlan{}
	reports := -1
	noReports := func() (bool, error) {
		if reports < 0 {
			if err := query.QueryRowContext(ctx, `SELECT COUNT(*) FROM problem_reports`).Scan(&reports); err != nil {
				return false, fmt.Errorf("count problem reports: %w", err)
			}
		}
		return reports == 0, nil
	}
	for key, row := range wanted {
		existing, found := current[key]
		if found && (key != problemReportSecretKey || sameInstallationRow(existing, row)) {
			continue
		}
		if key == problemReportSecretKey {
			// Never a key beside reports made under another (or none).
			free, err := noReports()
			if err != nil {
				return plan, err
			}
			if !free {
				continue
			}
		}
		if found {
			plan.adopt = row
		} else {
			plan.insert = append(plan.insert, row)
		}
	}
	return plan, nil
}

func sameInstallationRow(left, right []InstallationDatabaseValue) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// applyProblemReportSettings inserts the backed-up problem-report settings
// rows the target lacks and adopts the backed-up key when it may, in tx.
func (database *Database) applyProblemReportSettings(ctx context.Context, tx *sql.Tx, columns []string,
	wanted, current map[string][]InstallationDatabaseValue) error {
	// The key lock: no report can be created between counting reports and
	// choosing the key, so none is stored under a key this restore replaces.
	if err := lockProblemReportKey(ctx, tx); err != nil {
		return err
	}
	// And the target's rows as they are now, under the lock.
	latest, err := database.readInstallationTable(ctx, tx, "server_settings")
	if err != nil {
		return err
	}
	_, current = splitProblemReportSettings(latest)
	plan, err := database.planProblemReportSettings(ctx, tx, wanted, current)
	if err != nil {
		return err
	}
	index := map[string]int{}
	for position, column := range columns {
		if !validSnapshotIdentifier(column) {
			return ErrPortableCatalogConflict
		}
		index[column] = position
	}
	keyAt, valueAt, updatedAt := index["key"], index["value"], index["updated_at"]
	rowArguments := func(row []InstallationDatabaseValue) ([]any, error) {
		args := make([]any, len(row))
		for position, value := range row {
			argument, err := databaseArgument(value)
			if err != nil {
				return nil, err
			}
			args[position] = argument
		}
		return args, nil
	}
	insert := database.bind("INSERT INTO server_settings (" + strings.Join(columns, ",") + ") VALUES (" +
		strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",") + ")")
	for _, row := range plan.insert {
		args, err := rowArguments(row)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, insert, args...); err != nil {
			return fmt.Errorf("restore problem report setting: %w", err)
		}
	}
	if plan.adopt != nil {
		args, err := rowArguments(plan.adopt)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, database.bind(`UPDATE server_settings SET value=?,updated_at=? WHERE key=?`),
			args[valueAt], args[updatedAt], args[keyAt]); err != nil {
			return fmt.Errorf("adopt backed-up problem report key: %w", err)
		}
	}
	return nil
}

// ExportInstallationTable reads one table in snapshot form, whether or not
// installation backups carry it (diagnostics, and tests that need an archive
// as an older release wrote it).
func (database *Database) ExportInstallationTable(ctx context.Context, name string) (InstallationDatabaseTable, error) {
	return database.readInstallationTable(ctx, database.sql, name)
}
