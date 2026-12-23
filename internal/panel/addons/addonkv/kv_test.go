package addonkv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
)

// kvWorld is a store over a real database and a clock the test moves.
type kvWorld struct {
	*Store
	clock *time.Time
}

func newKV(t *testing.T) kvWorld {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clock := time.Unix(1_800_000_000, 0)
	return kvWorld{Store: New(st, settings.New(st.Q), func() time.Time { return clock }), clock: &clock}
}

func (w kvWorld) do(t *testing.T, ns string, op Op) (Entry, error) {
	t.Helper()
	return w.Do(context.Background(), ns, op)
}

func (w kvWorld) put(t *testing.T, ns, key, value string) Entry {
	t.Helper()
	e, err := w.do(t, ns, Op{Kind: OpPut, Key: key, Value: []byte(value)})
	if err != nil {
		t.Fatalf("put %s: %v", key, err)
	}
	return e
}

func (w kvWorld) setLimit(t *testing.T, mib int64) {
	t.Helper()
	if err := settings.Set(context.Background(), w.set, LimitKey, mib); err != nil {
		t.Fatal(err)
	}
}

func version(v int64) *int64 { return &v }

// A value comes back as it went in, and every write gives it the next version.
func TestPutGetVersions(t *testing.T) {
	w := newKV(t)
	if e := w.put(t, "a", "chat:555", "menu=12"); e.Version != 1 || e.Key != "chat:555" {
		t.Fatalf("first put: %+v", e)
	}
	if e := w.put(t, "a", "chat:555", "menu=13"); e.Version != 2 {
		t.Fatalf("second put: %+v", e)
	}
	e, err := w.do(t, "a", Op{Kind: OpGet, Key: "chat:555"})
	if err != nil || string(e.Value) != "menu=13" || e.Version != 2 || e.ExpiresAt != 0 {
		t.Fatalf("get: %+v %v", e, err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpGet, Key: "chat:556"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a key never written: %v", err)
	}
	if e := w.put(t, "a", "empty", ""); e.Version != 1 {
		t.Fatalf("an empty value: %+v", e)
	}
	if e, err := w.do(t, "a", Op{Kind: OpGet, Key: "empty"}); err != nil || len(e.Value) != 0 {
		t.Fatalf("an empty value read back: %+v %v", e, err)
	}
}

// If-Match makes a compare-and-set: a write or a delete over another version, or over no live
// value, is refused and changes nothing.
func TestCompareAndSet(t *testing.T) {
	w := newKV(t)
	w.put(t, "a", "k", "v1")
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "k", Value: []byte("v2"), IfMatch: version(7)}); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("a stale version: %v", err)
	}
	if e, err := w.do(t, "a", Op{Kind: OpPut, Key: "k", Value: []byte("v2"), IfMatch: version(1)}); err != nil || e.Version != 2 {
		t.Fatalf("the current version: %+v %v", e, err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "none", Value: []byte("x"), IfMatch: version(1)}); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("If-Match over no value: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpDelete, Key: "k", IfMatch: version(1)}); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("a delete of a stale version: %v", err)
	}
	if e, err := w.do(t, "a", Op{Kind: OpGet, Key: "k"}); err != nil || string(e.Value) != "v2" {
		t.Fatalf("a refused delete removed the value: %+v %v", e, err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpDelete, Key: "k", IfMatch: version(2)}); err != nil {
		t.Fatalf("a delete of the current version: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpGet, Key: "k"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpDelete, Key: "k"}); err != nil {
		t.Fatalf("a delete of no value: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpDelete, Key: "k", IfMatch: version(2)}); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("a conditional delete of no value: %v", err)
	}
}

// if_absent writes only where no live value is; a value with a TTL is gone when it ends, and
// its key's version goes on past it, so its old ETag never matches again.
func TestIfAbsentAndTTL(t *testing.T) {
	w := newKV(t)
	mark := Op{Kind: OpPut, Key: "sent:917", Value: []byte("1"), IfAbsent: true, TTL: 60}
	e, err := w.do(t, "a", mark)
	if err != nil || e.ExpiresAt != w.clock.Unix()+60 {
		t.Fatalf("mark: %+v %v", e, err)
	}
	if _, err := w.do(t, "a", mark); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("the second mark: %v", err)
	}
	*w.clock = w.clock.Add(60 * time.Second)
	if _, err := w.do(t, "a", Op{Kind: OpGet, Key: "sent:917"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an expired value: %v", err)
	}
	if page, _, err := w.List(context.Background(), "a", "", "", 10); err != nil || len(page) != 0 {
		t.Fatalf("an expired value listed: %+v %v", page, err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "sent:917", Value: []byte("x"), IfMatch: version(1)}); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("If-Match over an expired value: %v", err)
	}
	if e, err := w.do(t, "a", Op{Kind: OpPut, Key: "sent:917", Value: []byte("1"), IfAbsent: true}); err != nil || e.Version != 2 || e.ExpiresAt != 0 {
		t.Fatalf("over an expired value, with the version going on: %+v %v", e, err)
	}
	if e, err := w.do(t, "a", Op{Kind: OpPut, Key: "long", Value: []byte("v"), TTL: MaxTTL}); err != nil || e.ExpiresAt != w.clock.Unix()+MaxTTL {
		t.Fatalf("366 days: %+v %v", e, err)
	}
}

