package pgtest

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// A test database DSN must name the test database
// whatever form the administrator DSN takes, and keep every connection
// value, or a test migrates and writes the administrator's database.
func TestDatabaseDSNNamesOnlyTheRequestedDatabase(t *testing.T) {
	for _, admin := range []string{
		"postgres://velvet:secret@127.0.0.1:5432/postgres?sslmode=disable",
		// A dbname query parameter overrides the URL path in pgconn.
		"postgres://velvet:secret@127.0.0.1:5432/postgres?dbname=postgres&sslmode=disable",
		"postgresql://velvet:secret@127.0.0.1:5432/?sslmode=disable&dbname=postgres&dbname=template1",
		"host=127.0.0.1 port=5432 user=velvet password=secret dbname=postgres sslmode=disable",
		"host=127.0.0.1 port=5432 user=velvet password=secret dbname = postgres sslmode=disable dbname='template1'",
		// A quoted value keeps its spaces, quotes and backslashes.
		`host=127.0.0.1 port=5432 user=velvet password='two words \' and \\ more' dbname=postgres sslmode=disable`,
		"host=127.0.0.1 port=5432 user=velvet password='double  spaced' dbname=postgres",
		"host=127.0.0.1 port=5432 user=velvet password=secret sslmode=disable",
		// Database overrides like dbname, in both forms.
		"postgres://velvet:secret@127.0.0.1:5432/postgres?database=postgres&sslmode=disable",
		"postgres://velvet:secret@127.0.0.1:5432/postgres?dbname=one&database=two",
		"host=127.0.0.1 port=5432 user=velvet password=secret database=postgres",
		// Query values keep PostgreSQL URI escaping: %20 is a space, + is a plus.
		"postgres://velvet:secret@127.0.0.1:5432/postgres?options=-c%20statement_timeout%3D1000&application_name=a+b",
		"postgres://velvet:p%40ss%2Fword@127.0.0.1:5432/postgres?sslmode=disable",
		// A trailing escape ends the value; nothing appended may join it.
		`host=127.0.0.1 port=5432 user=velvet dbname=postgres password=sentinel\`,
		`host=127.0.0.1 port=5432 user=velvet password=a\ b\\c dbname=postgres options='-c statement_timeout=1000'`,
	} {
		original, err := pgconn.ParseConfig(admin)
		if err != nil {
			t.Errorf("parse administrator DSN %q: %v", admin, err)
			continue
		}
		dsn, err := func() (dsn string, err error) {
			defer func() {
				if recovered := recover(); recovered != nil {
					err = fmt.Errorf("panic: %v", recovered)
				}
			}()
			return DatabaseDSN(admin, "velvet_test_0123")
		}()
		if err != nil {
			t.Errorf("DatabaseDSN(%q): %v", admin, err)
			continue
		}
		parsed, err := pgconn.ParseConfig(dsn)
		if err != nil {
			t.Errorf("parse test database DSN %q: %v", dsn, err)
			continue
		}
		if parsed.Database != "velvet_test_0123" {
			t.Errorf("DatabaseDSN(%q) = %q, which selects database %q", admin, dsn, parsed.Database)
		}
		if parsed.Host != original.Host || parsed.Port != original.Port || parsed.User != original.User ||
			parsed.Password != original.Password {
			t.Errorf("DatabaseDSN(%q) = %q changed the connection: %s@%s:%d (password %q)", admin, dsn,
				parsed.User, parsed.Host, parsed.Port, parsed.Password)
		}
		if !maps.Equal(parsed.RuntimeParams, original.RuntimeParams) {
			t.Errorf("DatabaseDSN(%q) = %q changed runtime parameters: %q, want %q", admin, dsn,
				parsed.RuntimeParams, original.RuntimeParams)
		}
	}
}

// A DSN whose database cannot be named in it is refused, never guessed.
func TestDatabaseDSNRefusesWhatItCannotRewrite(t *testing.T) {
	for _, admin := range []string{
		"host=127.0.0.1 password='unterminated",
		"not a connection string",
	} {
		if dsn, err := DatabaseDSN(admin, "velvet_test_0123"); err == nil {
			t.Errorf("DatabaseDSN(%q) = %q, want an error", admin, dsn)
		}
	}
}

// resetAdminForTest forgets the administrator connection, so the next call
// reads AdminEnvironment again.
func resetAdminForTest(t *testing.T) {
	t.Helper()
	reset := func() {
		if adminDatabase != nil {
			_ = adminDatabase.Close()
		}
		adminOnce, adminDatabase, adminDSN, adminErr = sync.Once{}, nil, "", nil
		templatesMu.Lock()
		templates = map[string]*templateState{}
		templatesMu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

// No setup error or log line quotes the administrator's
// password, whether the DSN fails to parse (pgconn's own error quotes it,
// redacting only some spellings), the server cannot be reached, or a
// template build reports the DSN it was given.
func TestAdminSetupErrorsNeverQuoteTheSecret(t *testing.T) {
	const secret = "synthetic_review_secret"
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { log.SetOutput(previous); slog.SetDefault(previousLogger) })

	// The reachable server, read before the cases below replace it.
	real := AdminDSN(t)
	ctx := context.Background()
	quoting := func(_ context.Context, dsn string) error { return fmt.Errorf("build template with %s failed", dsn) }
	check := func(admin, operation string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s with %q succeeded, want an error", operation, admin)
			return
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s with %q quoted the password: %v", operation, admin, err)
		}
	}
	for _, admin := range []string{
		"host=127.0.0.1 port=oops user=velvet password = " + secret + " dbname=postgres",
		"host=127.0.0.1 port=oops user=velvet password=" + secret,
		"postgres://velvet:" + secret + "@127.0.0.1:oops/postgres",
		"host=127.0.0.1 port=1 user=velvet password='" + secret + "' connect_timeout=2 sslmode=disable",
		"postgres://velvet:" + secret + "@127.0.0.1:1/postgres?sslmode=disable&connect_timeout=2",
	} {
		t.Setenv(AdminEnvironment, admin)
		resetAdminForTest(t)
		_, _, err := CreateEmpty(ctx, "velvet_test_")
		check(admin, "CreateEmpty", err)
		_, _, err = CreateNamed(ctx, "velvet_test_")
		check(admin, "CreateNamed", err)
		_, _, err = CreateClone(ctx, "velvet_test_", "redaction:"+admin, quoting)
		check(admin, "CreateClone", err)
		check(admin, "Drop", Drop("velvet_test_missing"))
		_, err = adminDSNFromEnvironment()
		if err != nil && strings.Contains(err.Error(), secret) {
			t.Errorf("reading %q quoted the password: %v", admin, err)
		}
	}

	// A reachable server: a template build whose error quotes the DSN it
	// was given, password and all.
	parsed, err := pgconn.ParseConfig(real)
	if err != nil || parsed.Password == "" {
		t.Fatalf("the test server's administrator DSN needs a password for this check: %v", err)
	}
	t.Setenv(AdminEnvironment, real)
	resetAdminForTest(t)
	_, _, err = CreateClone(ctx, "velvet_test_", "redaction:reachable", quoting)
	if err == nil || strings.Contains(err.Error(), ":"+parsed.Password+"@") ||
		strings.Contains(err.Error(), "password="+parsed.Password) {
		t.Errorf("a failed template build quoted the password: %v", err)
	}
	if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), ":"+parsed.Password+"@") {
		t.Errorf("setup logged the password:\n%s", logs.String())
	}
}
