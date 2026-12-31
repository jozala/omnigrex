// Package postgrestest is the PostgreSQL harness of the integration test
// tier: a disposable, hardened PostgreSQL container and the empty databases
// that tests create on it. It is test support and never imported by
// production code.
//
// A Server is one container started with docker run --rm, a read-only root
// file system, tmpfs storage, no capabilities, and durability settings left
// on. Callers own its lifetime and remove it with Close. Shared starts one
// Server lazily per test binary and hands out an empty, unmigrated database,
// or a copy of a template prepared once, per test, dropped when the test
// ends; the binary's TestMain closes it.
package postgrestest

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The pinned image and the credentials of every Server.
const (
	Image    = "postgres:18-alpine@sha256:8b91ad9fee480dd9c050dd82285299bd6922db2a7cf19afb00fdb936ec561ce5"
	User     = "omnigrex"
	Password = "integration-secret"
	// Database is the database the container creates at startup.
	Database = "omnigrex"
)

// Phases observes the fixture phases of a Server: it is called when a phase
// begins and returns the function called with the phase's outcome. A nil
// Phases observes nothing.
type Phases func(phase string) func(error)

func (phases Phases) begin(phase string) func(error) {
	if phases == nil {
		return func(error) {}
	}
	return phases(phase)
}

// URL is the connection URL of database on the server at hostPort, a
// host:port address, with
// the password when withPassword is set.
func URL(hostPort, database string, withPassword bool) string {
	user := url.User(User)
	if withPassword {
		user = url.UserPassword(User, Password)
	}
	return (&url.URL{Scheme: "postgres", User: user, Host: hostPort, Path: "/" + database, RawQuery: "sslmode=disable"}).String()
}

// ContainerName is a fresh container name owned by this process.
func ContainerName() string {
	return "omnigrex-postgres-test-" + uuid.NewString()
}

// Server is one running PostgreSQL container.
type Server struct {
	// Name is the container name.
	Name string
	// HostPort is the published port on 127.0.0.1.
	HostPort string
	// Admin is a one-connection pool to Database for administration.
	Admin *pgxpool.Pool
}

