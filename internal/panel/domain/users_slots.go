package domain

import (
	"context"
	"errors"
)

// The slot pool a new user, a reissue or a device takes its slot from: topped up when it
// runs out.

// RefillSlots tops the slot pool up after ErrNoSlots.
func (s *Users) RefillSlots(ctx context.Context) error {
	return refill(ctx, s.pool, s.changes)
}

// WithSlots runs fn, and once more after the pool is topped up when it ran out of slots
// (ErrNoSlots): what needs a free slot (a new user, a reissue, a device) takes one either way.
func (s *Users) WithSlots(ctx context.Context, fn func() error) error {
	return withSlots(ctx, s.pool, s.changes, fn)
}

func withSlots(ctx context.Context, pool *Pool, changes Changes, fn func() error) error {
	err := fn()
	if errors.Is(err, ErrNoSlots) {
		if err := refill(ctx, pool, changes); err != nil {
			return err
		}
		err = fn()
	}
	return err
}

// refill tops the pool up and tells the nodes of the new slots.
func refill(ctx context.Context, pool *Pool, changes Changes) error {
	if err := pool.Refill(ctx, RefillBatch); err != nil {
		return err
	}
	changes.SlotsChanged()
	return nil
}

// RefillFor makes sure n users can be made without running out of slots: one refill for
// what is missing, one word to the nodes (an import, before its users).
func (s *Users) RefillFor(ctx context.Context, n int) error {
	ps, err := s.pool.Stats(ctx)
	if err != nil {
		return err
	}
	missing := int64(n) - ps.Free
	if missing <= 0 {
		return nil
	}
	if err := s.pool.Refill(ctx, int(missing)); err != nil {
		return err
	}
	s.changes.SlotsChanged()
	return nil
}
