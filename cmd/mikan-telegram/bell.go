package main

import "sync"

// bell wakes whoever waits for its next ring.
type bell struct {
	mu   sync.Mutex
	rung chan struct{}
}

// next is closed by the next ring. Take it before looking at what the ring is about.
func (b *bell) next() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rung == nil {
		b.rung = make(chan struct{})
	}
	return b.rung
}

func (b *bell) ring() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rung != nil {
		close(b.rung)
		b.rung = nil
	}
}
