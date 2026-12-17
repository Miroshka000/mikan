package addonkv

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"mikan/internal/panel/store/db"
)

// OpKind is what an operation does.
type OpKind int

const (
	OpGet OpKind = iota + 1
	OpPut
	OpDelete
	OpIncr
)

// Op is one operation on one key. TTL is seconds to live: without it a put keeps its value
// until it is deleted, and an incr keeps the end of the value it adds to.
type Op struct {
	Kind     OpKind
	Key      string
	Value    []byte // put
	By       int64  // incr
	TTL      int64  // put, incr
	IfAbsent bool   // put: only where no live value is
	IfMatch  *int64 // put, delete: only over this version of a live value
}

// Result is what one operation came to: the value a get read, the key and version a put
// wrote, the count an incr left; or Err, the refusal of this operation alone (ErrNotFound,
// ErrVersionMismatch, ErrTooLarge, ErrQuotaExceeded, ErrNotInteger, ErrOverflow).
type Result struct {
	Entry Entry
	Err   error
}

// check refuses what no value in the store could make right.
func (op Op) check() error {
	switch {
	case op.Kind < OpGet || op.Kind > OpIncr:
		return fmt.Errorf("addonkv: no operation %d", op.Kind)
	case !ValidKey(op.Key):
		return ErrBadKey
	case op.TTL < 0 || op.TTL > MaxTTL:
		return ErrBadTTL
	}
	return nil
}

