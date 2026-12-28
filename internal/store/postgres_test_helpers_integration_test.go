//go:build integration

package store_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store/migrations"
	"github.com/jozala/omnigrex/internal/store/postgrestest"
)

// postgresFixture is one database on a PostgreSQL server; hostPort is the
// server's host:port address.
type postgresFixture struct{ hostPort, database, fixture string }

func (postgres postgresFixture) databaseURL(withPassword bool) string {
	return postgrestest.URL(postgres.hostPort, postgres.database, withPassword)
}

// postgresServer is a postgrestest.Server with the fixture of its startup
// database for timing records.
type postgresServer struct {
	postgresFixture
	*postgrestest.Server
}

var sharedPostgres struct {
	once   sync.Once
	server *postgresServer
	err    error
}

// Only integration binaries get this TestMain. Startup is lazy so selecting
// non-database tests or the externally provisioned Pi Workflow needs no Docker.
func TestMain(m *testing.M) {
	code := m.Run()
	if sharedPostgres.server != nil {
		if err := sharedPostgres.server.close(postgresSuiteLogger{}); err != nil {
			fmt.Fprintf(os.Stderr, "remove shared PostgreSQL fixture: %v\n", err)
			if code == 0 {
				code = 1
			}
		}
	}
	os.Exit(code)
}

type postgresSuiteLogger struct{}

func (postgresSuiteLogger) Helper() {}
func (postgresSuiteLogger) Logf(format string, args ...any) {
	fmt.Printf(format+"\n", args...)
}

// migratedTemplate is the database that startMigratedPostgres copies.
var migratedTemplate struct {
	once sync.Once
	err  error
}

const migratedTemplateName = "template_migrated"

// startPostgres gives each caller an empty database, never a pre-migrated
// template or a transaction shared with another fixture. Only the process is
// reused, and each application's pools still belong to its own test.
func startPostgres(t *testing.T) postgresFixture {
	t.Helper()
	return startSharedDatabase(t, (*postgresServer).CreateDatabase)
}

// startMigratedPostgres is startPostgres, but the database already has the
// current schema: it is a copy of a template that the migrations fill once.
// A test of migrations or of the first start of a store needs startPostgres.
func startMigratedPostgres(t *testing.T) postgresFixture {
	t.Helper()
	return startSharedDatabase(t, func(server *postgresServer, ctx context.Context, name string) error {
		migratedTemplate.once.Do(func() {
			// The template outlives the test that happens to need it first.
			prepare, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			migratedTemplate.err = server.PrepareTemplate(prepare, migratedTemplateName, migrateDatabase)
		})
		if migratedTemplate.err != nil {
			return fmt.Errorf("prepare the migrated template: %w", migratedTemplate.err)
		}
		return server.CopyDatabase(ctx, name, migratedTemplateName)
	})
}

func migrateDatabase(ctx context.Context, databaseURL string) error {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	return migrations.Run(ctx, pool)
}

func startSharedDatabase(t *testing.T, create func(server *postgresServer, ctx context.Context, name string) error) postgresFixture {
	t.Helper()
	sharedPostgres.once.Do(func() {
		sharedPostgres.server, sharedPostgres.err = startPostgresServer(t)
	})
	if sharedPostgres.err != nil {
		t.Fatalf("start shared PostgreSQL: %v", sharedPostgres.err)
	}
	server := sharedPostgres.server
	fixture := postgresFixture{hostPort: server.hostPort, fixture: fmt.Sprint(fixtureTimingSequence.Add(1))}
	fixture.database = "fixture_" + fixture.fixture
	// Register before attempting CREATE: a lost/cancelled response must not
	// leave a database behind until suite teardown. Names are uniquely owned
	// by this process and this fixture, never derived from external databases.
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		finish := beginFixturePhase(t, fixture.fixture, "postgres_database_drop")
		err := server.DropDatabase(cleanup, fixture.database)
		finish(err)
		if err != nil {
			t.Errorf("remove isolated PostgreSQL database: %v", err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	finish := beginFixturePhase(t, fixture.fixture, "postgres_database_create")
	err := create(server, ctx, fixture.database)
	finish(err)
	if err != nil {
		t.Fatalf("create isolated PostgreSQL database: %v", err)
	}
	registerPostgresTiming(t, fixture)
	return fixture
}

// Startup, password, and cold-schema qualification retain fresh processes.
func startIsolatedPostgres(t *testing.T) postgresFixture {
	t.Helper()
	server, err := startPostgresServer(t)
	if server != nil {
		t.Cleanup(func() {
			if err := server.close(t); err != nil {
				t.Errorf("remove isolated PostgreSQL server: %v", err)
			}
		})
	}
	if err != nil {
		t.Fatalf("start isolated PostgreSQL: %v", err)
	}
	registerPostgresTiming(t, server.postgresFixture)
	return server.postgresFixture
}

func registerPostgresTiming(t *testing.T, fixture postgresFixture) {
	t.Helper()
	key := fixture.hostPort + "\x00/" + fixture.database
	fixtureTimingDatabases.Store(key, fixture.fixture)
	t.Cleanup(func() { fixtureTimingDatabases.Delete(key) })
}

func startPostgresServer(logger fixtureTimingLogger) (*postgresServer, error) {
	return startNamedPostgresServer(logger, postgresContainerName())
}

func postgresContainerName() string {
	return postgrestest.ContainerName()
}

// fixturePhases records the fixture timing of each phase of fixture.
func fixturePhases(logger fixtureTimingLogger, fixture string) postgrestest.Phases {
	return func(phase string) func(error) { return beginFixturePhase(logger, fixture, phase) }
}

func startNamedPostgresServer(logger fixtureTimingLogger, name string) (*postgresServer, error) {
	logger.Helper()
	fixture := fmt.Sprint(fixtureTimingSequence.Add(1))
	started, err := postgrestest.StartServer(name, fixturePhases(logger, fixture))
	if started == nil {
		return nil, err
	}
	server := &postgresServer{postgresFixture: postgresFixture{hostPort: started.HostPort, database: postgrestest.Database, fixture: fixture}, Server: started}
	return server, err
}

func (server *postgresServer) close(logger fixtureTimingLogger) error {
	logger.Helper()
	return server.Server.Close(fixturePhases(logger, server.fixture))
}
