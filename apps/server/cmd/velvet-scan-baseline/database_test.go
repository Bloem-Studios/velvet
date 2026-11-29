package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/pgtest"
)

// The harness creates a throwaway database for each
// repetition and the server must use that one. An administrator DSN whose
// query overrides the database (dbname, or its alias database) once sent
// the server into the administrator's database, which cleanup then left
// behind written to.
func TestTheServerUsesTheThrowawayDatabaseWhateverTheAdministratorDSNSelects(t *testing.T) {
	admin := pgtest.AdminDSN(t)
	if !strings.HasPrefix(admin, "postgres://") && !strings.HasPrefix(admin, "postgresql://") {
		t.Skip("the database overrides below are URL query parameters")
	}
	separator := "?"
	if strings.Contains(admin, "?") {
		separator = "&"
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// Failures name a variant by index and label, never the DSN, which holds
	// the administrator's password; errors are redacted too.
	for index, variant := range []struct{ label, dsn string }{
		{"as given", admin},
		{"dbname override", admin + separator + "dbname=postgres"},
		{"database override", admin + separator + "database=postgres"},
		{"dbname and database overrides", admin + separator + "dbname=template1&database=postgres"},
	} {
		name := fmt.Sprintf("velvet_scan_baseline_isolation_%d_%d", time.Now().UnixNano(), index)
		target, drop, err := createPostgresDatabase(ctx, variant.dsn, name)
		if err != nil {
			t.Fatalf("variant %d (%s): create the throwaway database: %v", index, variant.label,
				pgtest.Redact(err, admin))
		}
		database, err := sql.Open("pgx", target)
		if err != nil {
			drop()
			t.Fatalf("variant %d (%s): open the throwaway database: %v", index, variant.label,
				pgtest.Redact(err, admin))
		}
		var current string
		err = database.QueryRowContext(ctx, `SELECT current_database()`).Scan(&current)
		_ = database.Close()
		drop()
		if err != nil || current != name {
			t.Errorf("variant %d (%s): the server would use database %q (%v), want the throwaway %q", index,
				variant.label, current, pgtest.Redact(err, admin), name)
		}
	}
}

// No error from creating the throwaway database quotes the administrator's
// password.
func TestThrowawayDatabaseErrorsNeverQuoteThePassword(t *testing.T) {
	const secret = "synthetic_review_secret"
	ctx := context.Background()
	for index, admin := range []string{
		"host=127.0.0.1 port=oops user=velvet password = " + secret + " dbname=postgres",
		"postgres://velvet:" + secret + "@127.0.0.1:oops/postgres",
		"host=127.0.0.1 port=1 user=velvet password=" + secret + " connect_timeout=2 sslmode=disable",
	} {
		_, _, err := createPostgresDatabase(ctx, admin, "velvet_scan_baseline_never")
		checkThrowawayError(t, index, err, secret)
	}
}

// The write counter's registration refuses a DSN without quoting it.
func TestTheWriteCounterNeverQuotesThePassword(t *testing.T) {
	const secret = "synthetic_review_secret"
	_, _, err := countingPostgresDSN("host=127.0.0.1 port=oops user=velvet password = "+secret, newWriteCounter())
	checkWriteCounterError(t, err, secret)
}

// When the isolation test fails, its messages name the
// DSN variant, never the DSN: run against an unreachable server whose
// administrator DSN carries a password, the test fails without printing
// the password in any form.
func TestTheIsolationTestNeverPrintsThePassword(t *testing.T) {
	if os.Getenv("VELVET_SCAN_BASELINE_ISOLATION_CHILD") == "1" {
		t.Skip("this is the parent's check, not the child run")
	}
	const secret = "synthetic_review_secret"
	encoded := "synthetic%5Freview%5Fsecret" // the same password, percent-encoded
	for index, admin := range []string{
		"postgres://velvet:" + secret + "@127.0.0.1:1/postgres?sslmode=disable&connect_timeout=2",
		"postgres://velvet:" + encoded + "@127.0.0.1:1/postgres?sslmode=disable&connect_timeout=2",
	} {
		command := exec.Command(os.Args[0], "-test.run=^TestTheServerUsesTheThrowawayDatabaseWhateverTheAdministratorDSNSelects$",
			"-test.count=1", "-test.v")
		command.Env = append(os.Environ(), pgtest.AdminEnvironment+"="+admin, "VELVET_SCAN_BASELINE_ISOLATION_CHILD=1")
		output, err := command.CombinedOutput()
		checkIsolationOutput(t, index, output, err, secret, encoded)
	}
}

// passwordReporter is what the password checks below report through: the
// test, or a recorder that reads what they would print.
type passwordReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// The checks below report which variant failed and that the password
// appeared, never the text it appeared in: the DSN, an error that quotes
// it, and a child's output all carry the password.

func checkThrowawayError(reporter passwordReporter, index int, err error, secret string) {
	reporter.Helper()
	switch {
	case err == nil:
		reporter.Errorf("variant %d: creating the throwaway database succeeded; want an error", index)
	case strings.Contains(err.Error(), secret):
		reporter.Errorf("variant %d: creating the throwaway database failed with an error that carries the password",
			index)
	}
}

func checkWriteCounterError(reporter passwordReporter, err error, secret string) {
	reporter.Helper()
	switch {
	case err == nil:
		reporter.Errorf("countingPostgresDSN accepted an invalid DSN; want an error")
	case strings.Contains(err.Error(), secret):
		reporter.Errorf("countingPostgresDSN failed with an error that carries the password")
	}
}

func checkIsolationOutput(reporter passwordReporter, index int, output []byte, err error, spellings ...string) {
	reporter.Helper()
	if err == nil {
		reporter.Errorf("variant %d: the isolation test passed against an unreachable server", index)
	}
	for spellingIndex, spelling := range spellings {
		if strings.Contains(string(output), spelling) {
			reporter.Errorf("variant %d: the isolation test's output carries the password (spelling %d)", index,
				spellingIndex)
		}
	}
}