// StartServer starts the container name and waits until it accepts
// connections. On failure it returns the partially started Server, whose
// Close removes whatever was created, together with the error.
func StartServer(name string, phases Phases) (*Server, error) {
	if _, err := exec.LookPath("docker"); err != nil {
		return nil, err
	}
	server := &Server{Name: name}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// The data tmpfs holds the databases of every concurrently running test.
	// The parallel PostgreSQL scenario suite peaks near 256 MiB with its
	// WAL, so the limit leaves room above that; tmpfs only uses what it holds.
	args := []string{"run", "--detach", "--rm", "--name", server.Name, "--user", "70:70", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--tmpfs", "/var/lib/postgresql:rw,noexec,nosuid,nodev,size=1g,uid=70,gid=70,mode=0700",
		"--tmpfs", "/var/run/postgresql:rw,noexec,nosuid,nodev,size=16m,uid=70,gid=70,mode=0750",
		"--tmpfs", "/tmp:rw,noexec,nosuid,nodev,size=16m,uid=70,gid=70,mode=0700",
		"--env", "POSTGRES_USER=" + User, "--env", "POSTGRES_PASSWORD=" + Password, "--env", "POSTGRES_DB=" + Database,
		"--publish", "127.0.0.1::5432", Image,
		// Reusing the process must not let WAL grow beyond the bounded fixture
		// disk. Keep fsync and synchronous commits enabled, rather than hiding
		// durability behavior to accelerate tests.
		"postgres", "-c", "max_wal_size=64MB", "-c", "min_wal_size=32MB", "-c", "checkpoint_timeout=30s"}
	finish := phases.begin("postgres_start")
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	finish(err)
	if err != nil {
		return server, fmt.Errorf("start PostgreSQL: %w\n%s", err, output)
	}
	finish = phases.begin("postgres_port")
	output, err = exec.CommandContext(ctx, "docker", "port", server.Name, "5432/tcp").CombinedOutput()
	if err != nil {
		finish(err)
		return server, fmt.Errorf("PostgreSQL port: %w\n%s", err, output)
	}
	_, port, err := net.SplitHostPort(strings.TrimSpace(string(output)))
	finish(err)
	if err != nil {
		return server, err
	}
	server.HostPort = net.JoinHostPort("127.0.0.1", port)
	configuration, err := pgxpool.ParseConfig(URL(server.HostPort, Database, true))
	if err != nil {
		return server, err
	}
	configuration.MaxConns = 1
	server.Admin, err = pgxpool.NewWithConfig(ctx, configuration)
	if err != nil {
		return server, err
	}
	finish = phases.begin("postgres_ready")
	ready, cancelReady := context.WithTimeout(ctx, 30*time.Second)
	defer cancelReady()
	for {
		ping, cancelPing := context.WithTimeout(ready, time.Second)
		err = server.Admin.Ping(ping)
		cancelPing()
		if err == nil {
			finish(nil)
			return server, nil
		}
		select {
		case <-ready.Done():
			finish(ready.Err())
			return server, fmt.Errorf("PostgreSQL readiness: %w", ready.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Close removes the container and everything in it.
func (server *Server) Close(phases Phases) error {
	if server.Admin != nil {
		server.Admin.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	finish := phases.begin("postgres_remove")
	output, err := exec.CommandContext(ctx, "docker", "rm", "--force", server.Name).CombinedOutput()
	if strings.Contains(strings.ToLower(string(output)), "no such container") {
		err = nil
	}
	finish(err)
	if err != nil {
		return fmt.Errorf("remove PostgreSQL: %w\n%s", err, output)
	}
	return nil
}

// CreateDatabase creates the empty database name from template0.
func (server *Server) CreateDatabase(ctx context.Context, name string) error {
	return server.createDatabase(ctx, name, "template0")
}

// CopyDatabase creates the database name as a copy of a template that
// PrepareTemplate made.
func (server *Server) CopyDatabase(ctx context.Context, name, template string) error {
	return server.createDatabase(ctx, name, template)
}

func (server *Server) createDatabase(ctx context.Context, name, template string) error {
	_, err := server.Admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE "+pgx.Identifier{template}.Sanitize())
	return err
}

// DropDatabase drops the database name, terminating its connections.
func (server *Server) DropDatabase(ctx context.Context, name string) error {
	_, err := server.Admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	return err
}

// Shared is one Server started lazily for a whole test binary. Its zero
// value is ready to use; the binary's TestMain calls Close after the tests.
type Shared struct {
	once      sync.Once
	server    *Server
	err       error
	databases atomic.Uint64

	templateOnce sync.Once
	template     string
	templateErr  error
}

// Database creates an empty, unmigrated database for t on the shared Server,
// registered for removal before it is created, and returns its connection
// URL with the password.
func (shared *Shared) Database(t testing.TB) string {
	t.Helper()
	return shared.create(t, shared.start(t), "template0")
}

func (shared *Shared) start(t testing.TB) *Server {
	t.Helper()
	shared.once.Do(func() { shared.server, shared.err = StartServer(ContainerName(), nil) })
	if shared.err != nil {
		t.Fatalf("start shared PostgreSQL: %v", shared.err)
	}
	return shared.server
}

// create creates database fixture_N from template for t, registered for
// removal before it is created, and returns its connection URL with the
// password.
func (shared *Shared) create(t testing.TB, server *Server, template string) string {
	t.Helper()
	name := fmt.Sprintf("fixture_%d", shared.databases.Add(1))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.DropDatabase(ctx, name); err != nil {
			t.Errorf("remove PostgreSQL database %s: %v", name, err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := server.createDatabase(ctx, name, template); err != nil {
		t.Fatalf("create PostgreSQL database: %v", err)
	}
	return URL(server.HostPort, name, true)
}

// PreparedDatabase is Database, but the database is a copy of a template
// that prepare fills once per Shared, such as with the migrated schema.
// Every call of one Shared must pass an equivalent prepare. The template
// accepts no connections after prepare returns, so it stays unchanged.
func (shared *Shared) PreparedDatabase(t testing.TB, prepare func(ctx context.Context, databaseURL string) error) string {
	t.Helper()
	server := shared.start(t)
	shared.templateOnce.Do(func() { shared.template, shared.templateErr = shared.prepareTemplate(server, prepare) })
	if shared.templateErr != nil {
		t.Fatalf("prepare the PostgreSQL template database: %v", shared.templateErr)
	}
	return shared.create(t, server, shared.template)
}

func (shared *Shared) prepareTemplate(server *Server, prepare func(ctx context.Context, databaseURL string) error) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	name := fmt.Sprintf("template_%d", shared.databases.Add(1))
	return name, server.PrepareTemplate(ctx, name, prepare)
}

// PrepareTemplate creates database name, fills it with prepare, and makes it
// a template for CopyDatabase that accepts no connections, so it stays
// unchanged.
func (server *Server) PrepareTemplate(ctx context.Context, name string, prepare func(ctx context.Context, databaseURL string) error) error {
	if err := server.CreateDatabase(ctx, name); err != nil {
		return err
	}
	if err := prepare(ctx, URL(server.HostPort, name, true)); err != nil {
		return err
	}
	// Copying a database needs it to have no connections; refuse new ones and
	// end any that prepare's pool still closes in the background.
	identifier := pgx.Identifier{name}.Sanitize()
	if _, err := server.Admin.Exec(ctx, "ALTER DATABASE "+identifier+" WITH ALLOW_CONNECTIONS false IS_TEMPLATE true"); err != nil {
		return err
	}
	_, err := server.Admin.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", name)
	return err
}

// Close removes the shared Server if one was started, also after a failed
// start.
func (shared *Shared) Close() error {
	if shared.server == nil {
		return nil
	}
	return shared.server.Close(nil)
}
