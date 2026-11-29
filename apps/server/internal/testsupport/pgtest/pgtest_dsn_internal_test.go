package pgtest

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// An '@' in the query is not the userinfo's end; pgconn
// ends the userinfo at the first '@' or '/'.
func TestDatabaseDSNFindsTheUserinfoAsPgconnDoes(t *testing.T) {
	for _, admin := range []string{
		"postgres://velvet:secret@127.0.0.1:5432/postgres?application_name=alice@host&sslmode=disable",
		"postgres://velvet:secret@127.0.0.1:5432?application_name=alice@host&sslmode=disable",
		"postgres://u:p@localhost?application_name=alice@host&sslmode=disable",
	} {
		original, err := pgconn.ParseConfig(admin)
		if err != nil {
			t.Fatalf("parse %q: %v", admin, err)
		}
		dsn, err := DatabaseDSN(admin, "velvet_test_0123")
		if err != nil {
			t.Errorf("DatabaseDSN(%q): %v", admin, err)
			continue
		}
		parsed, err := pgconn.ParseConfig(dsn)
		if err != nil || parsed.Database != "velvet_test_0123" || parsed.Host != original.Host ||
			parsed.User != original.User || parsed.Password != original.Password ||
			parsed.RuntimeParams["application_name"] != original.RuntimeParams["application_name"] {
			t.Errorf("DatabaseDSN(%q) = %q, which parses as %+v, %v", admin, dsn, parsed, err)
		}
	}
}

// The query bytes DatabaseDSN does not remove are kept
// exactly as written, a trailing '&' included. (A keyword/value DSN is
// written again pair by pair; there "kept" means equivalent values.)
func TestDatabaseDSNKeepsUntouchedURLQueryBytes(t *testing.T) {
	for admin, query := range map[string]string{
		"postgres://velvet:secret@127.0.0.1:5432/postgres?sslmode=disable&application_name=a%20b+c&":   "sslmode=disable&application_name=a%20b+c&",
		"postgres://velvet:secret@127.0.0.1:5432/postgres?dbname=postgres&sslmode=disable&":            "sslmode=disable&",
		"postgres://velvet:secret@127.0.0.1:5432/postgres?sslmode=disable&database=postgres":           "sslmode=disable",
		"postgres://velvet:secret@127.0.0.1:5432/postgres?options=-c%20search_path%3Dx&dbname=a&":      "options=-c%20search_path%3Dx&",
		"postgres://velvet:secret@127.0.0.1:5432/postgres?":                                            "",
		"postgres://velvet:secret@127.0.0.1:5432/postgres?application_name=alice@host&sslmode=disable": "application_name=alice@host&sslmode=disable",
	} {
		dsn, err := DatabaseDSN(admin, "velvet_test_0123")
		if err != nil {
			t.Errorf("DatabaseDSN(%q): %v", admin, err)
			continue
		}
		_, got, _ := strings.Cut(dsn, "?")
		if got != query {
			t.Errorf("DatabaseDSN(%q) query = %q, want %q", admin, got, query)
		}
	}
}

// Every spelling of the password that an error can
// carry is redacted: decoded, as written in the DSN (percent-encoded in a
// URL, escaped or quoted in a keyword/value DSN), and as DatabaseDSN writes
// it again.
func TestRedactRemovesEveryFormOfThePassword(t *testing.T) {
	for _, test := range []struct{ dsn, password string }{
		{"postgres://velvet:p%40ss%2Fw%20rd%25x@127.0.0.1:5432/postgres?sslmode=disable", "p@ss/w rd%x"},
		{"postgres://velvet:pa+ss%3Aword@127.0.0.1:5432/postgres", "pa+ss:word"},
		{`host=127.0.0.1 user=velvet password='q\'uo\\te d' dbname=postgres`, `q'uo\te d`},
		{`host=127.0.0.1 user=velvet password=un\'quo\\ted dbname=postgres`, `un'quo\ted`},
	} {
		parsed, err := pgconn.ParseConfig(test.dsn)
		if err != nil || parsed.Password != test.password {
			t.Fatalf("parse %q: password %q, %v; want %q", test.dsn, parsed.Password, err, test.password)
		}
		rewritten, err := DatabaseDSN(test.dsn, "velvet_test_0123")
		if err != nil {
			t.Fatalf("DatabaseDSN(%q): %v", test.dsn, err)
		}
		message := Redact(fmt.Errorf("build with %s, then %s, password %s", test.dsn, rewritten, test.password),
			test.dsn).Error()
		for _, form := range passwordSpellingsForTest(test.dsn, rewritten, test.password) {
			if strings.Contains(message, form) {
				t.Errorf("Redact left the password spelled %q in %q", form, message)
			}
		}
	}
}

