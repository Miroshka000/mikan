package uibundle

import (
	"archive/tar"
	"bytes"
	"fmt"
	"strconv"
)

// The fields of a header block archive/tar reads and keeps to itself (POSIX.1-2001, ustar).
const (
	nameFieldEnd                    = 100           // the name, from the block's start
	modeField, uidField, gidField   = 100, 108, 116 // 8 bytes each
	sizeField, sizeFieldEnd         = 124, 136      // the size of the data that follow
	mtimeField, mtimeFieldEnd       = 136, 148
	chksumField, chksumFieldEnd     = 148, 156 // the sum of the block's bytes, in octal
	typeflagField                   = 156
	linknameField, linknameFieldEnd = 157, 257
	magicField, magicFieldEnd       = 257, 265 // the magic and the version
	devmajorField, devminorField    = 329, 337 // 8 bytes each
	devFieldsEnd                    = 345
	starTrailerField                = 508 // where star's format marks its headers
)

// numberFields are the numbers of a header block, each in octal or in GNU's base-256. Every
// writer fills mode, uid, gid, size and mtime; GNU tar and Python's tarfile leave the device
// numbers of a file as NULs alone. No writer puts the mode in base-256, and Python's tarfile,
// which fails to set such a mode on the file it wrote, unpacks nothing after it, so the mode
// is octal alone. The checksum, which archive/tar reads in octal alone, stands apart.
var numberFields = []struct {
	name    string
	at, end int
	blank   bool // NULs alone stand for no number
	octal   bool // no base-256
}{
	{"mode", modeField, uidField, false, true},
	{"uid", uidField, gidField, false, false},
	{"gid", gidField, sizeField, false, false},
	{"size", sizeField, sizeFieldEnd, false, false},
	{"mtime", mtimeField, mtimeFieldEnd, false, false},
	{"devmajor", devmajorField, devminorField, true, false},
	{"devminor", devminorField, devFieldsEnd, true, false},
}

// The magic and version of ustar, which PAX's headers carry too. GNU tar's own format writes
// gnuMagic there and a tar older than ustar nothing; star's format is ustar with starTrailer
// at the end of the block and a shorter prefix of the name.
const (
	ustarMagic  = "ustar\x0000"
	gnuMagic    = "ustar  \x00"
	starTrailer = "tar\x00"
)

// nameBytes are the bytes writers put in a header's name field before the NULs that fill it:
// those of the paths the name pattern takes, and "@" of Python's ././@PaxHeader.
const nameBytes = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-/@"

// The digits of an octal field and what stands after them, and the first bytes of a field in
// base-256, which GNU tar and bsdtar write for a number too large for the digits: 0x80, or
// 0xff for one below zero.
const (
	octalDigits     = "01234567"
	numberPadding   = " \x00"
	base256Mark     = 0x80
	base256Negative = 0xff
)

// The refusals of a field no writer fills so, for the author.
const (
	reasonNameField     = `a name field of its headers holds more than ASCII letters, digits and "._-/@", then NULs: bsdtar and Python's tarfile look in the first bytes of an archive for a compressed or uuencoded stream before tar, and unpack the archive such bytes hide`
	reasonLinknameField = "a link name field of its headers holds more than NULs, as no writer fills it for a file, a directory or a PAX header: bsdtar takes lines of text there for a uuencoded archive"
	reasonNumberField   = "its %s field holds no number as writers put one, octal digits between spaces and NULs or base-256 after 0x80 or 0xff: tar readers read such a field otherwise, and bsdtar may take the archive for another format"
)

// typeOldRegular is the type of a regular file of a tar older than ustar, which ustar keeps:
// archive/tar reads it as a file or a directory by the entry's name, a PAX path included,
// before the walk sees the entry, so only the block tells it.
const typeOldRegular = '\x00'

// headerScan follows in the tar stream the header blocks archive/tar reads for one entry: the
// PAX headers that describe it, then its own header. archive/tar keeps those blocks to itself
// and reads more than a bundle may hold, where tar readers differ: which of two PAX headers
// before an entry names it, or of a PAX record path and a GNU long name, whether a file of
// the old type is a directory, a number with a NUL before its digits or a byte after them, a
// number in base-256 Python's tarfile ends the archive at, records after the size of a PAX
// header, in the rest of its last block, and a first block whose bytes a reader takes for
// another format. An archive the panel took could then unpack to other files for a reviewer.
// So every block must be ustar or PAX with each field as writers fill it, an entry has at
// most one PAX header, zeros after its records, no GNU long name or link name, and its own
// header is of no old type.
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
	return from < to && !allZero(p[from-off:to-off])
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
		case size == 0:
			h.fault = "a PAX header of no records: bsdtar stops the archive at it with an error and unpacks no file after it"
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

