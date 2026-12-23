// Package addonkv is the addon's own key-value store (spec §9.2): addons run without volumes,
// so what they keep lives in the panel's database and its backups. One table, addon_kv, holds
// a namespace per addon of protocol 2 (its id) and per installation of v3 (its iid); the
// caller takes the namespace from the addon's credential, never from the request.
//
// Values are opaque bytes. Every write gets a new version, which is the ETag a write may be
// conditioned on (If-Match) for a compare-and-set; if_absent makes a lock or a dedupe mark (an
// event handled once); a value may expire. A version goes on while the key's row is there,
// an expired value's too, but a key deleted, or pruned once expired, starts again at 1: an
// ETag holds only while its key lives. A namespace holds at most addons.kv_limit_mib, with what
// has expired and is not deleted yet: the panel's housekeeping deletes it (v3store.Sweep), and a
// write short of room its own namespace's before that.
package addonkv

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
)

const (
	// MaxValue bounds one value.
	MaxValue = 64 << 10
	// MaxTTL bounds how long a value lives, in seconds: 366 days.
	MaxTTL = 366 * 24 * 60 * 60
	// MaxBatch bounds the operations of one batch.
	MaxBatch = 100
	// MaxList bounds the keys of one page of a list.
	MaxList = 1000
	// AnswerBytes bounds the values of one answer past its first value: a page of the list,
	// the gets of a batch. A thousand values of 64 KiB would be 64 MiB in the panel's memory
	// and in one answer.
	AnswerBytes = 1 << 20
	// RowBytes is what a key takes of the quota besides its bytes and its value's: PostgreSQL
	// keeps a row and an entry of the primary key for it, about 80 bytes past the key and the
	// value (PostgreSQL 18). Uncounted, they would let a namespace of tiny values take many
	// times the MiB of its quota, and a write that counts the quota scan as many more rows.
	RowBytes = 80
	// reclaimBatch is how many expired values one statement of a write short of room deletes.
	reclaimBatch = 1000
	// reclaimRounds bounds those statements: together they find room for MaxBatch values of
	// MaxValue among expired values of a byte. More has expired only where the quota was lowered
	// below what the namespace holds: the rest waits for the sweep, not for one long transaction.
	reclaimRounds = 100
)

// keyChars: printable and path-like, so keys list and read well.
var keyChars = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,256}$`)

// ValidKey: k is 1 to 256 of A-Z a-z 0-9 . _ : / -, and neither "." nor "..": a path of the
// key would be cleaned of those, so a request could not name them.
func ValidKey(k string) bool { return keyChars.MatchString(k) && k != "." && k != ".." }

// ValidPrefix: k is a prefix or a cursor of a list, which a key may start with or be: the
// characters of a key, any of them.
func ValidPrefix(k string) bool { return keyChars.MatchString(k) }

// What a request may get wrong: it is refused as a whole, before anything is read.
var (
	ErrBadKey     = errors.New("a key is 1 to 256 of A-Z a-z 0-9 . _ : / -, and . and .. are no keys")
	ErrBadTTL     = errors.New("ttl is 1 to 31622400 seconds")
	ErrBadIfMatch = errors.New("If-Match is a version")
	ErrBadBatch   = errors.New("a batch is 1 to 100 operations")
	ErrBadLimit   = errors.New("a page is 1 to 1000 keys")
)

// The refusals of one operation, which leave the other operations of its batch be.
var (
	ErrNotFound        = errors.New("no such key")
	ErrVersionMismatch = errors.New("the value is not what the condition expects")
	ErrTooLarge        = errors.New("a value is at most 64 KiB")
	ErrQuotaExceeded   = errors.New("the addon's store is full")
	ErrNotInteger      = errors.New("the value is no integer to add to")
	ErrOverflow        = errors.New("the sum does not fit in 64 bits")
)

// Entry is a value under its key: ExpiresAt is unix seconds, 0 while it is kept until deleted.
type Entry struct {
	Key       string
	Value     []byte
	Version   int64
	ExpiresAt int64
}

// Store is the namespaces of addon_kv, bounded by the admin's setting in set.
type Store struct {
	st  *store.Store
	set *settings.Settings
	now func() time.Time
}

func New(st *store.Store, set *settings.Settings, now func() time.Time) *Store {
	return &Store{st: st, set: set, now: now}
}

// Do runs one operation: a batch of one, whose refusal is the error.
func (s *Store) Do(ctx context.Context, ns string, op Op) (Entry, error) {
	results, err := s.Apply(ctx, ns, []Op{op})
	if err != nil {
		return Entry{}, err
	}
	return results[0].Entry, results[0].Err
}

// ETag is the entity tag of a version: the version in quotes.
func ETag(version int64) string { return `"` + strconv.FormatInt(version, 10) + `"` }

// IfMatch is the version an If-Match header names, quoted or not; nil without the header.
func IfMatch(header string) (*int64, error) {
	h := strings.TrimSpace(header)
	if h == "" {
		return nil, nil
	}
	v, err := strconv.ParseInt(strings.Trim(h, `"`), 10, 64)
	if err != nil {
		return nil, ErrBadIfMatch
	}
	return &v, nil
}

// ParseInt reads the count incr keeps: a decimal integer.
func ParseInt(value []byte) (int64, error) {
	return strconv.ParseInt(string(bytes.TrimSpace(value)), 10, 64)
}
