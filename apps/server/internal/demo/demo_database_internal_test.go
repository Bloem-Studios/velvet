package demo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
	"github.com/jackc/pgx/v5/pgconn"
)

// demoDatabase is a demo data root whose dedicated database DSN (the
// velvet_demo database over root/instance/postgres) reaches a test database
// of the test's own. The socket is a proxy that forwards each connection to
// the test server, renaming the database in the startup message, so the
// bootstrap runs unchanged against a real PostgreSQL database.
type demoDatabase struct {
	// Root is the demo data root.
	Root string
	// DSN is the demo database DSN the bootstrap is given.
	DSN string
	// TestDSN reaches the same database directly.
	TestDSN string
}

func newDemoDatabase(t *testing.T) demoDatabase {
	t.Helper()
	testDSN := storagetest.DSN(t)
	upstream, err := pgconn.ParseConfig(testDSN)
	if err != nil {
		t.Fatalf("parse test database DSN: %v", err)
	}
	// A Unix socket path is limited to about 100 bytes, which t.TempDir()
	// paths can exceed.
	root, err := os.MkdirTemp("/tmp", "velvet-demo-")
	if err != nil {
		t.Fatalf("create demo data root: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	socketDir := filepath.Join(root, config.DemoDatabaseSocketDir)
	if err := os.MkdirAll(socketDir, 0o700); err != nil {
		t.Fatalf("create demo socket directory: %v", err)
	}
	listener, err := net.Listen("unix", filepath.Join(socketDir, ".s.PGSQL.5432"))
	if err != nil {
		t.Fatalf("listen on demo socket: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	address := net.JoinHostPort(upstream.Host, strconv.Itoa(int(upstream.Port)))
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go proxyDemoConnection(client, address, upstream.Database)
		}
	}()
	dsn := "host=" + socketDir + " port=5432 dbname=" + config.DemoDatabaseName +
		" user=" + upstream.User + " password=" + upstream.Password + " sslmode=disable"
	if !config.DemoDatabaseDSN(root, dsn) {
		t.Fatalf("test demo DSN is not the dedicated demo database: %s", dsn)
	}
	return demoDatabase{Root: root, DSN: dsn, TestDSN: testDSN}
}

func proxyDemoConnection(client net.Conn, address, database string) {
	defer client.Close()
	startup, err := readDemoStartup(client)
	if err != nil {
		return
	}
	server, err := net.Dial("tcp", address)
	if err != nil {
		return
	}
	defer server.Close()
	if _, err := server.Write(renameStartupDatabase(startup, database)); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(server, client); done <- struct{}{} }()
	go func() { _, _ = io.Copy(client, server); done <- struct{}{} }()
	<-done
}

// readDemoStartup reads the startup message, declining any encryption
// request before it.
func readDemoStartup(client net.Conn) ([]byte, error) {
	for {
		header := make([]byte, 8)
		if _, err := io.ReadFull(client, header); err != nil {
			return nil, err
		}
		length := binary.BigEndian.Uint32(header)
		if length < 8 || length > 1<<16 {
			return nil, errors.New("invalid startup message")
		}
		message := make([]byte, length)
		copy(message, header)
		if _, err := io.ReadFull(client, message[8:]); err != nil {
			return nil, err
		}
		switch binary.BigEndian.Uint32(header[4:]) {
		case 80877103, 80877104: // SSLRequest, GSSENCRequest
			if _, err := client.Write([]byte{'N'}); err != nil {
				return nil, err
			}
		default:
			return message, nil
		}
	}
}

// renameStartupDatabase is the startup message with its database parameter
// set to database.
func renameStartupDatabase(message []byte, database string) []byte {
	parameters := bytes.Split(bytes.TrimRight(message[8:], "\x00"), []byte{0})
	var body bytes.Buffer
	body.Write(message[4:8])
	for index := 0; index+1 < len(parameters); index += 2 {
		value := parameters[index+1]
		if string(parameters[index]) == "database" {
			value = []byte(database)
		}
		body.Write(parameters[index])
		body.WriteByte(0)
		body.Write(value)
		body.WriteByte(0)
	}
	body.WriteByte(0)
	result := make([]byte, 4, 4+body.Len())
	binary.BigEndian.PutUint32(result, uint32(4+body.Len()))
	return append(result, body.Bytes()...)
}
