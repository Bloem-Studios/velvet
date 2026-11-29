package pgtest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// A URL DSN can carry its password
// as a percent-encoded query parameter, whose key may be encoded too, and
// DatabaseDSN keeps query bytes exactly. Every password the DSN spells, raw
// and decoded, is redacted, an overridden one (the userinfo's or an earlier
// pair's) too.
func TestRedactRemovesAQueryParameterPassword(t *testing.T) {
	for _, test := range []struct {
		label, dsn, password string
		raw                  []string
	}{
		{"canonical query escape", "postgres://velvet@127.0.0.1:5432/postgres?sslmode=disable&password=p%40ss%2Bw%26rd%3Dx",
			"p@ss+w&rd=x", []string{"p%40ss%2Bw%26rd%3Dx"}},
		{"encoded key and value", "postgres://velvet@127.0.0.1:5432/postgres?pass%77ord=s%65cr%65t%21&sslmode=disable",
			"secret!", []string{"s%65cr%65t%21"}},
		// The overridden values are secrets too.
		{"overridden query value", "postgres://velvet:primary@127.0.0.1/db?password=fallback&password=primary",
			"primary", []string{"fallback"}},
		{"overridden userinfo and query", "postgres://velvet:us%65rinfo@127.0.0.1:5432/postgres?password=fir%73t&password=s%65cond",
			"second", []string{"us%65rinfo", "userinfo", "fir%73t", "first", "s%65cond"}},
	} {
		checkRedaction(t, Redact, test.label, test.dsn, test.password, test.raw)
	}
}

// Sslpassword, the client key's passphrase, is a
// secret too, the only other one pgconn reads from a DSN (passfile, sslkey,
// sslcert and sslrootcert name files). DatabaseDSN copies it through, so it
// is redacted as a password is: in a URL's query and in a keyword DSN, as
// written and decoded.
func TestRedactRemovesTheSSLPassword(t *testing.T) {
	for _, test := range []struct {
		label, dsn, password string
		spellings            []string
	}{
		{"URL query", "postgres://velvet@127.0.0.1/db?sslpassword=sekret&password=primary", "primary",
			[]string{"sekret"}},
		{"URL query, encoded key and value", "postgres://velvet:primary@127.0.0.1/db?ssl%70assword=s%65kr%65t%2Btwo",
			"primary", []string{"s%65kr%65t%2Btwo", "sekret+two"}},
		{"keyword, quoted", `host=127.0.0.1 user=velvet password=primary sslpassword='q\'uote d' dbname=postgres`,
			"primary", []string{`q\'uote d`, `q'uote d`}},
		{"keyword, unquoted", `host=127.0.0.1 user=velvet password=primary sslpassword=un\'quo\\ted dbname=postgres`,
			"primary", []string{`un\'quo\\ted`, `un'quo\ted`}},
	} {
		checkRedaction(t, Redact, test.label, test.dsn, test.password, test.spellings)
	}
}

// redactionReporter is what checkRedaction reports through: the test, or a
// recorder that reads what it would print.
type redactionReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// checkRedaction checks that redact removes password, and each of spellings,
// from an error quoting dsn and the DSN DatabaseDSN writes from it. It
// reports label and what failed, never the DSN, the password, an error or
// the message: each can carry the password.
func checkRedaction(reporter redactionReporter, redact func(error, string) error, label, dsn, password string,
	spellings []string) {
	reporter.Helper()
	parsed, err := pgconn.ParseConfig(dsn)
	if err != nil {
		reporter.Errorf("%s: the DSN does not parse", label)
		return
	}
	if parsed.Password != password {
		reporter.Errorf("%s: the DSN parses to another password than the case names", label)
		return
	}
	rewritten, err := DatabaseDSN(dsn, "velvet_test_0123")
	if err != nil {
		reporter.Errorf("%s: DatabaseDSN failed", label)
		return
	}
	message := redact(fmt.Errorf("build with %s, then %s", dsn, rewritten), dsn).Error()
	for index, form := range append([]string{password}, spellings...) {
		if strings.Contains(message, form) {
			reporter.Errorf("%s: a password survived redaction (spelling %d of the case)", label, index)
		}
	}
}

// recordedRedactionReports records what checkRedaction would print.
type recordedRedactionReports struct{ messages []string }

func (*recordedRedactionReports) Helper() {}

func (reports *recordedRedactionReports) Errorf(format string, args ...any) {
	reports.messages = append(reports.messages, fmt.Sprintf(format, args...))
}

// A redaction check that fails reports its case
// and that the password survived, never the DSN, the password or the
// message: each of those carries it.
func TestARedactionCheckNeverPrintsThePassword(t *testing.T) {
	const dsn = "postgres://velvet:synthetic_review_secret@127.0.0.1/db?sslpassword=synthetic_ssl_secret"
	secrets := []string{"synthetic_review_secret", "synthetic_ssl_secret"}
	keep := func(err error, _ string) error { return err }
	for name, check := range map[string]func(*recordedRedactionReports){
		"a spelling that survived": func(reports *recordedRedactionReports) {
			checkRedaction(reports, keep, "leaky", dsn, secrets[0], secrets[1:])
		},
		"a password that does not parse as named": func(reports *recordedRedactionReports) {
			checkRedaction(reports, Redact, "misnamed", dsn, "another_synthetic_secret", nil)
		},
	} {
		reports := &recordedRedactionReports{}
		check(reports)
		if len(reports.messages) == 0 {
			t.Errorf("%s: the check reported nothing", name)
		}
		for _, message := range reports.messages {
			for _, secret := range append(secrets, "another_synthetic_secret") {
				if strings.Contains(message, secret) {
					t.Errorf("%s: the check printed a password: a message of %d bytes carries it", name, len(message))
				}
			}
		}
	}
}
