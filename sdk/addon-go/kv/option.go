package kv

import (
	"errors"
	"net/http"
	"strconv"
	"time"
)

// Option is a condition of a write or the time its value lives.
type Option func(*write)

type write struct {
	ttl     int64 // seconds, 0 without one
	absent  bool
	version *int64
	fault   error
}

// TTL has the value go after d, which is counted in whole seconds, rounded up, and is up to 366
// days. Without it the value stays until it is deleted.
func TTL(d time.Duration) Option {
	return func(w *write) {
		if d <= 0 {
			w.fault = errors.New("a value lives for a second at least")
			return
		}
		w.ttl = int64((d + time.Second - 1) / time.Second)
	}
}

// IfAbsent writes only when the key has no value.
func IfAbsent() Option { return func(w *write) { w.absent = true } }

// IfVersion writes, or deletes, only over the version Get gave.
func IfVersion(version int64) Option { return func(w *write) { w.version = &version } }

func writeOf(opts []Option) (write, error) {
	var w write
	for _, o := range opts {
		o(&w)
	}
	if w.fault == nil && w.absent && w.version != nil {
		w.fault = errors.New("IfAbsent and IfVersion exclude each other")
	}
	return w, w.fault
}

func deletionOf(opts []Option) (write, error) {
	w, err := writeOf(opts)
	if err == nil && (w.absent || w.ttl > 0) {
		err = errors.New("a deletion takes IfVersion alone")
	}
	return w, err
}

func (w write) header() http.Header {
	if w.version == nil {
		return nil
	}
	return http.Header{"If-Match": {strconv.FormatInt(*w.version, 10)}}
}