// Apply runs ops on the namespace ns one after another, as if each were a request of its
// own: a later one sees what an earlier one did, and the refusal of one leaves the others be.
// They run in one transaction over the rows of their keys, locked at once, so a batch is a
// few statements whatever its size; a batch of reads alone locks nothing. The error is the
// batch's: a malformed operation (ErrBadKey, ErrBadTTL, ErrBadBatch) or the database's.
func (s *Store) Apply(ctx context.Context, ns string, ops []Op) ([]Result, error) {
	if len(ops) == 0 || len(ops) > MaxBatch {
		return nil, ErrBadBatch
	}
	for _, op := range ops {
		if err := op.check(); err != nil {
			return nil, err
		}
	}
	now := s.now().Unix()
	keys := keysOf(ops)
	if !slices.ContainsFunc(ops, func(op Op) bool { return op.Kind != OpGet }) {
		rows, err := s.st.Q.GetAddonValues(ctx, db.GetAddonValuesParams{AddonID: ns, Keys: keys, Now: now})
		if err != nil {
			return nil, err
		}
		return newBatch(rows, now, 0).run(ops), nil
	}
	quota, err := s.quota(ctx)
	if err != nil {
		return nil, err
	}
	var results []Result
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		b, err := lockBatch(ctx, q, ns, keys, now, quota)
		if err != nil {
			return err
		}
		results = b.run(ops)
		return b.write(ctx, q, ns)
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// keysOf are the keys ops name, each once, in order.
func keysOf(ops []Op) []string {
	keys := make([]string, 0, len(ops))
	for _, op := range ops {
		keys = append(keys, op.Key)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// slot is what a key holds; version 0: nothing.
type slot struct {
	value   []byte
	version int64
	expires int64 // unix seconds; 0: kept until deleted
}

func (v slot) live(now int64) bool { return v.version > 0 && (v.expires == 0 || v.expires > now) }

// size is what the value takes of the quota while it lives: its key and its bytes.
func (v slot) size(key string, now int64) int64 {
	if !v.live(now) {
		return 0
	}
	return int64(len(key) + len(v.value))
}

func (v slot) entry(key string) Entry {
	return Entry{Key: key, Value: v.value, Version: v.version, ExpiresAt: v.expires}
}

// batch is the keys of a batch as its operations leave them; write puts that in the table.
type batch struct {
	now     int64
	quota   int64 // bytes the namespace may take; 0: no bound
	used    int64 // what its live values take now
	slots   map[string]slot
	stored  map[string]bool // the key has a row in the table, live or expired
	changed map[string]bool
}

func newBatch(rows []db.AddonKv, now, quota int64) *batch {
	b := &batch{now: now, quota: quota, slots: make(map[string]slot, len(rows)), stored: make(map[string]bool, len(rows)),
		changed: map[string]bool{}}
	for _, r := range rows {
		v := slot{value: r.Value, version: r.Version, expires: r.ExpiresAt.Int64}
		b.slots[r.Key], b.stored[r.Key] = v, true
		b.used += v.size(r.Key, now)
	}
	return b
}

// lockBatch locks the rows of keys and reads what the rest of the namespace takes, which the
// quota needs alone.
func lockBatch(ctx context.Context, q *db.Queries, ns string, keys []string, now, quota int64) (*batch, error) {
	rows, err := q.LockAddonValues(ctx, db.LockAddonValuesParams{AddonID: ns, Keys: keys})
	if err != nil {
		return nil, err
	}
	b := newBatch(rows, now, quota)
	if quota > 0 {
		others, err := q.AddonKVSizeExcept(ctx, db.AddonKVSizeExceptParams{AddonID: ns, Keys: keys, Now: now})
		if err != nil {
			return nil, err
		}
		b.used += others
	}
	return b, nil
}

func (b *batch) run(ops []Op) []Result {
	out := make([]Result, len(ops))
	for i, op := range ops {
		switch op.Kind {
		case OpGet:
			out[i] = b.get(op.Key)
		case OpPut:
			out[i] = b.put(op)
		case OpDelete:
			out[i] = b.delete(op)
		case OpIncr:
			out[i] = b.incr(op)
		}
	}
	return out
}

func (b *batch) get(key string) Result {
	v := b.slots[key]
	if !v.live(b.now) {
		return Result{Err: ErrNotFound}
	}
	return Result{Entry: v.entry(key)}
}

func (b *batch) put(op Op) Result {
	if len(op.Value) > MaxValue {
		return Result{Err: ErrTooLarge}
	}
	v := b.slots[op.Key]
	live := v.live(b.now)
	if op.IfAbsent && live || op.IfMatch != nil && (!live || v.version != *op.IfMatch) {
		return Result{Err: ErrVersionMismatch}
	}
	return b.set(op.Key, op.Value, b.expiry(op.TTL))
}

func (b *batch) delete(op Op) Result {
	v := b.slots[op.Key]
	if op.IfMatch != nil && (!v.live(b.now) || v.version != *op.IfMatch) {
		return Result{Err: ErrVersionMismatch}
	}
	b.used -= v.size(op.Key, b.now)
	b.slots[op.Key], b.changed[op.Key] = slot{}, true
	return Result{}
}

// incr adds op.By to the count under the key, which starts at 0 where no live value is.
func (b *batch) incr(op Op) Result {
	v := b.slots[op.Key]
	var count int64
	if v.live(b.now) {
		n, err := ParseInt(v.value)
		if err != nil {
			return Result{Err: ErrNotInteger}
		}
		count = n
	}
	sum := count + op.By
	if (sum > count) != (op.By > 0) {
		return Result{Err: ErrOverflow}
	}
	expires := b.expiry(op.TTL)
	if op.TTL == 0 && v.live(b.now) {
		expires = v.expires
	}
	return b.set(op.Key, strconv.AppendInt(nil, sum, 10), expires)
}

// set writes value under key over whatever is there. The version goes on from the key's
// last one, an expired value's too, so its old ETag never matches again.
func (b *batch) set(key string, value []byte, expires int64) Result {
	v := b.slots[key]
	used := b.used - v.size(key, b.now) + int64(len(key)+len(value))
	if b.quota > 0 && used > b.quota {
		return Result{Err: ErrQuotaExceeded}
	}
	next := slot{value: value, version: v.version + 1, expires: expires}
	b.slots[key], b.changed[key], b.used = next, true, used
	return Result{Entry: next.entry(key)}
}

// expiry is the end of a value written with ttl; 0: none.
func (b *batch) expiry(ttl int64) int64 {
	if ttl == 0 {
		return 0
	}
	return b.now + ttl
}

// write puts the keys the batch changed in the table: one statement for the values, one for
// the keys left without one.
func (b *batch) write(ctx context.Context, q *db.Queries, ns string) error {
	put := db.PutAddonValuesParams{AddonID: ns, UpdatedAt: b.now}
	var gone []string
	for _, key := range slices.Sorted(maps.Keys(b.changed)) {
		v := b.slots[key]
		switch {
		case v.version > 0:
			put.Keys = append(put.Keys, key)
			put.Vals = append(put.Vals, v.value)
			put.Versions = append(put.Versions, v.version)
			put.Expires = append(put.Expires, v.expires)
		case b.stored[key]:
			gone = append(gone, key)
		}
	}
	if len(put.Keys) > 0 {
		if err := q.PutAddonValues(ctx, put); err != nil {
			return err
		}
	}
	if len(gone) == 0 {
		return nil
	}
	return q.DeleteAddonValues(ctx, db.DeleteAddonValuesParams{AddonID: ns, Keys: gone})
}