// blockFormat is what is wrong with the format of header block b, "" for ustar or PAX with
// each field as writers fill it, which every reader reads alike. The first block is also the
// first bytes of the tar stream, in which bsdtar and Python's tarfile look for a compressed or
// uuencoded stream before they read tar, and by which bsdtar weighs tar against the other
// formats it knows. A name field of nameBytes holds no line of uuencode, which needs a space
// and a newline, no bzip2 block, whose magic holds "&", no lzip header, whose version byte
// is 0x00 or 0x01 before a dictionary byte, and no lzma header but that of an empty stream,
// which liblzma finds in a name of one or two bytes; the link name field of NULs ends the
// first line of text; a number in the mode ends at byte 90 the empty lzma streams Python
// reads on through the NULs after such a name, as liblzma reads the mode's first bytes there
// as too large a length; and numbers as writers put them make bsdtar bid more for tar than
// for a zip found in the archive.
func blockFormat(b []byte) string {
	switch magic := string(b[magicField:magicFieldEnd]); {
	case magic == gnuMagic:
		return "GNU tar's own format: only ustar or PAX is taken, as GNU tar writes with --format=pax"
	case magic != ustarMagic:
		return "no ustar magic, a tar older than ustar: only ustar or PAX is taken"
	case string(b[starTrailerField:]) == starTrailer:
		return "star's format: only ustar or PAX is taken"
	case !nameField(b[:nameFieldEnd]):
		return reasonNameField
	case !allZero(b[linknameField:linknameFieldEnd]):
		return reasonLinknameField
	}
	return numbersFault(b)
}

// numbersFault is what is wrong with the numbers of header block b, "" when each is one as
// writers put it, which every reader reads alike.
func numbersFault(b []byte) string {
	for _, f := range numberFields {
		field := b[f.at:f.end]
		written := octalText(field) || (!f.octal && base256(field)) || (f.blank && allZero(field))
		if !written {
			return fmt.Sprintf(reasonNumberField, f.name)
		}
	}
	if !octalText(b[chksumField:chksumFieldEnd]) {
		return fmt.Sprintf(reasonNumberField, "checksum")
	}
	return ""
}

// nameField tells a name field as writers fill it: nameBytes, then NULs alone.
func nameField(field []byte) bool {
	name, pad, _ := bytes.Cut(field, []byte{0})
	return len(name) > 0 && len(bytes.Trim(name, nameBytes)) == 0 && allZero(pad)
}

// base256 tells a number field in GNU's base-256, after 0x80 or 0xff. archive/tar and bsdtar
// read any first byte with the mark as base-256, Python's tarfile ends the archive at one
// other than those two.
func base256(field []byte) bool {
	return field[0] == base256Mark || field[0] == base256Negative
}

// octalText tells octal digits between spaces and NULs, as writers put a number. archive/tar
// skips NULs before the digits and reads them to the NUL after them, while Python's tarfile
// and bsdtar stop at the first NUL, so a NUL before the digits or a byte after that NUL reads
// otherwise; libarchive's tar bidder also refuses a block with such a field, and with it the
// archive's first block, after which bsdtar unpacks the archive as another format.
func octalText(field []byte) bool {
	digits := bytes.TrimLeft(field, " ")
	rest := bytes.TrimLeft(digits, octalDigits)
	return len(rest) < len(digits) && len(bytes.Trim(rest, numberPadding)) == 0
}

// allZero tells bytes that are NULs alone.
func allZero(b []byte) bool {
	return len(bytes.Trim(b, "\x00")) == 0
}

// octalSize is the size field of a PAX header in octal, which blockFormat holds to digits
// between spaces and NULs. ok is false for a size in base-256, which no writer gives a PAX
// header, and for a size past StreamMax, which no stream holds.
func octalSize(field []byte) (size int64, ok bool) {
	n, err := strconv.ParseUint(string(bytes.Trim(field, numberPadding)), 8, 64)
	if err != nil || n > StreamMax {
		return 0, false
	}
	return int64(n), true
}