// passwordSpellingsForTest is how password is written in dsn and rewritten,
// worked out independently of Redact.
func passwordSpellingsForTest(dsn, rewritten, password string) []string {
	spellings := []string{password}
	for _, text := range []string{dsn, rewritten} {
		if after, ok := strings.CutPrefix(text, "postgres://"); ok {
			userinfo, _, _ := strings.Cut(after, "@")
			if _, raw, ok := strings.Cut(userinfo, ":"); ok {
				spellings = append(spellings, raw)
			}
			continue
		}
		index := strings.Index(text, "password=")
		if index < 0 {
			continue
		}
		value := text[index+len("password="):]
		if strings.HasPrefix(value, "'") {
			end := 1
			for end < len(value) && value[end] != '\'' {
				if value[end] == '\\' {
					end++
				}
				end++
			}
			spellings = append(spellings, value[1:end])
		} else if end := strings.IndexByte(value, ' '); end >= 0 {
			spellings = append(spellings, value[:end])
		}
	}
	return spellings
}

// A reachable server: the administrator's password needs percent-encoding in
// its URL, and a template build that reports the DSN it was given has the
// password redacted in every form.
func TestAReachableBuildErrorNeverCarriesAnEncodedPassword(t *testing.T) {
	server := AdminDSN(t)
	if !strings.HasPrefix(server, "postgres://") {
		t.Skip("the role's DSN below is built as a URL")
	}
	ctx := context.Background()
	database, err := sql.Open("pgx", server)
	if err != nil {
		t.Fatal(err)
	}
	role := "velvet_redact_" + randomSuffix()
	const password = "p@ss/w rd%x'q"
	if _, err := database.ExecContext(ctx, `CREATE ROLE `+quote(role)+` LOGIN CREATEDB PASSWORD '`+
		strings.ReplaceAll(password, "'", "''")+`'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The administrator pool is connected as the role; close it and end
		// the role's sessions before dropping it.
		if adminDatabase != nil {
			_ = adminDatabase.Close()
		}
		adminOnce, adminDatabase, adminDSN, adminErr = sync.Once{}, nil, "", nil
		cleanup := context.Background()
		_, _ = database.ExecContext(cleanup, `DROP DATABASE IF EXISTS `+
			quote(TemplatePrefix+templateDigest("redaction:encoded:"+role)+"_build")+` WITH (FORCE)`)
		_, _ = database.ExecContext(cleanup, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
			WHERE usename = $1`, role)
		if _, err := database.ExecContext(cleanup, `DROP ROLE IF EXISTS `+quote(role)); err != nil {
			t.Errorf("drop test role: %v", err)
		}
		_ = database.Close()
	})
	_, hostAndRest, _ := strings.Cut(strings.TrimPrefix(server, "postgres://"), "@")
	admin := "postgres://" + role + ":" +
		strings.NewReplacer("%", "%25", "@", "%40", "/", "%2F", " ", "%20", "'", "%27").Replace(password) + "@" + hostAndRest
	if parsed, err := pgconn.ParseConfig(admin); err != nil || parsed.Password != password {
		t.Fatalf("role DSN password = %q, %v", parsed.Password, err)
	}
	t.Setenv(AdminEnvironment, admin)
	resetAdminForTest(t)
	var given string
	_, _, err = CreateClone(ctx, "velvet_test_", "redaction:encoded:"+role, func(_ context.Context, dsn string) error {
		given = dsn
		return fmt.Errorf("build template with %s failed", dsn)
	})
	if err == nil || given == "" {
		t.Fatalf("CreateClone with a failing build = %v (build saw %q)", err, given)
	}
	for _, form := range passwordSpellingsForTest(admin, given, password) {
		if strings.Contains(err.Error(), form) {
			t.Errorf("a failed template build carried the password spelled %q: %v", form, err)
		}
	}
}
