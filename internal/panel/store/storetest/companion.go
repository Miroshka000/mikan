package storetest

import (
	"context"

	"mikan/internal/panel/store/db"
)

// Companion is a store.Companion that counts what it is told, for a test to see which
// transaction of a call it went with.
type Companion struct {
	Begins, Commits int
	// OnBegin and OnCommit are what it does besides, OnCommit in the transaction; nil: nothing.
	OnBegin  func()
	OnCommit func(ctx context.Context, q *db.Queries) error
}

func (c *Companion) Begin() {
	c.Begins++
	if c.OnBegin != nil {
		c.OnBegin()
	}
}

func (c *Companion) Commit(ctx context.Context, q *db.Queries) error {
	if c.OnCommit == nil {
		return nil
	}
	return c.OnCommit(ctx, q)
}

func (c *Companion) Committed() { c.Commits++ }
