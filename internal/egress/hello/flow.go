package hello

import (
	"bufio"
	"errors"
)

// flow is one direction of a tunnel. While the handshake is watched, step takes a look at what
// comes next and lets it pass, holds it or refuses it; then the bytes go as they come.
type flow struct {
	src  *bufio.Reader
	step func() error
	// held was held back until it was judged, and goes first.
	held []byte
	// passing is what is left of a record that may go as it comes.
	passing int
	// open is set when nothing is left to judge.
	open    bool
	refused error
}

func (f *flow) Read(b []byte) (int, error) {
	for f.refused == nil {
		switch {
		case len(f.held) > 0:
			n := copy(b, f.held)
			if f.held = f.held[n:]; len(f.held) == 0 {
				f.held = nil // the tunnel may live for long
			}
			return n, nil
		case f.open:
			return f.src.Read(b)
		case f.passing > 0:
			n, err := f.src.Read(b[:min(len(b), f.passing)])
			if f.passing -= n; n > 0 {
				return n, nil // an error that came with bytes comes again without them
			}
			return 0, midway(err)
		}
		if err := f.step(); err != nil {
			var refusal *Refusal
			if errors.As(err, &refusal) {
				f.refused = refusal
			}
			return 0, err
		}
	}
	return 0, f.refused
}
