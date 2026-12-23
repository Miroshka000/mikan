package storetest

import (
	"context"
	"database/sql/driver"
	"regexp"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/stdlib"

	"mikan/internal/panel/store"
)

// Statement is one statement a store sent.
type Statement struct {
	Name   string // of its sqlc query; the text itself for one written by hand
	Writes bool   // it changes rows
}

// Trace is what a store did: its transactions that committed, each with its statements in
// order, and the statements it ran outside any.
type Trace struct {
	mu        sync.Mutex
	committed [][]Statement
	outside   []Statement
}

// WithTrace opens a second store on st's schema that notes in its Trace what it does: a test
// tells with it which of the writes of a call share a transaction. Close the store before st.
func WithTrace(ctx context.Context, st *store.Store) (*store.Store, *Trace, error) {
	t := new(Trace)
	traced, err := beside(ctx, st, func(pc *stdlib.Conn) driver.Conn { return &traceConn{Conn: pc, trace: t} })
	return traced, t, err
}

// Take is what was noted since the last Take.
func (t *Trace) Take() (committed [][]Statement, outside []Statement) {
	t.mu.Lock()
	defer t.mu.Unlock()
	committed, outside = t.committed, t.outside
	t.committed, t.outside = nil, nil
	return committed, outside
}

// traceConn is pgx's connection that notes what goes through it. database/sql gives a
// connection to one goroutine at a time.
type traceConn struct {
	*stdlib.Conn
	trace *Trace
	open  *traceTx // the transaction on the connection now
}

type traceTx struct {
	driver.Tx
	conn       *traceConn
	statements []Statement
}

func (c *traceConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	c.open = &traceTx{Tx: tx, conn: c}
	return c.open, nil
}

func (tx *traceTx) Commit() error {
	tx.conn.open = nil
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	t := tx.conn.trace
	t.mu.Lock()
	defer t.mu.Unlock()
	t.committed = append(t.committed, tx.statements)
	return nil
}

func (tx *traceTx) Rollback() error {
	tx.conn.open = nil
	return tx.Tx.Rollback()
}

func (c *traceConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.note(query)
	return c.Conn.ExecContext(ctx, query, args)
}

func (c *traceConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.note(query)
	return c.Conn.QueryContext(ctx, query, args)
}

func (c *traceConn) note(query string) {
	s := statementOf(query)
	if c.open != nil {
		c.open.statements = append(c.open.statements, s)
		return
	}
	c.trace.mu.Lock()
	defer c.trace.mu.Unlock()
	c.trace.outside = append(c.trace.outside, s)
}

var (
	queryName  = regexp.MustCompile(`^-- name: (\w+) `)
	sqlComment = regexp.MustCompile(`--[^\n]*`)
	rowLock    = regexp.MustCompile(`(?i)\bFOR\s+(NO\s+KEY\s+)?UPDATE\b`)
	rowWrite   = regexp.MustCompile(`(?i)\b(INSERT\s+INTO|UPDATE|DELETE\s+FROM|MERGE\s+INTO|TRUNCATE)\s`)
)

// statementOf reads the statement by its text: a write may stand in a WITH before a SELECT,
// and a lock (FOR UPDATE) is none.
func statementOf(query string) Statement {
	s := Statement{Name: strings.TrimSpace(query)}
	if m := queryName.FindStringSubmatch(query); m != nil {
		s.Name = m[1]
	}
	s.Writes = rowWrite.MatchString(rowLock.ReplaceAllString(sqlComment.ReplaceAllString(query, ""), ""))
	return s
}
