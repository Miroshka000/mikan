package panelapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"mikan/internal/panel/addons/addonkv"
)

// The addon's own store (permission kv): addonkv over the addon's id. Values are opaque
// bytes; every write gets a new version, which is the ETag a write may be conditioned on
// (If-Match) and makes a compare-and-set; if_absent makes a lock or a dedupe mark (an event
// handled once). The answers are protocol 2's, which v3's /api/v1/addon/kv answers otherwise.

func (s *Server) handleKV() {
	s.Handle(http.MethodGet, "/kv", "kv", s.kvList)
	s.Handle(http.MethodGet, "/kv/{key...}", "kv", s.kvGet)
	s.Handle(http.MethodPut, "/kv/{key...}", "kv", s.kvPut)
	s.Handle(http.MethodDelete, "/kv/{key...}", "kv", s.kvDelete)
}

// ifMatch is the version an If-Match header names, nil without one; false: the request is
// answered.
func ifMatch(w http.ResponseWriter, r *http.Request) (*int64, bool) {
	want, err := addonkv.IfMatch(r.Header.Get("If-Match"))
	if err != nil {
		Fail(w, http.StatusBadRequest, "bad_request", err.Error())
		return nil, false
	}
	return want, true
}

func (s *Server) key(w http.ResponseWriter, r *http.Request) (string, bool) {
	k := r.PathValue("key")
	if !addonkv.ValidKey(k) {
		Fail(w, http.StatusBadRequest, "bad_request", addonkv.ErrBadKey.Error())
		return "", false
	}
	return k, true
}

func (s *Server) kvGet(w http.ResponseWriter, r *http.Request) {
	c, _ := CallerOf(r.Context())
	k, ok := s.key(w, r)
	if !ok {
		return
	}
	e, err := s.kv.Do(r.Context(), c.ID, addonkv.Op{Kind: addonkv.OpGet, Key: k})
	if errors.Is(err, addonkv.ErrNotFound) {
		Fail(w, http.StatusNotFound, "not_found", "no such key")
		return
	}
	if err != nil {
		s.internal(w, "kv get", err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("ETag", addonkv.ETag(e.Version))
	if e.ExpiresAt != 0 {
		w.Header().Set("X-Expires-At", strconv.FormatInt(e.ExpiresAt, 10))
	}
	_, _ = w.Write(e.Value)
}

// kvPut writes a value: ?ttl= seconds makes it expire, ?if_absent=1 writes only where no
// live value is, If-Match only over that version.
func (s *Server) kvPut(w http.ResponseWriter, r *http.Request) {
	c, _ := CallerOf(r.Context())
	k, ok := s.key(w, r)
	if !ok {
		return
	}
	value, err := io.ReadAll(io.LimitReader(r.Body, addonkv.MaxValue+1))
	if err != nil {
		Fail(w, http.StatusBadRequest, "bad_request", "the body could not be read")
		return
	}
	if len(value) > addonkv.MaxValue {
		Fail(w, http.StatusRequestEntityTooLarge, "too_large", addonkv.ErrTooLarge.Error())
		return
	}
	op := addonkv.Op{Kind: addonkv.OpPut, Key: k, Value: value}
	q := r.URL.Query()
	if t := q.Get("ttl"); t != "" {
		ttl, err := strconv.ParseInt(t, 10, 64)
		if err != nil || ttl < 1 || ttl > addonkv.MaxTTL {
			Fail(w, http.StatusBadRequest, "bad_request", addonkv.ErrBadTTL.Error())
			return
		}
		op.TTL = ttl
	}
	op.IfAbsent = q.Get("if_absent") == "1" || q.Get("if_absent") == "true"
	if op.IfMatch, ok = ifMatch(w, r); !ok {
		return
	}
	e, err := s.kv.Do(r.Context(), c.ID, op)
	switch {
	case errors.Is(err, addonkv.ErrVersionMismatch):
		Fail(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, addonkv.ErrQuotaExceeded):
		Fail(w, http.StatusInsufficientStorage, "quota_exceeded", err.Error())
	case err != nil:
		s.internal(w, "kv put", err)
	default:
		w.Header().Set("ETag", addonkv.ETag(e.Version))
		Write(w, http.StatusOK, map[string]int64{"version": e.Version})
	}
}

// kvDelete removes a value; with If-Match only that version.
func (s *Server) kvDelete(w http.ResponseWriter, r *http.Request) {
	c, _ := CallerOf(r.Context())
	k, ok := s.key(w, r)
	if !ok {
		return
	}
	want, ok := ifMatch(w, r)
	if !ok {
		return
	}
	_, err := s.kv.Do(r.Context(), c.ID, addonkv.Op{Kind: addonkv.OpDelete, Key: k, IfMatch: want})
	switch {
	case errors.Is(err, addonkv.ErrVersionMismatch):
		Fail(w, http.StatusConflict, "conflict", err.Error())
	case err != nil:
		s.internal(w, "kv delete", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

type kvKey struct {
	Key       string `json:"key"`
	Version   int64  `json:"version"`
	ExpiresAt *int64 `json:"expires_at,omitempty"`
}

// kvList lists the live keys in order: ?prefix=, then pages by ?after= with ?limit= (100,
// at most 1000); next is the after of the page that follows, "" at the end.
func (s *Server) kvList(w http.ResponseWriter, r *http.Request) {
	c, _ := CallerOf(r.Context())
	q := r.URL.Query()
	limit, ok := intParam(q.Get("limit"), 100, 1, addonkv.MaxList)
	if !ok {
		Fail(w, http.StatusBadRequest, "bad_request", "limit is 1 to 1000")
		return
	}
	page, next, err := s.kv.Keys(r.Context(), c.ID, q.Get("prefix"), q.Get("after"), int(limit))
	if err != nil {
		s.internal(w, "kv list", err)
		return
	}
	out := struct {
		Keys []kvKey `json:"keys"`
		Next string  `json:"next"`
	}{Keys: make([]kvKey, 0, len(page)), Next: next}
	for _, e := range page {
		k := kvKey{Key: e.Key, Version: e.Version}
		if e.ExpiresAt != 0 {
			k.ExpiresAt = &e.ExpiresAt
		}
		out.Keys = append(out.Keys, k)
	}
	Write(w, http.StatusOK, out)
}

// pruneKV drops what has expired; reads already skip it.
func (s *Server) pruneKV(ctx context.Context) {
	if _, err := s.kv.Prune(ctx); err != nil && ctx.Err() == nil {
		s.d.Log.Warn("addons api: prune kv", "err", err)
	}
}

func (s *Server) internal(w http.ResponseWriter, what string, err error) {
	s.d.Log.Error("addons api: "+what, "err", err)
	Fail(w, http.StatusInternalServerError, "internal", "the panel could not do it")
}
