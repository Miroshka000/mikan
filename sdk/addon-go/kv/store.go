package kv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/layer"
)

var (
	// ErrNotFound: the key has no value, or its time is over.
	ErrNotFound = errors.New("the key has no value")
	// ErrConflict: IfAbsent found a value, or IfVersion another version.
	ErrConflict = errors.New("the key has another value than the write expects")
)

var (
	opGet    = layer.Operation("get-addon-kv")
	opPut    = layer.Operation("put-addon-kv")
	opDelete = layer.Operation("delete-addon-kv")
	opList   = layer.Operation("list-addon-kv")
	opIncr   = layer.Operation("incr-addon-kv")
	opBatch  = layer.Operation("batch-addon-kv")
)

// pageKeys is how many keys one page of All asks for.
const pageKeys = 1000

// Entry is a value with its version, which grows with each write of the key.
type Entry struct {
	Key     string
	Value   []byte
	Version int64
	// ExpiresAt is when the value goes, zero for one that stays. Only All gives it.
	ExpiresAt time.Time
}

// Store is the store of the installation. It is safe for concurrent use.
type Store struct{ client *api.Client }

// New is the store c reaches; the SDK makes the one an addon uses.
func New(c *api.Client) Store { return Store{client: c} }

// Get reads the value of key byte for byte; ErrNotFound without one.
func (s Store) Get(ctx context.Context, key string) (Entry, error) {
	var raw api.Raw
	if err := s.client.Do(ctx, opGet, api.Request{Path: []string{key}}, &raw); err != nil {
		return Entry{}, reasonOf(err)
	}
	version, err := strconv.ParseInt(strings.Trim(raw.Header.Get("ETag"), `"`), 10, 64)
	if err != nil {
		return Entry{}, errors.New("the panel's answer has no version of the value")
	}
	return Entry{Key: key, Value: raw.Body, Version: version}, nil
}

// Put writes the value of key; ErrConflict when it does not meet a condition of opts.
func (s Store) Put(ctx context.Context, key string, value []byte, opts ...Option) error {
	w, err := writeOf(opts)
	if err != nil {
		return err
	}
	if value == nil {
		value = []byte{}
	}
	query := url.Values{}
	if w.ttl > 0 {
		query.Set("ttl", strconv.FormatInt(w.ttl, 10))
	}
	if w.absent {
		query.Set("if_absent", "1")
	}
	return reasonOf(s.client.Do(ctx, opPut, api.Request{Path: []string{key}, Query: query, Header: w.header(), Body: value}, nil))
}

// Delete removes key; a key without a value is no error. Of the options it takes IfVersion.
func (s Store) Delete(ctx context.Context, key string, opts ...Option) error {
	w, err := deletionOf(opts)
	if err != nil {
		return err
	}
	return reasonOf(s.client.Do(ctx, opDelete, api.Request{Path: []string{key}, Header: w.header()}, nil))
}

// Incr adds by, which may be negative, to the whole number under key and gives the sum; a key
// without a value counts from 0. Of the options it takes TTL: without it the time of the value
// stays as it was. After a break nobody knows whether the panel has counted, so it is not repeated.
func (s Store) Incr(ctx context.Context, key string, by int64, opts ...Option) (int64, error) {
	w, err := writeOf(opts)
	if err != nil {
		return 0, err
	}
	if w.absent || w.version != nil {
		return 0, errors.New("a counter takes no condition")
	}
	var sum struct {
		Value int64 `json:"value"`
	}
	body := struct {
		Key string `json:"key"`
		By  int64  `json:"by"`
		TTL int64  `json:"ttl,omitempty"`
	}{key, by, w.ttl}
	if err := s.client.Do(ctx, opIncr, api.Request{Body: body}, &sum); err != nil {
		return 0, reasonOf(err)
	}
	return sum.Value, nil
}

// All goes over the keys that start with prefix, in their order, a page at a time. A value that is
// JSON comes without the spaces between its parts; Get gives the bytes as they were written. An
// error ends it.
func (s Store) All(ctx context.Context, prefix string) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		query := url.Values{"prefix": {prefix}, "limit": {strconv.Itoa(pageKeys)}}
		for {
			var page struct {
				Items []struct {
					wireValue
					Key       string    `json:"key"`
					Version   int64     `json:"version"`
					ExpiresAt time.Time `json:"expires_at"`
				} `json:"items"`
				NextCursor string `json:"next_cursor"`
			}
			if err := s.client.Do(ctx, opList, api.Request{Query: query}, &page); err != nil {
				yield(Entry{}, reasonOf(err))
				return
			}
			for _, it := range page.Items {
				if !yield(Entry{Key: it.Key, Value: it.bytes(), Version: it.Version, ExpiresAt: it.ExpiresAt}, nil) {
					return
				}
			}
			if page.NextCursor == "" {
				return
			}
			query.Set("cursor", page.NextCursor)
		}
	}
}

// wireValue is a value in a JSON answer: as it is when it is JSON itself, or else in base64.
type wireValue struct {
	Value  json.RawMessage `json:"value"`
	Base64 []byte          `json:"value_base64"`
}

func (v wireValue) bytes() []byte {
	if v.Value != nil {
		return v.Value
	}
	return v.Base64
}

// reasonOf is err of the client by what it means for a key. A conflict leaves the panel's refusal
// out of the chain: an event whose handler met one is worth another try, a refusal is not.
func reasonOf(err error) error {
	var refused *api.Error
	switch {
	case !errors.As(err, &refused):
		return err
	case refused.Code == string(addonauth.CodeKVVersionMismatch):
		return ErrConflict
	case refused.Status == http.StatusNotFound:
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return err
}
