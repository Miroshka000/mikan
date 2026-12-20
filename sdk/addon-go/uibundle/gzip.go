package uibundle

import (
	"bufio"
	"compress/gzip"
	"errors"
	"io"
)

// gzipFlagsAt is where a gzip member's header holds its flags (RFC 1952), and
// gzipReservedFlags are the bits the RFC reserves there.
const (
	gzipFlagsAt       = 3
	gzipReservedFlags = 0xe0
)

// reasonGzipReservedFlags refuses a gzip member with a reserved flag bit, for the author.
const reasonGzipReservedFlags = "a gzip member with a reserved flag bit: compress/gzip and Python's gzip read it, gzip(1) refuses it, bsdtar takes a first member of one for no gzip and unpacks the body as it is, and ends the stream at a later one"

// gzipMembers is the tar stream of a gzip, read member by member so the header of each is
// checked before compress/gzip reads it: compress/gzip reads a member with a reserved flag
// bit, while bsdtar reads the body as no gzip at a first member of one, where a zip or
// another tar may wait, and drops the files of a later one.
type gzipMembers struct {
	raw *bufio.Reader
	z   *gzip.Reader
}

// newGzipMembers starts on the first member of raw.
func newGzipMembers(raw *bufio.Reader) (*gzipMembers, error) {
	if err := memberFlags(raw); err != nil {
		return nil, err
	}
	z, err := gzip.NewReader(raw)
	if err != nil {
		return nil, &Error{Reason: "the gzip is broken: " + err.Error()}
	}
	z.Multistream(false)
	return &gzipMembers{raw: raw, z: z}, nil
}

func (g *gzipMembers) Read(p []byte) (int, error) {
	for {
		n, err := g.z.Read(p)
		if !errors.Is(err, io.EOF) {
			return n, err
		}
		if n > 0 {
			return n, nil
		}
		if err := g.next(); err != nil {
			return 0, err
		}
	}
}

// next starts on the member after the one read to its end: io.EOF when raw holds none, as
// after the last member, and the error of compress/gzip for bytes that begin no member.
func (g *gzipMembers) next() error {
	if _, err := g.raw.Peek(1); err != nil {
		return err
	}
	if err := memberFlags(g.raw); err != nil {
		return err
	}
	if err := g.z.Reset(g.raw); err != nil {
		return err
	}
	g.z.Multistream(false)
	return nil
}

// memberFlags refuses the member raw starts with for a reserved flag bit. A header cut short
// before its flags, or a body that fails there, is compress/gzip's to refuse as it reads on.
func memberFlags(raw *bufio.Reader) error {
	head, _ := raw.Peek(gzipFlagsAt + 1)
	if len(head) > gzipFlagsAt && head[gzipFlagsAt]&gzipReservedFlags != 0 {
		return &Error{Reason: reasonGzipReservedFlags}
	}
	return nil
}