// What no value could make right refuses the whole call; a value too large refuses its own
// operation.
func TestLimits(t *testing.T) {
	w := newKV(t)
	for _, k := range []string{"", "a b", "ключ", strings.Repeat("k", 257), "a\x00", ".", ".."} {
		if _, err := w.do(t, "a", Op{Kind: OpPut, Key: k, Value: []byte("v")}); !errors.Is(err, ErrBadKey) {
			t.Errorf("key %q: %v", k, err)
		}
	}
	for _, k := range []string{strings.Repeat("k", 256), "...", ".env", "a/../b", "./a"} {
		if _, err := w.do(t, "a", Op{Kind: OpPut, Key: k, Value: []byte("v")}); err != nil {
			t.Errorf("key %q: %v", k, err)
		}
	}
	for _, p := range []string{".", "..", ".env"} {
		if !ValidPrefix(p) {
			t.Errorf("a prefix %q refused", p)
		}
	}
	for _, ttl := range []int64{-1, MaxTTL + 1} {
		if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "t", Value: []byte("v"), TTL: ttl}); !errors.Is(err, ErrBadTTL) {
			t.Errorf("ttl %d: %v", ttl, err)
		}
	}
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "big", Value: bytes.Repeat([]byte("x"), MaxValue)}); err != nil {
		t.Errorf("64 KiB: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "big", Value: bytes.Repeat([]byte("x"), MaxValue+1)}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a value over the limit: %v", err)
	}
	if _, err := w.Apply(context.Background(), "a", nil); !errors.Is(err, ErrBadBatch) {
		t.Errorf("no operations: %v", err)
	}
	if _, err := w.Apply(context.Background(), "a", make([]Op, MaxBatch+1)); !errors.Is(err, ErrBadBatch) {
		t.Errorf("101 operations: %v", err)
	}
	for _, limit := range []int{0, MaxList + 1} {
		if _, _, err := w.List(context.Background(), "a", "", "", limit); !errors.Is(err, ErrBadLimit) {
			t.Errorf("a page of %d: %v", limit, err)
		}
	}
}

