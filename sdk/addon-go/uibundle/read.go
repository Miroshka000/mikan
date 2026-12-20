package uibundle

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
)

// gzipMagic are the first bytes of a gzip (RFC 1952), by which a tar in gzip is told.
var gzipMagic = []byte{0x1f, 0x8b}

// Bundle is a bundle that keeps every rule: the sha256 of its body as it came and its files
// in the order of the archive. A directory is no file: a path of Files names a file alone.
type Bundle struct {
	// SHA256 is sha256:<hex> of the body, the form of contributes.ui.bundle.
	SHA256 string
	Files  []File
	// Size is the contents of the files together.
	Size int64
}

// File is a file of a bundle with its contents.
type File struct {
	Path        string
	ContentType string
	// SHA256 is the hex sha256 of Data, which the panel stores the file by.
	SHA256 string
	Data   []byte
}

// Read reads a bundle from r to its end and checks every rule as it goes (§8.6): it stops at
// the first one broken, without reading on. The error is an *Error for a bundle that breaks a
// rule, ErrTooLarge for a body past BodyMax, or the error of r itself.
func Read(r io.Reader) (*Bundle, error) {
	in := &body{r: r}
	sum := sha256.New()
	// What the readers above take of the body, gzip's look-ahead included, passes the hash
	// exactly once: all of it is read to its end, whatever follows the archive.
	raw := bufio.NewReader(io.TeeReader(in, sum))
	b, err := readArchive(raw)
	if in.err != nil {
		return nil, in.failure()
	}
	if err != nil {
		return nil, err
	}
	b.SHA256 = "sha256:" + hex.EncodeToString(sum.Sum(nil))
	return b, nil
}

// readArchive reads the archive of raw and what follows it to the end of raw. A gzip reads
// raw to its end by itself: it takes every member there is, and refuses bytes after the last
// one that begin no member.
func readArchive(raw *bufio.Reader) (*Bundle, error) {
	unpacked, err := tarStream(raw)
	if err != nil {
		return nil, err
	}
	s := &stream{r: unpacked}
	w := &walker{tr: tar.NewReader(s), s: s, seen: map[string]pathKind{}}
	if err := w.walk(); err != nil {
		return nil, err
	}
	// What follows the end-of-archive blocks counts in StreamMax, as gzip may unpack a few
	// bytes into gigabytes of zeros, and must be zeros.
	if _, err := io.Copy(io.Discard, s); err != nil {
		return nil, w.broken("", err)
	}
	if err := w.checkTail(); err != nil {
		return nil, err
	}
	if !w.entry {
		return nil, &Error{Value: Entry, Reason: "no " + Entry + " in the bundle's root: every page opens it"}
	}
	return &Bundle{Files: w.files, Size: w.size}, nil
}

// tarStream is the tar stream of raw: raw itself, or what its gzip unpacks to.
func tarStream(raw *bufio.Reader) (io.Reader, error) {
	// A body shorter than the magic is no gzip; a failure to read it is the body's own.
	magic, _ := raw.Peek(len(gzipMagic))
	if !bytes.Equal(magic, gzipMagic) {
		if !formatTar {
			return nil, &Error{Reason: "a plain tar is not taken: send the tar in gzip"}
		}
		return raw, nil
	}
	if !formatTarGzip {
		return nil, &Error{Reason: "a tar in gzip is not taken: send a plain tar"}
	}
	z, err := gzip.NewReader(raw)
	if err != nil {
		return nil, &Error{Reason: "the gzip is broken: " + err.Error()}
	}
	return z, nil
}
