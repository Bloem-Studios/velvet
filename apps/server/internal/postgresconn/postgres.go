// Package postgresconn configures PostgreSQL sessions used by Velvet.
package postgresconn

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// ParseConfig applies Velvet's defaults to a pgx connection configuration.
func ParseConfig(dsn string) (*pgx.ConnConfig, error) {
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	disableJIT(config)
	return config, nil
}

func disableJIT(config *pgx.ConnConfig) {
	// LLVM compilation adds latency to Velvet's short indexed queries, so JIT is off for good,
	// with no setting to turn it back on. A startup parameter outranks the server's
	// configuration, ALTER SYSTEM, ALTER ROLE, ALTER DATABASE and the DSN's own options, so this
	// holds on any PostgreSQL Velvet connects to.
	if config.RuntimeParams == nil {
		config.RuntimeParams = map[string]string{}
	}
	config.RuntimeParams["jit"] = "off"
}

// ResolveConfig also accepts a configuration registered with the SQL driver.
func ResolveConfig(ctx context.Context, dsn string) (*pgx.ConnConfig, error) {
	config, err := ParseConfig(dsn)
	if err == nil {
		return config, nil
	}
	registered, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	defer registered.Close()
	connection, err := registered.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	err = connection.Raw(func(driverConnection any) error {
		config = driverConnection.(*stdlib.Conn).Conn().Config()
		disableJIT(config)
		return nil
	})
	return config, err
}

func Open(dsn string) (*sql.DB, error) {
	config, err := ResolveConfig(context.Background(), dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection settings")
	}
	return stdlib.OpenDB(*config), nil
}
