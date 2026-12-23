package uibundle

import (
	"bytes"
	"errors"
	"fmt"
	"io"
)

// body is the upload as Read takes it: counted against BodyMax, a byte past it failing the
// read with ErrTooLarge. It keeps that error, and any error of the reader under it, so Read
// tells a body it could not read from a fault of the archive, whatever the gzip and tar
// readers make of the error on its way up.
type body struct {
	r   io.Reader
	n   int64
	err error // ErrTooLarge or the reader's own error; never io.EOF
}

func (b *body) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	if room := BodyMax + 1 - b.n; int64(len(p)) > room {
		p = p[:room]
	}
	n, err := b.r.Read(p)
	b.n += int64(n)
	switch {
	case b.n > BodyMax:
		b.err = ErrTooLarge
		return n, b.err
	case err != nil && !errors.Is(err, io.EOF):
		b.err = err
	}
	return n, err
}

// failure is what stopped the body: ErrTooLarge, or the reader's error.
func (b *body) failure() error {
	if errors.Is(b.err, ErrTooLarge) {
		return ErrTooLarge
	}
	return fmt.Errorf("uibundle: read the body: %w", b.err)
}

// errStreamMax stops a tar stream past StreamMax.
var errStreamMax = errors.New("uibundle: the tar stream is over StreamMax")

// stream is the tar stream, after gunzip when the body is a gzip, as the tar reader takes
// it: counted against StreamMax, with the count of the zero bytes that end what was read
// so far, by which Read tells the archive's end-of-archive blocks from a stream that merely
// stops, and the header blocks of the entry archive/tar reads now. archive/tar reads it
// exactly as far as it needs, so n is where the reader is.
type stream struct {
	r       io.Reader
	n       int64
	zeros   int64
	over    bool
	headers headerScan
}

func (s *stream) Read(p []byte) (int, error) {
	if s.over {
		return 0, errStreamMax
	}
	if room := StreamMax + 1 - s.n; int64(len(p)) > room {
		p = p[:room]
	}
	n, err := s.r.Read(p)
	s.headers.feed(s.n, p[:n])
	s.n += int64(n)
	if rest := bytes.TrimRight(p[:n], "\x00"); len(rest) > 0 {
		s.zeros = int64(n - len(rest))
	} else {
		s.zeros += int64(n)
	}
	if s.n > StreamMax {
		s.over = true
		return n, errStreamMax
	}
	return n, err
}
