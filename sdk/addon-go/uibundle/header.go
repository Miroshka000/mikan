package uibundle

import (
	"archive/tar"
	"bytes"
	"strconv"
)

// The fields of a header block archive/tar reads and keeps to itself (POSIX.1-2001, ustar).
const (
	sizeField, sizeFieldEnd   = 124, 136 // the size of the data that follow, in octal
	typeflagField             = 156
	magicField, magicFieldEnd = 257, 265 // the magic and the version
	starTrailerField          = 508      // where star's format marks its headers
)

// The magic and version of ustar, which PAX's headers carry too. GNU tar's own format writes
// gnuMagic there and a tar older than ustar nothing; star's format is ustar with starTrailer
// at the end of the block and a shorter prefix of the name.
const (
	ustarMagic  = "ustar\x0000"
	gnuMagic    = "ustar  \x00"
	starTrailer = "tar\x00"
)

// typeOldRegular is the type of a regular file of a tar older than ustar, which ustar keeps:
// archive/tar reads it as a file or a directory by the entry's name, a PAX path included,
// before the walk sees the entry, so only the block tells it.
const typeOldRegular = '\x00'

// headerScan follows in the tar stream the header blocks archive/tar reads for one entry: the
// PAX headers that describe it, then its own header. archive/tar keeps those blocks to itself
// and reads more than a bundle may hold, where tar readers differ: which of two PAX headers
// before an entry names it, or of a PAX record path and a GNU long name, and whether a file
// of the old type is a directory. An archive the panel took could then unpack to other files
// for a reviewer. So every block must be ustar or PAX, an entry has at most one PAX header
// and no GNU long name or link name, and its own header is of no old type.
type headerScan struct {
	// next is where in the stream the block being read starts.
	next  int64
	block [blockSize]byte
	// fill is how much of the block the stream has read.
	fill int
	// pax counts the PAX headers of the entry, records is the size of its records.
	pax     int
	records int64
	// end is where the entry's own header ends, 0 until the stream has read it.
	end int64
	// fault is the first rule a block broke, for the author.
	fault string
}

// start follows the headers of the next entry, which begin at at.
func (h *headerScan) start(at int64) {
	*h = headerScan{next: at}
}

// feed takes the bytes p the stream read at off: those of the entry's header blocks among
// them, while it has not read the entry's own header.
func (h *headerScan) feed(off int64, p []byte) {
	for h.end == 0 && h.fault == "" {
		at := h.next + int64(h.fill) - off // where the block's next byte is in p
		if at < 0 || at >= int64(len(p)) {
			return
		}
		h.fill += copy(h.block[h.fill:], p[at:])
		if h.fill < blockSize {
			return
		}
		h.inspect()
	}
}

// inspect takes a whole block: one more PAX header of the entry, or the entry's own header.
func (h *headerScan) inspect() {
	if h.fault = blockFormat(h.block[:]); h.fault != "" {
		return
	}
	switch h.block[typeflagField] {
	case tar.TypeXHeader:
		h.pax++
		size, ok := octalSize(h.block[sizeField:sizeFieldEnd])
		switch {
		case h.pax > 1:
			h.fault = "two PAX headers before one entry: tar readers differ on which of them names it"
		case !ok:
			h.fault = "the size of its PAX header is no octal number within the bounds of the stream"
		default:
			h.records = size
			h.next += blockSize + size + blockPadding(size)
			h.fill = 0
		}
	case tar.TypeGNULongName, tar.TypeGNULongLink:
		h.fault = "a GNU long name or link name, of GNU tar's own format: only ustar or PAX is taken, as GNU tar writes with --format=pax"
	case typeOldRegular:
		h.fault = `the old type '\0' of a tar older than ustar: Python's tarfile takes the header's name that ends with "/" for a directory whatever PAX path renames it, so only the type '0' of a file is taken`
	default:
		h.end = h.next + blockSize
	}
}

// blockFormat is what is wrong with the format of header block b, "" for ustar or PAX.
func blockFormat(b []byte) string {
	switch magic := string(b[magicField:magicFieldEnd]); {
	case magic == gnuMagic:
		return "GNU tar's own format: only ustar or PAX is taken, as GNU tar writes with --format=pax"
	case magic != ustarMagic:
		return "no ustar magic, a tar older than ustar: only ustar or PAX is taken"
	case string(b[starTrailerField:]) == starTrailer:
		return "star's format: only ustar or PAX is taken"
	}
	return ""
}

// octalSize is a size field as archive/tar reads an octal one: digits between spaces and NULs,
// up to the first NUL among them. ok is false for anything else, GNU's base-256 included, and
// for a size past StreamMax, which no stream holds.
func octalSize(field []byte) (size int64, ok bool) {
	digits := bytes.Trim(field, " \x00")
	if i := bytes.IndexByte(digits, 0); i >= 0 {
		digits = digits[:i]
	}
	if len(digits) == 0 {
		return 0, true
	}
	n, err := strconv.ParseUint(string(digits), 8, 64)
	if err != nil || n > StreamMax {
		return 0, false
	}
	return int64(n), true
}
