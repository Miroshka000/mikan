package egresspolicy

import (
	"errors"
	"time"

	"mikan/internal/egress/proxy"
)

// proxyGrace is how long the proxy may be out of order before the log says so: it starts beside the
// panel, and takes a new policy a moment after it is written.
const proxyGrace = 30 * time.Second

// aboutProxy is what a fault of the proxy is about.
const aboutProxy = "the proxy"

// errOldPolicy: the proxy still lets out what an earlier policy did.
var errOldPolicy = errors.New("the proxy does not take the policy the panel has written")

// proxyWatch looks how the egress proxy does by the status it writes beside its spool.
type proxyWatch struct {
	spool string
	want  int64     // the seq the proxy has yet to reach
	since time.Time // when it was first seen out of order; the zero Time: it is not
}

// look is what is wrong with the proxy for longer than proxyGrace; seq is the policy the panel wrote last.
func (w *proxyWatch) look(seq int64, now time.Time) error {
	if w.spool == "" {
		return nil
	}
	status, err := proxy.ReadStatus(w.spool)
	if err == nil {
		err = status.Check(now)
	}
	switch {
	case err != nil:
	case status.Seq < w.want:
		err = errOldPolicy
	default:
		w.want, w.since = seq, time.Time{}
		return nil
	}
	if w.since.IsZero() {
		w.since = now
	}
	if now.Sub(w.since) < proxyGrace {
		return nil
	}
	return err
}
