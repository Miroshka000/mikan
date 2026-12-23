package main

import "sync/atomic"

// work counts what is under way, for a stop to wait for.
type work struct{ n atomic.Int64 }

// begin is the start of a piece of work; what it gives is its end.
func (w *work) begin() (end func()) {
	w.n.Add(1)
	return func() { w.n.Add(-1) }
}

func (w *work) run(f func()) {
	end := w.begin()
	go func() {
		defer end()
		f()
	}()
}

func (w *work) none() bool { return w.n.Load() == 0 }
