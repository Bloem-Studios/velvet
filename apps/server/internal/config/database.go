package config

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// The demo deployment's database: a dedicated PostgreSQL database
// reached only through a Unix socket directory inside the demo data root,
// so the demo has no network route to any other database server.
const (
	DemoDatabaseName      = "velvet_demo"
	DemoDatabaseSocketDir = "instance/postgres"
)

// errSQLiteRemoved is the startup refusal for an installation still
// configured for SQLite.
var errSQLiteRemoved = errors.New("VELVET_DATABASE_DRIVER=sqlite is no longer supported: Velvet Core requires " +
	"PostgreSQL. Set VELVET_DATABASE_DRIVER=postgres (the default) and VELVET_DATABASE_DSN to a PostgreSQL " +
	"connection string; docs/deployment.md describes moving an existing SQLite installation")

// validateDatabase accepts only PostgreSQL. A DSN that does not parse as a
// PostgreSQL connection string is refused at startup rather than at the
// first connection, and one that names an SQLite file says so.
func validateDatabase(driver, dsn string) error {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "postgres":
	case "sqlite", "sqlite3":
		return errSQLiteRemoved
	case "mysql":
		return errors.New("VELVET_DATABASE_DRIVER=mysql is no longer supported: Velvet Core requires PostgreSQL")
	default:
		return errors.New("VELVET_DATABASE_DRIVER must be postgres")
	}
	if strings.TrimSpace(dsn) == "" {
		return errors.New("VELVET_DATABASE_DSN must not be empty")
	}
	// Checked first: pgconn reads an SQLite file name with query parameters
	// (velvet.db?_pragma=...) as a keyword/value string, so it would parse.
	if sqliteFileDSN(dsn) {
		return errSQLiteRemoved
	}
	if _, err := pgconn.ParseConfig(dsn); err != nil {
		// The parse error can quote the DSN, which may hold a password.
		return errors.New("VELVET_DATABASE_DSN is not a PostgreSQL connection string")
	}
	return nil
}

// sqliteFileDSN reports a DSN in the removed SQLite driver's forms: a file:
// URI, :memory:, or a file name, with or without ?query parameters. A
// PostgreSQL URL is never one, and neither is a keyword/value string, whose
// part before any '?' holds '=' or whitespace, so a socket directory or a
// database name that looks like a file still parses as PostgreSQL. A name
// with ?query parameters and no '=' before them is a file whatever its
// extension: pgconn would read it as one bogus keyword. Without parameters,
// a name is a file when it ends .db, .sqlite or .sqlite3; any other bare
// word fails PostgreSQL parsing on its own.
func sqliteFileDSN(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		return false
	}
	if strings.HasPrefix(lower, "file:") {
		return true
	}
	name, _, parameters := strings.Cut(lower, "?")
	if name == "" || strings.ContainsAny(name, "= \t\r\n\f\v") {
		return false
	}
	if name == ":memory:" || parameters {
		return true
	}
	for _, suffix := range []string{".db", ".sqlite", ".sqlite3"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// DemoDatabaseDSN reports whether dsn reaches only the demo database: the
// velvet_demo database over the socket directory under the demo data root,
// with no TCP host or fallback.
func DemoDatabaseDSN(root, dsn string) bool {
	if !filepath.IsAbs(root) {
		return false
	}
	parsed, err := pgconn.ParseConfig(dsn)
	if err != nil || parsed.Database != DemoDatabaseName {
		return false
	}
	socketDir := filepath.Join(filepath.Clean(root), DemoDatabaseSocketDir)
	if parsed.Host != socketDir {
		return false
	}
	for _, fallback := range parsed.Fallbacks {
		if fallback.Host != socketDir {
			return false
		}
	}
	return true
}
