package kv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

// Op is an operation of a Batch.
type Op struct {
	wire  wireOp
	fault error
}

type wireOp struct {
	Op       string          `json:"op"`
	Key      string          `json:"key"`
	Value    json.RawMessage `json:"value,omitempty"`
	TTL      int64           `json:"ttl,omitempty"`
	IfAbsent bool            `json:"if_absent,omitempty"`
	IfMatch  *int64          `json:"if_match,omitempty"`
}

const (
	kindGet    = "get"
	kindPut    = "put"
	kindDelete = "delete"
)

// Read is Get in a batch.
func Read(key string) Op { return Op{wire: wireOp{Op: kindGet, Key: key}} }

// Write is Put in a batch, of a value that is JSON: the batch is JSON itself, and other bytes go by
// Put alone. The store keeps the value's meaning, not its spaces.
func Write(key string, value json.RawMessage, opts ...Option) Op {
	w, err := writeOf(opts)
	if err == nil && !json.Valid(value) {
		err = errors.New("a batch writes JSON alone: Put takes any bytes")
	}
	return Op{wire: wireOp{Op: kindPut, Key: key, Value: value, TTL: w.ttl, IfAbsent: w.absent, IfMatch: w.version}, fault: err}
}

// Remove is Delete in a batch.
func Remove(key string, opts ...Option) Op {
	w, err := deletionOf(opts)
	return Op{wire: wireOp{Op: kindDelete, Key: key, IfMatch: w.version}, fault: err}
}

// Result is what one operation of a batch came to: the value of a Read, the new version of a Write,
// or why it was not done, such as ErrNotFound and ErrConflict.
type Result struct {
	Entry
	Err error
}

// Batch does up to 100 operations in their order with one request, each on its own: one refused
// undoes no other. The error is of the batch as a whole, of which nothing may be known then. It is
// not repeated after a break.
//
// An answer carries about a mebibyte of values. What does not fit Batch reads by Get, but for a key
// that a later operation of the batch writes: its result is the panel's refusal kv_answer_full.
func (s Store) Batch(ctx context.Context, ops ...Op) ([]Result, error) {
	wire := make([]wireOp, len(ops))
	for i, op := range ops {
		if op.fault != nil {
			return nil, fmt.Errorf("%s %s: %w", op.wire.Op, op.wire.Key, op.fault)
		}
		wire[i] = op.wire
	}
	if len(ops) == 0 {
		return nil, nil
	}
	var answer struct {
		Results []wireResult `json:"results"`
	}
	if err := s.client.Do(ctx, opBatch, api.Request{Body: map[string]any{"ops": wire}}, &answer); err != nil {
		return nil, err
	}
	if len(answer.Results) != len(ops) {
		return nil, errors.New("the panel answered another number of operations than it got")
	}
	results := make([]Result, len(ops))
	for i, r := range answer.Results {
		key := wire[i].Key
		if r.Code == string(addonauth.CodeKVAnswerFull) && !changed(wire[i+1:], key) {
			results[i].Entry, results[i].Err = s.Get(ctx, key)
			results[i].Key = key
			continue
		}
		results[i] = Result{Entry: Entry{Key: key, Value: r.bytes(), Version: r.Version}, Err: r.err()}
	}
	return results, nil
}

// changed tells whether one of ops writes key.
func changed(ops []wireOp, key string) bool {
	return slices.ContainsFunc(ops, func(op wireOp) bool { return op.Op != kindGet && op.Key == key })
}

type wireResult struct {
	wireValue
	Status  int    `json:"status"`
	Version int64  `json:"version"`
	Code    string `json:"code"`
}

func (r wireResult) err() error {
	if r.Status >= http.StatusOK && r.Status < http.StatusMultipleChoices {
		return nil
	}
	return reasonOf(&api.Error{Op: opBatch.ID, Status: r.Status, Code: r.Code})
}
