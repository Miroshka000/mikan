// Package testdb makes the databases of the test fixtures: storetest's and those of the store
// package's own tests, which cannot import storetest. It stays out of the panel binary.
//
// A fixture has a database of its own on the server MIKAN_TEST_DATABASE_URL names, a copy of the
// template of its test process: the migrations run once for a process, where they took most of the
// time of the tests, and a copy is there in a fraction of a second. What PostgreSQL has once for a
// database, such as the locks an application takes by number and the open transactions, is of one
// fixture alone with it.
package testdb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// schema is where the tables of a fixture are in its database: a schema with a name of its own, as
// an installation's may be.
const schema = "mikan_fixture"

// The names of the databases: the token of the process that made them, then one of the fixture's
// own; the template has the first alone.
const (
	prefix       = "mikan_test_"
	namesPattern = `^` + prefix + `[0-9a-f]{16}(_[0-9a-f]{16})?$`
)

// insufficientPrivilege and duplicateDatabase are PostgreSQL's codes.
const (
	insufficientPrivilege = "42501"
	duplicateDatabase     = "42P04"
)

// process is what this process has on the server.
var process = struct {
	token string
	mu    sync.Mutex
	// lease holds the advisory lock of the token as long as the process lives, which tells the next
	// one that the databases with it are in use (sweep); nil: there is no template yet.
	lease *pgx.Conn
}{token: newToken()}

func newToken() string {
	var token [8]byte
	rand.Read(token[:])
	return hex.EncodeToString(token[:])
}

// NewName is a name for the database of one more fixture.
func NewName() string { return templateName() + "_" + newToken() }

func templateName() string { return prefix + process.token }

// Open opens the database name, made from the template when it is not there: the same name, as long
// as it is open, is the same data. open brings the schema of its DSN to this binary's version and
// calls cleanup, which may be nil, once what it opened is closed; the database goes then.
func Open[S io.Closer](ctx context.Context, name string, open func(ctx context.Context, dsn string, cleanup func() error) (S, error)) (S, error) {
	var none S
	server, err := server()
	if err != nil {
		return none, err
	}
	err = ensureTemplate(ctx, server, func(dsn string) error {
		s, err := open(ctx, dsn, nil)
		if err != nil {
			return err
		}
		return s.Close()
	})
	if err != nil {
		return none, err
	}
	if err := create(ctx, server, name, templateName()); err != nil && !hasCode(err, duplicateDatabase) {
		return none, err
	}
	// The end of the test may have ended ctx.
	return open(ctx, dsnOf(server, name), func() error { return exec(context.WithoutCancel(ctx), server, dropSQL(name)) })
}

func server() (string, error) {
	dsn := os.Getenv("MIKAN_TEST_DATABASE_URL")
	if dsn == "" {
		return "", errors.New("tests require MIKAN_TEST_DATABASE_URL pointing to a disposable PostgreSQL database")
	}
	return dsn, nil
}

// DSN leads to the tables of the fixture db is connected to, for a connection of the test's own.
func DSN(ctx context.Context, db *sql.DB) (string, error) {
	server, err := server()
	if err != nil {
		return "", err
	}
	var name string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&name); err != nil {
		return "", err
	}
	return dsnOf(server, name), nil
}

func dsnOf(server, name string) string {
	u, err := url.Parse(server)
	if err != nil || !strings.Contains(server, "://") {
		return server + " dbname=" + name + " search_path=" + schema // keyword/value form
	}
	u.Path = "/" + name
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	return u.String()
}

// ensureTemplate makes the template of this process with its first fixture; migrate makes the
// tables in it.
func ensureTemplate(ctx context.Context, server string, migrate func(dsn string) error) error {
	process.mu.Lock()
	defer process.mu.Unlock()
	if process.lease != nil {
		return nil
	}
	lease, err := pgx.Connect(ctx, server)
	if err != nil {
		return err
	}
	if err := makeTemplate(ctx, lease, server, migrate); err != nil {
		return errors.Join(err, lease.Close(context.WithoutCancel(ctx)))
	}
	process.lease = lease
	return nil
}

func makeTemplate(ctx context.Context, lease *pgx.Conn, server string, migrate func(dsn string) error) error {
	if _, err := lease.Exec(ctx, "SELECT pg_advisory_lock(hashtextextended($1, 0))", process.token); err != nil {
		return err
	}
	if err := sweep(ctx, lease); err != nil {
		return fmt.Errorf("the databases of the test processes before: %w", err)
	}
	if err := create(ctx, server, templateName(), "template1"); err != nil {
		return err
	}
	dsn := dsnOf(server, templateName())
	if err := exec(ctx, dsn, "CREATE SCHEMA "+quote(schema)); err != nil {
		return err
	}
	return migrate(dsn)
}

// sweep drops the databases of the processes that are gone: nobody drops a template once its process
// ends, nor the database of a fixture whose process was killed.
func sweep(ctx context.Context, lease *pgx.Conn) error {
	rows, err := lease.Query(ctx, "SELECT datname FROM pg_database WHERE datname ~ $1", namesPattern)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range names {
		token, _, _ := strings.Cut(strings.TrimPrefix(name, prefix), "_")
		var gone bool
		if err := lease.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1, 0))", token).Scan(&gone); err != nil {
			return err
		}
		if !gone {
			continue
		}
		if _, err := lease.Exec(ctx, dropSQL(name)); err != nil {
			return err
		}
		if _, err := lease.Exec(ctx, "SELECT pg_advisory_unlock(hashtextextended($1, 0))", token); err != nil {
			return err
		}
	}
	return nil
}

func create(ctx context.Context, server, name, template string) error {
	err := exec(ctx, server, "CREATE DATABASE "+quote(name)+" TEMPLATE "+quote(template))
	if hasCode(err, insufficientPrivilege) {
		return fmt.Errorf("the tests make databases of their own, the role of MIKAN_TEST_DATABASE_URL needs CREATEDB: %w", err)
	}
	return err
}

// dropSQL ends the connections a test left open as well: they would hold the database for good.
func dropSQL(name string) string { return "DROP DATABASE IF EXISTS " + quote(name) + " WITH (FORCE)" }

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }

func hasCode(err error, code string) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == code
}

func exec(ctx context.Context, dsn, sql string) error {
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer c.Close(context.WithoutCancel(ctx))
	_, err = c.Exec(ctx, sql)
	return err
}
