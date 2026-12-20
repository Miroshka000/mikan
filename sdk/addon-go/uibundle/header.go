package uibundle

import (
	"archive/tar"
	"bytes"
	"slices"
	"strconv"
)

// The fields of a header block archive/tar reads and keeps to itself (POSIX.1-2001, ustar).
const (
	modeField, uidField, gidField = 100, 108, 116 // 8 bytes each, in octal
	sizeField, sizeFieldEnd       = 124, 136      // the size of the data that follow, in octal
	mtimeField                    = 136           // 12 bytes, in octal
	chksumField, chksumFieldEnd   = 148, 156      // the sum of the block's bytes, in octal
	typeflagField                 = 156
	magicField, magicFieldEnd     = 257, 265 // the magic and the version
	devmajorField, devminorField  = 329, 337 // 8 bytes each, in octal
	starTrailerField              = 508      // where star's format marks its headers
)

// numberFields are where the numbers of a header block start, each in octal or in GNU's
// base-256: the checksum, which archive/tar reads in octal alone, aside.
var numberFields = []int{modeField, uidField, gidField, sizeField, mtimeField, devmajorField, devminorField}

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
// before an entry names it, or of a PAX record path and a GNU long name, whether a file of
// the old type is a directory, a size or checksum whose digits follow a NUL, a checksum
// field bsdtar calls damaged, a number in base-256 Python's tarfile ends the archive at, and
// records after the size of a PAX header, in the rest of its last block. An archive the panel
// took could then unpack to other files for a reviewer. So every block must be ustar or PAX
// with numbers every reader reads alike, an entry has at most one PAX header, zeros after its
// records, no GNU long name or link name, and its own header is of no old type.
type headerScan struct {
	// next is where in the stream the block being read starts.
	next  int64
	block [blockSize]byte
	// fill is how much of the block the stream has read.
	fill int
	// pax counts the PAX headers of the entry, records is the size of its records.
	pax     int
	records int64
	// padFrom and padTo bound the padding after the PAX records, which must be zeros: Python's
	// tarfile reads records on to the first NUL there, past the size of the PAX header.
	padFrom, padTo int64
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
// them and of the padding after its PAX records, while it has not read the entry's own
// header.
func (h *headerScan) feed(off int64, p []byte) {
	for h.end == 0 && h.fault == "" {
		if h.paddingDirty(off, p) {
			h.fault = "bytes other than zeros after its PAX records, in the rest of their block: Python's tarfile reads records there, the other readers stop at the size of the PAX header"
			return
		}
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

// paddingDirty tells whether the bytes p the stream read at off hold one other than zero in
// the padding after the PAX records.
func (h *headerScan) paddingDirty(off int64, p []byte) bool {
	from, to := max(h.padFrom, off), min(h.padTo, off+int64(len(p)))
	return from < to && len(bytes.Trim(p[from-off:to-off], "\x00")) > 0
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
			h.padFrom = h.next + blockSize + size
			h.padTo = h.padFrom + blockPadding(size)
			h.next, h.fill = h.padTo, 0
		}
	case tar.TypeGNULongName, tar.TypeGNULongLink:
		h.fault = "a GNU long name or link name, of GNU tar's own format: only ustar or PAX is taken, as GNU tar writes with --format=pax"
	case typeOldRegular:
		h.fault = `the old type '\0' of a tar older than ustar: Python's tarfile takes the header's name that ends with "/" for a directory whatever PAX path renames it, so only the type '0' of a file is taken`
	default:
		h.end = h.next + blockSize
	}
}

// blockFormat is what is wrong with the format of header block b, "" for ustar or PAX whose
// numbers every reader reads alike.
func blockFormat(b []byte) string {
	switch magic := string(b[magicField:magicFieldEnd]); {
	case magic == gnuMagic:
		return "GNU tar's own format: only ustar or PAX is taken, as GNU tar writes with --format=pax"
	case magic != ustarMagic:
		return "no ustar magic, a tar older than ustar: only ustar or PAX is taken"
	case string(b[starTrailerField:]) == starTrailer:
		return "star's format: only ustar or PAX is taken"
	case nulBeforeDigits(b[sizeField:sizeFieldEnd]) || nulBeforeDigits(b[chksumField:chksumFieldEnd]):
		return "a NUL before the digits of its size or checksum: archive/tar skips it, Python's tarfile and bsdtar read 0"
	case len(bytes.Trim(b[chksumField:chksumFieldEnd], chksumBytes)) > 0:
		return "its checksum field holds more than octal digits, spaces and NULs: archive/tar reads it to the first NUL, bsdtar calls the header damaged and reads the next block as a header"
	case slices.ContainsFunc(numberFields, func(at int) bool { return oddBase256(b[at]) }):
		return "a number in base-256 that begins with neither 0x80 nor 0xff: archive/tar and bsdtar read it, Python's tarfile ends the archive at the header without a word"
	}
	return ""
}

// The digits of an octal field, and the first bit that marks a field in base-256 instead,
// which GNU tar writes for a number too large for the digits, with its first byte 0x80 or,
// for a negative number, 0xff. A checksum field holds digits, spaces and NULs alone, as
// bsdtar checks it, while archive/tar reads it to the first NUL.
const (
	octalDigits     = "01234567"
	base256Mark     = 0x80
	base256Negative = 0xff
	chksumBytes     = octalDigits + " \x00"
)

// oddBase256 tells the first byte of a number in base-256 other than the two GNU tar writes:
// archive/tar and bsdtar read any byte with the mark, Python's tarfile 0x80 and 0xff alone.
func oddBase256(first byte) bool {
	return first&base256Mark != 0 && first != base256Mark && first != base256Negative
}

// nulBeforeDigits tells an octal field whose digits follow a NUL. archive/tar skips NULs and
// spaces before the digits, GNU tar one NUL, while Python's tarfile and bsdtar stop at it and
// read 0: a size then puts the next header elsewhere for them, and a checksum no longer
// matches the block. A field in base-256 has no digits, whatever its bytes.
func nulBeforeDigits(field []byte) bool {
	if field[0]&base256Mark != 0 {
		return false
	}
	nul, digit := bytes.IndexByte(field, 0), bytes.IndexAny(field, octalDigits)
	return nul >= 0 && digit > nul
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
