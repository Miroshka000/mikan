package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// inMigrationTx runs migrate on a database that is one connection of conn's with a transaction
// open on it, and commits the transaction once migrate succeeds. All an update does to the schema
// happens whole or not at all then: wherever it fails, by a migration, by the connection or by
// the end of the process, the release before starts again on the schema it left.
//
// The migrations' lock is held here, around the transaction, and not by goose: goose would let it
// go when its migrations are done, before the commit, and the next process would migrate the
// schema of before.
func inMigrationTx(ctx context.Context, conn *sql.DB, migrate func(db *sql.DB) error) error {
	c, err := conn.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	locker, err := migrationLock(ctx, c)
	if err != nil {
		return err
	}
	if err := locker.SessionLock(ctx, c); err != nil {
		return fmt.Errorf("PostgreSQL migrations: %w", err)
	}
	defer func() {
		// A connection that keeps the lock is closed, and the lock goes with it: back in the pool it
		// would hold up every later migration. The caller is not told, as the update may be in, and
		// an error says it is not.
		if locker.SessionUnlock(context.WithoutCancel(ctx), c) != nil {
			_ = c.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return c.Raw(func(raw any) error {
		pc, ok := raw.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("PostgreSQL migrations run on a connection of pgx, not on %T", raw)
		}
		return commitWhole(ctx, pc, migrate)
	})
}

// commitWhole is inMigrationTx on the connection itself.
func commitWhole(ctx context.Context, conn *stdlib.Conn, migrate func(db *sql.DB) error) error {
	tx, err := conn.Conn().Begin(ctx)
	if err != nil {
		return err
	}
	// It says nothing after the commit, nor on a connection that is lost: the server undoes the
	// transaction then.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := watchClient(ctx, tx); err != nil {
		return err
	}
	db := sql.OpenDB(&txConnector{conn: &txConn{Conn: conn, tx: tx}})
	defer db.Close()
	if err := migrate(db); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The commit is waited for, whatever is canceled meanwhile: one given up halfway could have
	// gone through, and nobody would know which release the schema is of.
	return tx.Commit(context.WithoutCancel(ctx))
}

// clientCheck is how often the server looks whether the process that migrates is still there.
const clientCheck = "2s"

// watchClient has the server give up a statement of tx once the client is gone. It runs one to its
// end otherwise, however long that takes, with every lock of the migrations held: an update
// stopped at the installer's limit is stopped in such a statement, and the release before could
// not start until it is over.
func watchClient(ctx context.Context, tx pgx.Tx) error {
	err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		_, err := sp.Exec(ctx, "SET LOCAL client_connection_check_interval = '"+clientCheck+"'")
		return err
	})
	// A server on Windows cannot look, and refuses: it goes on as it did.
	var refused *pgconn.PgError
	if errors.As(err, &refused) {
		return nil
	}
	return err
}

// txConnector gives database/sql the connection of a transaction, once: what migrates gets no
// other, whose changes would be apart from the transaction, and none in place of a lost one.
type txConnector struct {
	conn  *txConn
	given atomic.Bool
}

func (c *txConnector) Connect(context.Context) (driver.Conn, error) {
	if !c.given.CompareAndSwap(false, true) {
		return nil, errors.New("PostgreSQL migrations run on one connection, which is taken or lost")
	}
	return c.conn, nil
}

func (c *txConnector) Driver() driver.Driver { return stdlib.GetDefaultDriver() }

// txConn is a connection with a transaction open on it, for goose to use as if there were none: a
// transaction begun on it is a savepoint of that one, and it stays open between two uses and
// after the last.
type txConn struct {
	*stdlib.Conn
	tx pgx.Tx
}

func (c *txConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *txConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if opts != (driver.TxOptions{}) {
		return nil, errors.New("PostgreSQL migrations share one transaction: none has an isolation level or an access mode of its own")
	}
	tx, err := c.tx.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return savepoint{ctx: ctx, tx: tx}, nil
}

// ResetSession is asked before the connection is used again. pgx's own takes an open transaction
// for a forgotten one and has the connection thrown away.
func (c *txConn) ResetSession(context.Context) error { return nil }

// Close leaves the connection to the pool it is from.
func (c *txConn) Close() error { return nil }

// savepoint is a transaction begun on a txConn.
type savepoint struct {
	ctx context.Context
	tx  pgx.Tx
}

func (s savepoint) Commit() error { return s.tx.Commit(s.ctx) }

// Rollback leaves a savepoint whose context is canceled to the transaction's own rollback:
// database/sql calls it from a goroutine of its own then, when the connection may be in use for
// that one already.
func (s savepoint) Rollback() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	return s.tx.Rollback(s.ctx)
}
