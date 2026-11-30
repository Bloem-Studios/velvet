package storage

import "database/sql"

// BloemSQL returns the connection pool for Bloem's own tables (bloem_*,
// see internal/bloem/schema). Bloem code reads upstream tables through it
// only where its plan says so, and never writes them.
func (database *Database) BloemSQL() *sql.DB {
	return database.sql
}