// The admin's limit bounds a namespace: 256 MiB without a setting, a rewrite in place is not
// counted twice, a delete gives room back, 0 is no bound, and each namespace has its own.
func TestQuota(t *testing.T) {
	w := newKV(t)
	ctx := context.Background()
	if mib, unlimited, err := LimitMiB(ctx, w.set); err != nil || unlimited || mib != DefaultMiB {
		t.Fatalf("the default limit: %d %v %v", mib, unlimited, err)
	}
	const quota = 1 << 20
	w.setLimit(t, 1)
	// A value takes its key, its bytes and RowBytes: 15 of these fit in a MiB, the 16th does not.
	value := bytes.Repeat([]byte("x"), MaxValue)
	const each = len("fill/000") + MaxValue + RowBytes
	for n := range quota/each + 1 {
		_, err := w.do(t, "a", Op{Kind: OpPut, Key: fmt.Sprintf("fill/%03d", n), Value: value})
		if fits := (n+1)*each <= quota; fits != (err == nil) || !fits && !errors.Is(err, ErrQuotaExceeded) {
			t.Fatalf("value %d: %v", n, err)
		}
	}
	pad := quota - quota/each*each - len("pad") - RowBytes
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "pad", Value: value[:pad]}); err != nil {
		t.Fatalf("up to the quota exactly: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpIncr, Key: "count", By: 1}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("an incr past the quota: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "fill/000", Value: value}); err != nil {
		t.Fatalf("a rewrite at the quota: %v", err)
	}
	if _, err := w.do(t, "b", Op{Kind: OpPut, Key: "x", Value: value}); err != nil {
		t.Fatalf("another namespace: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpDelete, Key: "fill/000"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "after-delete", Value: value[:MaxValue/2]}); err != nil {
		t.Fatalf("the room a delete gave back: %v", err)
	}
	w.setLimit(t, 0)
	if mib, unlimited, err := LimitMiB(ctx, w.set); err != nil || !unlimited || mib != 0 {
		t.Fatalf("no limit: %d %v %v", mib, unlimited, err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "more", Value: value}); err != nil {
		t.Fatalf("a write with no quota: %v", err)
	}
}

// fill writes n rows of ns in one statement: keys k00001 and on, each holding value.
func (w kvWorld) fill(t *testing.T, ns string, n int, value string) {
	t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), `INSERT INTO addon_kv (addon_id, key, value, version, updated_at)
		SELECT $1, 'k' || lpad(i::text, 5, '0'), convert_to($2, 'UTF8'), 1, 1 FROM generate_series(1, $3::int) AS i`, ns, value, n); err != nil {
		t.Fatal(err)
	}
}

// race runs fn n times at once. The pool holds a connection for each before the start:
// else the writers begin as their connections open, one after another, and never overlap.
func (w kvWorld) race(t *testing.T, n int, fn func(i int)) {
	t.Helper()
	var warm sync.WaitGroup
	for range n {
		warm.Go(func() {
			if _, err := w.st.DB.ExecContext(context.Background(), "SELECT pg_sleep(0.1)"); err != nil {
				t.Error(err)
			}
		})
	}
	warm.Wait()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			fn(i)
		})
	}
	close(start)
	wg.Wait()
}

// A key takes RowBytes of the quota besides its bytes and its value's: a namespace of tiny
// values holds about as many as its MiB holds rows, not many times more.
func TestQuotaCountsRows(t *testing.T) {
	w := newKV(t)
	w.setLimit(t, 1)
	const each = len("k00001") + len("v") + RowBytes
	w.fill(t, "a", (1<<20)/each, "v")
	// What is left is less than a key of one byte with a value of one byte takes; without
	// RowBytes the rows would have taken less than a tenth of the MiB.
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "k", Value: []byte("v")}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("one more tiny value: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "k00001", Value: []byte("w")}); err != nil {
		t.Fatalf("a rewrite of the same size: %v", err)
	}
}

// stored is what the rows of ns take of the quota, live and expired.
func (w kvWorld) stored(t *testing.T, ns string) int64 {
	t.Helper()
	var size int64
	if err := w.st.DB.QueryRowContext(context.Background(), `SELECT COALESCE(sum(octet_length(value) + octet_length(key) + $2::bigint), 0)
		FROM addon_kv WHERE addon_id = $1`, ns, RowBytes).Scan(&size); err != nil {
		t.Fatal(err)
	}
	return size
}

// Values that expired take the disk until they are deleted, so they count: writes of ever new
// keys that live a second go on, over what the ones before left, and never past the quota.
func TestExpiredValuesKeepToTheQuota(t *testing.T) {
	w := newKV(t)
	w.setLimit(t, 1)
	value := bytes.Repeat([]byte("x"), MaxValue)
	for batch := range 40 {
		ops := make([]Op, 14)
		for i := range ops {
			ops[i] = Op{Kind: OpPut, Key: fmt.Sprintf("b%02d/%02d", batch, i), Value: value, TTL: 1}
		}
		results, err := w.Apply(context.Background(), "a", ops)
		if err != nil || slices.ContainsFunc(results, func(r Result) bool { return r.Err != nil }) {
			t.Fatalf("batch %d: %v %v", batch, results[0].Err, err)
		}
		if size := w.stored(t, "a"); size > 1<<20 {
			t.Fatalf("after batch %d the namespace takes %d bytes of a quota of 1 MiB", batch, size)
		}
		*w.clock = w.clock.Add(time.Second)
	}
}

