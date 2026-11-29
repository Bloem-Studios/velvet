// Command pgtestdb creates and drops a throwaway PostgreSQL database on the
// server VELVET_TEST_POSTGRES_ADMIN_DSN names, for test drivers outside Go
// (the TypeScript SDK's end-to-end check starts a real server on one).
//
//	go run ./internal/testsupport/pgtest/pgtestdb create <prefix>
//	    prints {"name": ..., "dsn": ...}
//	go run ./internal/testsupport/pgtest/pgtestdb drop <name>
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/pgtest"
)

var databaseName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "pgtestdb:", err)
		os.Exit(1)
	}
}

func run(arguments []string) error {
	if len(arguments) != 2 || !databaseName.MatchString(arguments[1]) {
		return errors.New("usage: pgtestdb create <prefix> | drop <name>")
	}
	switch arguments[0] {
	case "create":
		name, dsn, err := pgtest.CreateNamed(context.Background(), arguments[1])
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"name": name, "dsn": dsn})
	case "drop":
		return pgtest.Drop(arguments[1])
	default:
		return errors.New("usage: pgtestdb create <prefix> | drop <name>")
	}
}
