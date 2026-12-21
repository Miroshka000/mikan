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
			f.held = f.held[n:]
			return n, nil
		case f.open:
			return f.src.Read(b)
		case f.passing > 0:
			n, err := f.src.Read(b[:min(len(b), f.passing)])
			f.passing -= n
			return n, midway(err)
		}
		if err := f.step(); err != nil {
			if refusal := (*Refusal)(nil); errors.As(err, &refusal) {
				f.refused = err
			}
			return 0, err
		}
	}
	return 0, f.refused
}