// A write short of room takes it from the expired values of its own namespace, however small
// they are and its own keys' too, and leaves the live ones and the other namespaces be.
func TestAWriteReclaimsExpiredRoom(t *testing.T) {
	const tiny = (1<<20)/(len("k00001")+len("v")+RowBytes) - 10
	big := bytes.Repeat([]byte("x"), MaxValue)
	putBig := Op{Kind: OpPut, Key: "new", Value: big}
	for name, c := range map[string]struct {
		expired string // which of the tiny values filling the namespace have expired
		ops     []Op
		want    error // of the last operation
		left    int   // rows of the namespace after
	}{
		"many tiny values expired":     {"true", []Op{putBig}, nil, tiny - 1000 + 1},
		"none expired":                 {"false", []Op{putBig}, ErrQuotaExceeded, tiny},
		"too few expired":              {"key <= 'k00010'", []Op{putBig}, ErrQuotaExceeded, tiny - 10},
		"the keys of the batch itself": {"key <= 'k00800'", append(getOps(1, 90), putBig), nil, tiny - 800 + 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newKV(t)
			w.setLimit(t, 1)
			for _, ns := range []string{"a", "b"} {
				w.fill(t, ns, tiny, "v")
				if _, err := w.st.DB.ExecContext(context.Background(), `UPDATE addon_kv SET expires_at = $2 WHERE addon_id = $1 AND `+c.expired,
					ns, w.clock.Unix()); err != nil {
					t.Fatal(err)
				}
			}
			results, err := w.Apply(context.Background(), "a", c.ops)
			if err != nil || !errors.Is(results[len(results)-1].Err, c.want) {
				t.Fatalf("the write: %v %v, want %v", results[len(results)-1].Err, err, c.want)
			}
			for ns, want := range map[string]int{"a": c.left, "b": tiny} {
				var rows int
				if err := w.st.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM addon_kv WHERE addon_id = $1`, ns).Scan(&rows); err != nil || rows != want {
					t.Errorf("%s keeps %d rows, want %d: %v", ns, rows, want, err)
				}
			}
		})
	}
}

// getOps reads the keys fill wrote, from the number from to the number to.
func getOps(from, to int) []Op {
	var ops []Op
	for n := from; n <= to; n++ {
		ops = append(ops, Op{Kind: OpGet, Key: fmt.Sprintf("k%05d", n)})
	}
	return ops
}

// A batch that only reads and deletes gives room back and reads no quota: a setting the
// panel cannot read stops the writes that take room and nothing else.
func TestDeleteNeedsNoQuota(t *testing.T) {
	w := newKV(t)
	w.put(t, "a", "k1", "v")
	w.put(t, "a", "k2", "v")
	if err := settings.Set(context.Background(), w.set, LimitKey, "lots"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpPut, Key: "k3", Value: []byte("v")}); err == nil || errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("a put under a setting the panel cannot read: %v", err)
	}
	if _, err := w.do(t, "a", Op{Kind: OpDelete, Key: "k1", IfMatch: version(1)}); err != nil {
		t.Fatalf("a delete: %v", err)
	}
	results, err := w.Apply(context.Background(), "a", []Op{{Kind: OpGet, Key: "k2"}, {Kind: OpDelete, Key: "k2"}, {Kind: OpGet, Key: "k2"}})
	if err != nil || results[0].Err != nil || results[1].Err != nil || !errors.Is(results[2].Err, ErrNotFound) {
		t.Fatalf("a batch of reads and deletes: %+v %v", results, err)
	}
}

// Writers that race for the last room of a namespace: exactly one gets it.
func TestQuotaRace(t *testing.T) {
	w := newKV(t)
	w.setLimit(t, 1)
	full := string(bytes.Repeat([]byte("x"), MaxValue))
	for n := range 15 {
		w.put(t, "a", fmt.Sprintf("fill/%03d", n), full)
	}
	// 15 values of 64 KiB under keys of 8 leave 64216 bytes: room for one value of 40000, not two.
	const writers = 8
	value := bytes.Repeat([]byte("y"), 40000)
	errs := make([]error, writers)
	w.race(t, writers, func(i int) {
		_, errs[i] = w.Do(context.Background(), "a", Op{Kind: OpPut, Key: fmt.Sprintf("race/%d", i), Value: value})
	})
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrQuotaExceeded):
			t.Errorf("a writer failed: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d writers got the last room", won)
	}
}

// Counters that race over a key no row holds yet: every incr counts, and each gets a version
// of its own.
func TestIncrRace(t *testing.T) {
	w := newKV(t)
	const writers = 16
	versions := make([]int64, writers)
	w.race(t, writers, func(i int) {
		e, err := w.Do(context.Background(), "a", Op{Kind: OpIncr, Key: "n", By: 1})
		if err != nil {
			t.Errorf("incr %d: %v", i, err)
		}
		versions[i] = e.Version
	})
	if e, err := w.do(t, "a", Op{Kind: OpGet, Key: "n"}); err != nil || string(e.Value) != fmt.Sprint(writers) || e.Version != writers {
		t.Fatalf("the count: %+v %v", e, err)
	}
	slices.Sort(versions)
	for i, v := range versions {
		if v != int64(i+1) {
			t.Fatalf("versions %v", versions)
		}
	}
}

// Writers of different namespaces, and deletes in one of them, do not fail against each
// other's reads of the quota: under a quota and over namespaces of thousands of rows none of
// them retries a conflict.
func TestWritesDoNotConflict(t *testing.T) {
	w := newKV(t)
	ctx := context.Background()
	w.setLimit(t, DefaultMiB)
	for ns := range 4 {
		w.fill(t, fmt.Sprintf("ns%d", ns), 2000, "v")
	}
	before := w.st.Conflicts()
	var wg sync.WaitGroup
	for ns := range 4 {
		wg.Go(func() {
			for i := range 25 {
				if _, err := w.Do(ctx, fmt.Sprintf("ns%d", ns), Op{Kind: OpPut, Key: fmt.Sprintf("p%02d", i), Value: []byte("x")}); err != nil {
					t.Errorf("a put in ns%d: %v", ns, err)
				}
			}
		})
	}
	for g := range 8 {
		wg.Go(func() {
			for i := range 10 {
				if _, err := w.Do(ctx, "ns0", Op{Kind: OpDelete, Key: fmt.Sprintf("k%05d", g*10+i+1)}); err != nil {
					t.Errorf("a delete: %v", err)
				}
			}
		})
	}
	wg.Wait()
	if n := w.st.Conflicts() - before; n != 0 {
		t.Fatalf("%d conflicts retried", n)
	}
}

// incr counts from 0 where no live value is, adds to a count, keeps the end of the value it
// adds to unless it gets a TTL of its own, and refuses a value that is no count.
func TestIncr(t *testing.T) {
	w := newKV(t)
	incr := func(key string, by, ttl int64) (Entry, error) {
		t.Helper()
		return w.do(t, "a", Op{Kind: OpIncr, Key: key, By: by, TTL: ttl})
	}
	if e, err := incr("invites:1042", 1, 0); err != nil || string(e.Value) != "1" || e.Version != 1 || e.ExpiresAt != 0 {
		t.Fatalf("from zero: %+v %v", e, err)
	}
	if e, err := incr("invites:1042", 2, 0); err != nil || string(e.Value) != "3" || e.Version != 2 {
		t.Fatalf("added: %+v %v", e, err)
	}
	if e, err := incr("invites:1042", -5, 0); err != nil || string(e.Value) != "-2" {
		t.Fatalf("taken away: %+v %v", e, err)
	}
	if e, err := w.do(t, "a", Op{Kind: OpGet, Key: "invites:1042"}); err != nil || string(e.Value) != "-2" || e.Version != 3 {
		t.Fatalf("read back: %+v %v", e, err)
	}

	end := w.clock.Unix() + 60
	if e, err := incr("rate:1", 1, 60); err != nil || e.ExpiresAt != end {
		t.Fatalf("with a ttl: %+v %v", e, err)
	}
	*w.clock = w.clock.Add(10 * time.Second)
	if e, err := incr("rate:1", 1, 0); err != nil || string(e.Value) != "2" || e.ExpiresAt != end {
		t.Fatalf("without a ttl the end stays: %+v %v", e, err)
	}
	*w.clock = w.clock.Add(60 * time.Second)
	if e, err := incr("rate:1", 1, 0); err != nil || string(e.Value) != "1" || e.Version != 3 || e.ExpiresAt != 0 {
		t.Fatalf("past the end it counts from zero: %+v %v", e, err)
	}

	w.put(t, "a", "text", `{"state":"paid"}`)
	if _, err := incr("text", 1, 0); !errors.Is(err, ErrNotInteger) {
		t.Fatalf("a value that is no count: %v", err)
	}
	w.put(t, "a", "top", fmt.Sprint(int64(math.MaxInt64)))
	if _, err := incr("top", 1, 0); !errors.Is(err, ErrOverflow) {
		t.Fatalf("past int64: %v", err)
	}
	w.put(t, "a", "bottom", fmt.Sprint(int64(math.MinInt64)))
	if _, err := incr("bottom", -1, 0); !errors.Is(err, ErrOverflow) {
		t.Fatalf("below int64: %v", err)
	}
	if e, err := incr("top", 0, 0); err != nil || string(e.Value) != fmt.Sprint(int64(math.MaxInt64)) {
		t.Fatalf("by 0 at the top: %+v %v", e, err)
	}
}

// A batch runs in order: a later operation sees what an earlier one did, the refusal of one
// leaves the others be, and what the batch leaves is what the table keeps.
func TestBatchRunsInOrder(t *testing.T) {
	w := newKV(t)
	w.put(t, "a", "old", "1")
	results, err := w.Apply(context.Background(), "a", []Op{
		{Kind: OpPut, Key: "lock", Value: []byte("me"), IfAbsent: true},
		{Kind: OpPut, Key: "lock", Value: []byte("you"), IfAbsent: true},
		{Kind: OpGet, Key: "lock"},
		{Kind: OpPut, Key: "big", Value: bytes.Repeat([]byte("x"), MaxValue+1)},
		{Kind: OpDelete, Key: "old", IfMatch: version(1)},
		{Kind: OpGet, Key: "old"},
		{Kind: OpPut, Key: "old", Value: []byte("again")},
		{Kind: OpIncr, Key: "n", By: 2},
		{Kind: OpIncr, Key: "n", By: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		err     error
		value   string
		version int64
	}{
		{nil, "me", 1}, {ErrVersionMismatch, "", 0}, {nil, "me", 1}, {ErrTooLarge, "", 0},
		{nil, "", 0}, {ErrNotFound, "", 0}, {nil, "again", 1}, {nil, "2", 1}, {nil, "5", 2},
	}
	for i, r := range results {
		if !errors.Is(r.Err, want[i].err) || string(r.Entry.Value) != want[i].value || r.Entry.Version != want[i].version {
			t.Errorf("op %d: %+v %v, want %+v", i, r.Entry, r.Err, want[i])
		}
	}
	reads, err := w.Apply(context.Background(), "a", []Op{{Kind: OpGet, Key: "lock"}, {Kind: OpGet, Key: "old"}, {Kind: OpGet, Key: "n"},
		{Kind: OpGet, Key: "big"}, {Kind: OpGet, Key: "lock"}})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, r := range reads {
		got = append(got, fmt.Sprintf("%s/%d/%v", r.Entry.Value, r.Entry.Version, r.Err))
	}
	if strings.Join(got, " ") != "me/1/<nil> again/1/<nil> 5/2/<nil> /0/no such key me/1/<nil>" {
		t.Errorf("the table after the batch: %v", got)
	}
}

// Pages go by key past the cursor under the prefix, at most limit keys and about a MiB of
// values; the last page says there is no next.
func TestListPages(t *testing.T) {
	w := newKV(t)
	ctx := context.Background()
	for _, k := range []string{"user/1", "user/2", "user/3", "order:1"} {
		w.put(t, "a", k, "v-"+k)
	}
	page, next, err := w.List(ctx, "a", "user/", "", 2)
	if err != nil || len(page) != 2 || page[0].Key != "user/1" || string(page[1].Value) != "v-user/2" || next != "user/2" {
		t.Fatalf("first page: %+v %q %v", page, next, err)
	}
	page, next, err = w.List(ctx, "a", "user/", next, 2)
	if err != nil || len(page) != 1 || page[0].Key != "user/3" || next != "" {
		t.Fatalf("last page: %+v %q %v", page, next, err)
	}
	if page, next, err := w.List(ctx, "a", "user/", "", 3); err != nil || len(page) != 3 || next != "" {
		t.Fatalf("a page of exactly what there is: %+v %q %v", page, next, err)
	}
	keys, next, err := w.Keys(ctx, "a", "", "", 3)
	if err != nil || len(keys) != 3 || keys[0].Key != "order:1" || keys[0].Value != nil || next != "user/2" {
		t.Fatalf("keys without values: %+v %q %v", keys, next, err)
	}

	// 20 values of 64 KiB are 1.25 MiB: the first page stops at a MiB, the second has the rest.
	value := string(bytes.Repeat([]byte("v"), MaxValue))
	for i := range 20 {
		w.put(t, "big", fmt.Sprintf("k%02d", i), value)
	}
	first, next, err := w.List(ctx, "big", "", "", MaxList)
	if err != nil || len(first) != AnswerBytes/MaxValue || next != first[len(first)-1].Key {
		t.Fatalf("the first page: %d values, next %q, %v", len(first), next, err)
	}
	rest, next, err := w.List(ctx, "big", "", next, MaxList)
	if err != nil || len(rest) != 20-len(first) || rest[0].Key != fmt.Sprintf("k%02d", len(first)) || next != "" {
		t.Fatalf("the second page: %d values, next %q, %v", len(rest), next, err)
	}
}

// A namespace is the caller's own: what another one holds under the same key is neither read,
// nor listed, nor changed, nor deleted.
func TestNamespacesAreApart(t *testing.T) {
	w := newKV(t)
	ctx := context.Background()
	w.put(t, "inst2", "secret", "theirs")
	if _, err := w.do(t, "inst1", Op{Kind: OpGet, Key: "secret"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read across: %v", err)
	}
	if page, _, err := w.List(ctx, "inst1", "", "", 10); err != nil || len(page) != 0 {
		t.Fatalf("listed across: %+v %v", page, err)
	}
	if _, err := w.do(t, "inst1", Op{Kind: OpPut, Key: "secret", Value: []byte("x"), IfMatch: version(1)}); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("a CAS over the other's version: %v", err)
	}
	if _, err := w.do(t, "inst1", Op{Kind: OpDelete, Key: "secret"}); err != nil {
		t.Fatal(err)
	}
	if e := w.put(t, "inst1", "secret", "mine"); e.Version != 1 {
		t.Fatalf("its own key starts anew: %+v", e)
	}
	if e, err := w.do(t, "inst2", Op{Kind: OpGet, Key: "secret"}); err != nil || string(e.Value) != "theirs" || e.Version != 1 {
		t.Fatalf("the other's value after all that: %+v %v", e, err)
	}
}

// Writers that race for one mark: exactly one gets it.
func TestIfAbsentRace(t *testing.T) {
	w := newKV(t)
	const writers = 8
	errs := make([]error, writers)
	w.race(t, writers, func(i int) {
		_, errs[i] = w.Do(context.Background(), "a", Op{Kind: OpPut, Key: "once", Value: []byte(fmt.Sprint(i)), IfAbsent: true})
	})
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrVersionMismatch):
			t.Errorf("a writer failed: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d writers got the mark", won)
	}
}

func TestIfMatchHeader(t *testing.T) {
	for _, c := range []struct {
		header string
		want   int64
	}{{`"4"`, 4}, {`4`, 4}, {` "12" `, 12}} {
		if got, err := IfMatch(c.header); err != nil || got == nil || *got != c.want {
			t.Errorf("%q: %v %v", c.header, got, err)
		}
	}
	if got, err := IfMatch(""); err != nil || got != nil {
		t.Errorf("no header: %v %v", got, err)
	}
	for _, header := range []string{`W/"4"`, "abc", `"4", "5"`, "*"} {
		if _, err := IfMatch(header); !errors.Is(err, ErrBadIfMatch) {
			t.Errorf("%q: %v", header, err)
		}
	}
	if ETag(4) != `"4"` {
		t.Errorf("ETag: %s", ETag(4))
	}
}
