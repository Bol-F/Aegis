// Package pgtest starts one disposable PostgreSQL 18 container per test binary
// and gives each test its own database. It uses the same role script as the
// real deployment. It never touches a server it did not start.
package pgtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Image is the pinned server used by tests and by the local deployment.
const Image = "postgres:18-alpine@sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5"

var secrets = []string{"postgres_admin_password", "db_owner_password", "db_enforce_password", "db_manage_password", "db_export_password"}

// Server is a running disposable server.
type Server struct {
	Port      int
	passwords map[string]string
	container string
	dir       string
	next      int
}

var shared *Server

// Main starts the server, runs the tests and removes the server again.
func Main(m *testing.M) {
	s, err := start()
	if err != nil {
		fmt.Fprintln(os.Stderr, "these tests need a running Docker engine:", err)
		os.Exit(1)
	}
	shared = s
	code := m.Run()
	s.remove()
	os.Exit(code)
}

func root() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// docker returns only the standard output. On a fresh machine "run" downloads the
// image and reports that on the error output, which must not end up in the ID.
func docker(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", args...).Output()
	if err != nil {
		var detail []byte
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			detail = exit.Stderr
		}
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, detail)
	}
	return strings.TrimSpace(string(out)), nil
}

func start() (*Server, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "aegis-pg-")
	if err != nil {
		return nil, err
	}
	// On Linux the postgres user of the container must be able to read it. The
	// passwords are random and end with the container.
	if err := os.Chmod(dir, 0o755); err != nil {
		return nil, err
	}
	s := &Server{passwords: map[string]string{}, dir: dir}
	args := []string{"run", "--detach", "--rm", "--label", "aegis.test=1", "--publish", "127.0.0.1::5432",
		"--env", "POSTGRES_PASSWORD_FILE=/run/secrets/postgres_admin_password",
		"--volume", filepath.Join(root(), "deploy", "postgres") + ":/docker-entrypoint-initdb.d:ro"}
	if os.Getenv(OnDisk) == "" {
		// A commit in memory waits for nothing, which a measurement must not hide.
		args = append(args, "--tmpfs", "/var/lib/postgresql")
	}
	for _, name := range secrets {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		s.passwords[name] = hex.EncodeToString(b)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s.passwords[name]+"\n"), 0o644); err != nil {
			return nil, err
		}
	}
	// The time limit removes the container even if a test binary crashes.
	args = append(args, "--volume", dir+":/run/secrets:ro", "--entrypoint", "timeout", Image, "900", "docker-entrypoint.sh", "postgres", "-c", "fsync=on", "-c", "max_connections=400")
	if s.container, err = docker(ctx, args...); err != nil {
		s.remove()
		return nil, err
	}
	address, err := docker(ctx, "port", s.container, "5432/tcp")
	if err != nil {
		s.remove()
		return nil, err
	}
	_, port, err := net.SplitHostPort(strings.Fields(address)[0])
	if err != nil {
		s.remove()
		return nil, err
	}
	s.Port, _ = strconv.Atoi(port)
	for {
		// The init phase listens only on a socket, so a TCP login proves that
		// the role script finished.
		conn, err := s.admin(ctx, "aegis")
		if err == nil {
			_ = conn.Close(ctx)
			return s, nil
		}
		select {
		case <-ctx.Done():
			// The server writes its log to both outputs.
			logs, _ := exec.Command("docker", "logs", s.container).CombinedOutput()
			s.remove()
			return nil, fmt.Errorf("the server did not become ready: %w\n%s", err, logs)
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (s *Server) remove() {
	if s.container != "" {
		_, _ = docker(context.Background(), "rm", "--force", s.container)
	}
	_ = os.RemoveAll(s.dir)
}

func (s *Server) admin(ctx context.Context, database string) (*pgx.Conn, error) {
	return s.connect(ctx, database, "postgres", "postgres_admin_password")
}

func (s *Server) connect(ctx context.Context, database, user, secret string) (*pgx.Conn, error) {
	c, err := pgx.ParseConfig(fmt.Sprintf("host=127.0.0.1 port=%d dbname=%s user=%s sslmode=disable connect_timeout=5", s.Port, database, user))
	if err != nil {
		return nil, err
	}
	c.Password = s.passwords[secret]
	return pgx.ConnectConfig(ctx, c)
}

// OnDisk is the variable that moves the data from memory to a volume. The
// volume ends with the container.
const OnDisk = "AEGIS_LOAD"

// Database is an empty database owned by aegis_owner.
type Database struct {
	Server *Server
	Name   string
}

// New creates a database for one test. It copies the database that the role
// script prepared, so that a test meets the same function privileges as an
// installation.
func New(t testing.TB) *Database {
	t.Helper()
	ctx := context.Background()
	admin, err := shared.admin(ctx, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	d := &Database{Server: shared, Name: "t_" + hex.EncodeToString(b)}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+d.Name+" OWNER aegis_owner TEMPLATE aegis"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin, err := shared.admin(ctx, "postgres")
		if err != nil {
			return
		}
		defer func() { _ = admin.Close(ctx) }()
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+d.Name+" WITH (FORCE)")
	})
	return d
}

// Port returns the published server port.
func (d *Database) Port() int { return d.Server.Port }

// Password returns the password stored in a named secret file.
func (d *Database) Password(secret string) string { return d.Server.passwords[secret] }

// As connects with one of the Aegis roles: owner, enforce, manage or export.
func (d *Database) As(t testing.TB, role string) *pgx.Conn {
	t.Helper()
	return d.connect(t, "aegis_"+role, "db_"+role+"_password")
}

// Admin connects as the superuser, to arrange faults and foreign tenants.
func (d *Database) Admin(t testing.TB) *pgx.Conn {
	t.Helper()
	return d.connect(t, "postgres", "postgres_admin_password")
}

// Interrupt refuses new connections and drops the existing ones.
func (d *Database) Interrupt(t testing.TB) {
	t.Helper()
	ctx := context.Background()
	admin, err := d.Server.admin(ctx, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	for _, sql := range []string{
		"ALTER DATABASE " + d.Name + " ALLOW_CONNECTIONS false",
		"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '" + d.Name + "'",
	} {
		if _, err := admin.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
}

func (d *Database) connect(t testing.TB, user, secret string) *pgx.Conn {
	t.Helper()
	c, err := d.Server.connect(context.Background(), d.Name, user, secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}
