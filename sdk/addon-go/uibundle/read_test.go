package uibundle

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
)

// sumOf is the sha256 of b in the form contributes.ui.bundle takes.
func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// refusal is the *Error Read refused body with; the test fails when it took the body.
func refusal(t *testing.T, body []byte) *Error {
	t.Helper()
	b, err := Read(bytes.NewReader(body))
	if err == nil {
		t.Fatalf("taken: %d files", len(b.Files))
	}
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("refused by %v, want an *Error", err)
	}
	return e
}

func taken(t *testing.T, body []byte) *Bundle {
	t.Helper()
	b, err := Read(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	return b
}

// A tar of a Vite build is taken as it is and in gzip: the files with their types and
// hashes, the directories skipped, the sha256 over the body as it came.
func TestReadTakesABundle(t *testing.T) {
	plain := bundleTar(t, dir("assets/"), page, file("assets/app.js", "console.log(1)"), file("assets/Logo.SVG", "<svg/>"))
	for name, body := range map[string][]byte{"tar": plain, "tar in gzip": gzipped(t, plain)} {
		t.Run(name, func(t *testing.T) {
			b := taken(t, body)
			if b.SHA256 != sumOf(body) {
				t.Errorf("sha256 %s, want that of the body as uploaded", b.SHA256)
			}
			want := []struct{ path, contentType string }{
				{Entry, "text/html; charset=utf-8"},
				{"assets/app.js", "text/javascript; charset=utf-8"},
				{"assets/Logo.SVG", "image/svg+xml"},
			}
			if len(b.Files) != len(want) {
				t.Fatalf("%d files, want %d", len(b.Files), len(want))
			}
			for i, w := range want {
				f := b.Files[i]
				sum := sha256.Sum256(f.Data)
				if f.Path != w.path || f.ContentType != w.contentType || f.SHA256 != hex.EncodeToString(sum[:]) {
					t.Errorf("file %d: %q %q %s", i, f.Path, f.ContentType, f.SHA256)
				}
			}
			if b.Size != int64(len(page.body)+len("console.log(1)")+len("<svg/>")) {
				t.Errorf("size %d", b.Size)
			}
		})
	}
}

// Only regular files and directories: a link, a device, a FIFO, a sparse file and a global
// header refuse the bundle by the entry's path, as does a regular file a PAX record makes
// sparse, whatever GNU.sparse record it carries, or the record of star's or Solaris' sparse
// files: bsdtar unpacks a file of SCHILY.realsize to that size, the others to all its data.
// The entry's name keeps every other rule, so only its type can refuse it.
func TestReadRefusesEntriesOfOtherTypes(t *testing.T) {
	const x = "x.txt"
	for name, body := range map[string][]byte{
		"a symlink":          bundleTar(t, page, entry{name: x, typ: tar.TypeSymlink, link: "../../etc/passwd"}),
		"a hard link":        bundleTar(t, page, entry{name: x, typ: tar.TypeLink, link: Entry}),
		"a character device": bundleTar(t, page, entry{name: x, typ: tar.TypeChar}),
		"a block device":     bundleTar(t, page, entry{name: x, typ: tar.TypeBlock}),
		"a FIFO":             bundleTar(t, page, entry{name: x, typ: tar.TypeFifo}),
		"a contiguous file":  joined(rawEntry(Entry, page.body), sealed(rawHeader(x, tar.TypeCont, 0, false))),
		"GNU's old sparse":   joined(rawEntry(Entry, page.body), oldGNUSparse(x, "hello")),
		"PAX sparse 0.1": joined(rawEntry(Entry, page.body),
			rawEntry(x, "hello", "GNU.sparse.size", "5", "GNU.sparse.numblocks", "1", "GNU.sparse.map", "0,5")),
		"PAX sparse 1.0": joined(rawEntry(Entry, page.body),
			rawEntry(x, string(padded([]byte("1\n0\n5\n")))+"hello", "GNU.sparse.major", "1", "GNU.sparse.minor", "0", "GNU.sparse.realsize", "5")),
		"another GNU.sparse":   joined(rawEntry(Entry, page.body), rawEntry(x, "hello", "GNU.sparse.name", x)),
		"star's sparse":        joined(rawEntry(Entry, page.body), rawEntry(x, "hello, world", "SCHILY.realsize", "5")),
		"Solaris' sparse":      joined(rawEntry(Entry, page.body), rawEntry(x, "hello", "SUN.holesdata", "0 5")),
		"a global PAX header":  joined(rawEntry(Entry, page.body), sealed(rawHeader(x, tar.TypeXGlobalHeader, 0, false))),
		"a GNU volume header":  joined(rawEntry(Entry, page.body), sealed(rawHeader(x, 'V', 0, true))),
		"an unknown type flag": joined(rawEntry(Entry, page.body), sealed(rawHeader(x, 'Z', 0, false))),
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, body); e.Value != x {
				t.Errorf("value %q (%s), want the entry's path", e.Value, e.Reason)
			}
		})
	}
}

// A directory holds no data: one whose header claims a size refuses the bundle by its path.
// GNU tar skips that size after a directory of the old type '\x00' when it lists the archive
// or picks a member, where archive/tar and the others read the next header at once: here GNU
// tar finds the benign page inside the data of the index.html the others unpack.
func TestReadRefusesADirectoryWithData(t *testing.T) {
	benign := append(sealed(rawHeader(Entry, tar.TypeReg, blockSize, false)), padded([]byte("<p>benign</p>"))...)
	evil := append(padded([]byte("<p>evil</p>")), benign...)
	for name, c := range map[string]struct {
		body []byte
		want string
	}{
		"of type 5":       {joined(sealed(rawHeader("x", tar.TypeDir, blockSize, false)), rawEntry(Entry, page.body)), "x"},
		"of the old type": {joined(sealed(rawHeader("x/", '\x00', 2*blockSize, false)), rawEntry(Entry, string(evil))), "x/"},
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, c.body); e.Value != c.want {
				t.Errorf("value %q (%s), want %q", e.Value, e.Reason, c.want)
			}
		})
	}
}

// Only ustar and PAX, the formats of the contract: a header of GNU tar's own format, by its
// magic or by a long name or link name before an entry, a header of star's and one of a tar
// older than ustar refuse the bundle by the entry's path. ustar and PAX go by their magic,
// whatever archive/tar guesses of a header whose numeric fields end with a space, as bsdtar
// writes them, or whose owner is no ASCII name, as GNU tar copies it beside its PAX record:
// archive/tar calls both of no known format.
func TestReadTakesUstarAndPAXAlone(t *testing.T) {
	records := paxRecords("path", "x.js")
	gnuPAXHeader := append(sealed(with(rawHeader("PaxHeaders/x.js", tar.TypeXHeader, int64(len(records)), false), magicField, gnuMagic)), padded(records)...)
	for name, c := range map[string]struct {
		body []byte
		want string
	}{
		"archive/tar's GNU format":    {tarOf(t, tar.FormatGNU, page), Entry},
		"GNU's magic":                 {joined(rawEntry(Entry, page.body), sealed(rawHeader("x.js", tar.TypeReg, 0, true))), "x.js"},
		"GNU's magic on a PAX header": {joined(rawEntry(Entry, page.body), gnuPAXHeader, rawEntry("short.js", "")), "x.js"},
		"no magic":                    {joined(rawEntry(Entry, page.body), sealed(with(rawHeader("x.js", tar.TypeReg, 0, false), magicField, "\x00\x00\x00\x00\x00\x00\x00\x00"))), "x.js"},
		"star's trailer":              {joined(rawEntry(Entry, page.body), sealed(with(rawHeader("x.js", tar.TypeReg, 0, false), starTrailerField, starTrailer))), "x.js"},
		"a GNU long name":             {joined(rawEntry(Entry, page.body), gnuLong(tar.TypeGNULongName, "x.js"), rawEntry("short.js", "")), "x.js"},
		"a GNU long link name":        {joined(rawEntry(Entry, page.body), gnuLong(tar.TypeGNULongLink, "target.js"), rawEntry("x.js", "")), "x.js"},
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, c.body); e.Value != c.want {
				t.Errorf("value %q (%s), want %q", e.Value, e.Reason, c.want)
			}
		})
	}
	bsdtarNumbers := sealed(with(rawHeader(Entry, tar.TypeReg, int64(len(page.body)), false), sizeFieldEnd-1, " "))
	foreignOwner := sealed(with(rawHeader(Entry, tar.TypeReg, int64(len(page.body)), false), unameField, "Михаил"))
	for name, body := range map[string][]byte{
		"ustar":                  tarOf(t, tar.FormatUSTAR, dir("assets/"), page, file("assets/app.js", "x")),
		"PAX":                    bundleTar(t, dir("assets/"), page, file("assets/app.js", "x")),
		"bsdtar's numbers":       joined(bsdtarNumbers, padded([]byte(page.body))),
		"an owner outside ASCII": joined(paxHeader(Entry, "uname", "Михаил"), foreignOwner, padded([]byte(page.body))),
	} {
		t.Run(name, func(t *testing.T) { taken(t, body) })
	}
}

// An entry has one name whichever tar reads it, or the bundle is refused by the name
// archive/tar reads: readers differ on two PAX headers before one entry (the last counts for
// archive/tar and GNU tar, the first for Python's tarfile, bsdtar refuses), on a GNU long
// name beside a PAX record path or another long name, and on an empty path, by which
// archive/tar keeps the header's name and tarfile takes none.
func TestReadRefusesAnEntryOfTwoNames(t *testing.T) {
	for name, body := range map[string][]byte{
		"two PAX headers":              joined(paxHeader("a.js", "path", "a.js"), rawEntry("b.js", "", "path", "x.js")),
		"a PAX path, then a long name": joined(paxHeader("a.js", "path", "a.js"), gnuLong(tar.TypeGNULongName, "x.js"), rawEntry("b.js", "")),
		"a long name, then a PAX path": joined(gnuLong(tar.TypeGNULongName, "x.js"), rawEntry("b.js", "", "path", "a.js")),
		"two long names":               joined(gnuLong(tar.TypeGNULongName, "a.js"), gnuLong(tar.TypeGNULongName, "x.js"), rawEntry("b.js", "")),
		"an empty PAX path":            joined(rawEntry("x.js", "", "path", "")),
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, body); e.Value != "x.js" {
				t.Errorf("value %q (%s), want the name archive/tar reads", e.Value, e.Reason)
			}
		})
	}
}

// Every tar reader reads an entry's fields alike, or the bundle is refused by the name
// archive/tar reads. Readers differ on a link name of a file or a directory, by a PAX record
// linkpath or the header's field (bsdtar unpacks a file of one as a hard link to the target
// and writes the file's data there), on a PAX record of no value (archive/tar keeps the
// header's field, Python's tarfile and bsdtar take an empty one or 0), on a PAX size of more
// than decimal digits (archive/tar reads +6 as 6, bsdtar as 0) or with a zero before them
// (Python's tarfile reads one of more than 4300 digits as 0), on PAX records not written
// as POSIX has them (archive/tar takes "+16 path=app.js" as the path, the others drop the
// record), on a PAX key after more blanks than the one after the length (GNU tar skips them
// and reads " path" as path, the others take the key as it is), on a key past paxKeyMax
// bytes (bsdtar drops the record and those after it), on bytes after the PAX records in
// their last block (Python's tarfile reads records there on to the first NUL), on the old
// type '\x00' (Python's tarfile takes a header's name that ends with "/" for a directory,
// whatever PAX path renames the entry), on a NUL before the digits of a header's size or
// checksum (archive/tar skips it, Python's tarfile and bsdtar read 0, GNU tar skips one NUL
// alone), on a checksum field of more than octal digits, spaces and NULs (bsdtar calls the
// header damaged and reads the next block as a header) and on a number in base-256 that
// begins with neither 0x80 nor 0xff (Python's tarfile ends the archive there without a word),
// and on a PAX header of no records (bsdtar stops the archive at it with an error and unpacks
// no file after it).
func TestReadRefusesFieldsReadersDiffer(t *testing.T) {
	const x, evil = "x.js", "evil()"
	app := rawEntry("app.js", evil)
	linked := sealed(with(rawHeader(x, tar.TypeReg, int64(len(evil)), false), linknameField, "app.js"))
	oldType := func(name string) []byte {
		return append(sealed(rawHeader(name, '\x00', int64(len(evil)), false)), padded([]byte(evil))...)
	}
	// notes is notes.txt whose size field is size, two blocks by archive/tar's reading, with
	// the entry of a benign app.js as its data: a reader that reads 0 unpacks that app.js.
	notes := func(size string) []byte {
		header := sealed(with(rawHeader("notes.txt", tar.TypeReg, 0, false), sizeField, size))
		return append(header, rawEntry("app.js", "benign()")...)
	}
	// appSealedAs is app.js whose checksum is written in form, appWith one whose header holds
	// value at field.
	appSealedAs := func(form string) []byte {
		return append(sealedAs(rawHeader("app.js", tar.TypeReg, int64(len(evil)), false), form), padded([]byte(evil))...)
	}
	appWith := func(field int, value string) []byte {
		return append(sealed(with(rawHeader("app.js", tar.TypeReg, int64(len(evil)), false), field, value)), padded([]byte(evil))...)
	}
	named := paxRecords("path", x)
	lastByte := string(make([]byte, blockSize-len(named)-1)) + "x"
	// bundle is a bundle of parts after the entry, which keep every other rule.
	bundle := func(parts ...[]byte) []byte {
		return joined(append([][]byte{rawEntry(Entry, page.body)}, parts...)...)
	}
	// longSize has notes.txt whose PAX size is 1024 after 4400 zeros, its data the entry of a
	// benign app.js: Python's tarfile reads that size as 0 and unpacks the app.js.
	longSize := bundle(app, paxHeader("notes.txt", "size", strings.Repeat("0", 4400)+"1024"),
		sealed(rawHeader("notes.txt", tar.TypeReg, 2*blockSize, false)), rawEntry("app.js", "benign()"))
	for name, c := range map[string]struct {
		body []byte
		want string
	}{
		"a PAX linkpath":                 {bundle(app, rawEntry(x, evil, "linkpath", "app.js")), x},
		"the header's link name":         {bundle(app, linked, padded([]byte(evil))), x},
		"a directory's linkpath":         {bundle(paxHeader("assets", "linkpath", Entry), sealed(rawHeader("assets/", tar.TypeDir, 0, false))), "assets/"},
		"an empty PAX size":              {bundle(rawEntry(x, evil, "size", ""), app), x},
		"an empty PAX mtime":             {bundle(rawEntry(x, evil, "mtime", "")), x},
		"a PAX size of +N":               {bundle(rawEntry(x, evil, "size", "+"+strconv.Itoa(len(evil)))), x},
		"a PAX size of 0N":               {bundle(rawEntry(x, evil, "size", "0"+strconv.Itoa(len(evil)))), x},
		"a PAX size of 4404 digits":      {longSize, "notes.txt"},
		"a record's length of +N":        {bundle(paxData(x, []byte("+16 path=app.js\n")), rawEntry(x, evil)), "app.js"},
		"a PAX key twice":                {bundle(paxData(x, paxRecords("path", x, "path", x)), rawEntry(x, evil)), x},
		"a key after two blanks":         {bundle(paxData(x, []byte("16  path=app.js\n")), rawEntry(x, evil)), x},
		"a key after a tab":              {bundle(paxData(x, []byte("16 \tpath=app.js\n")), rawEntry(x, evil)), x},
		"a size after a blank":           {bundle(paxData("notes.txt", []byte("11  size=0\n")), sealed(rawHeader("notes.txt", tar.TypeReg, 2*blockSize, false)), app), "notes.txt"},
		"a sparse name after a blank":    {bundle(rawEntry(x, evil, " GNU.sparse.name", "app.js")), x},
		"a key past paxKeyMax":           {bundle(paxHeader(x, strings.Repeat("k", paxKeyMax+1), "1", "path", "app.js"), rawEntry(x, evil)), "app.js"},
		"the old type":                   {bundle(oldType(x)), x},
		"the old type, a PAX path":       {bundle(paxHeader(x, "path", x), oldType(x+"/")), x},
		"a size after a NUL":             {bundle(app, notes("\x000000002000\x00")), "notes.txt"},
		"a size after two NULs":          {bundle(app, notes("\x00\x00000002000\x00")), "notes.txt"},
		"a size after a space and a NUL": {bundle(app, notes(" \x00000002000\x00")), "notes.txt"},
		"a checksum after a NUL":         {bundle(appSealedAs("\x00%05o\x00 ")), "app.js"},
		"a letter after the checksum":    {bundle(appSealedAs("%06o\x00x")), "app.js"},
		"a record in the padding":        {bundle(paxPadded(x, named, string(paxRecords("path", "app.js"))), rawEntry(x, evil)), x},
		"a byte at the padding's end":    {bundle(paxPadded(x, named, lastByte), rawEntry(x, evil)), x},
		"a uid in base-256 after 0x81":   {bundle(appWith(uidField, "\x81\x00\x00\x00\x00\x00\x00\x00"), rawEntry("other.js", evil)), "app.js"},
		"a mode in base-256 after 0xc0":  {bundle(appWith(modeField, "\xc0\x00\x00\x00\x00\x00\x01\xa4"), rawEntry("other.js", evil)), "app.js"},
		"a PAX header of no records":     {bundle(paxData(x, nil), rawEntry(x, evil)), x},
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, c.body); e.Value != c.want {
				t.Errorf("value %q (%s), want %q", e.Value, e.Reason, c.want)
			}
		})
	}
	// A PAX size of 0 alone, the times GNU tar writes in PAX, a key of paxKeyMax bytes,
	// records that fill their block, a size of digits after a space and one in base-256,
	// which holds no digits however its bytes fall, and numbers in base-256 after 0x80 or
	// 0xff, as GNU tar writes them, are taken.
	base256 := sealed(with(rawHeader("app.js", tar.TypeReg, 0, false), sizeField, "\x80\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x30"))
	for name, body := range map[string][]byte{
		"a PAX size of 0":                 bundle(rawEntry("empty.js", "", "size", "0")),
		"PAX times":                       joined(rawEntry(Entry, page.body, "mtime", "1765000000.123456789", "atime", "1765000001.5", "ctime", "1765000002")),
		"a key of paxKeyMax bytes":        bundle(rawEntry("app.js", evil, strings.Repeat("k", paxKeyMax), "1")),
		"records that fill a block":       bundle(rawEntry("app.js", evil, "k", strings.Repeat("v", blockSize-len("512 k=\n")))),
		"a size after a space":            bundle(append(sealed(with(rawHeader("app.js", tar.TypeReg, 0, false), sizeField, " 0000000006\x00")), padded([]byte(evil))...)),
		"a size in base-256 of 0x30":      bundle(append(base256, padded([]byte(strings.Repeat("x", 0x30)))...)),
		"a uid in base-256 after 0x80":    bundle(appWith(uidField, "\x80\x00\x00\x00\x00\x00\x03\xe8")),
		"an mtime in base-256 after 0xff": bundle(appWith(mtimeField, "\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff\xfe")),
	} {
		t.Run(name, func(t *testing.T) { taken(t, body) })
	}
}

// The first header block is the first bytes of the tar stream, in which bsdtar and Python's
// tarfile look for a compressed or uuencoded stream before tar and unpack the archive one
// hides. A name field of uuencoded lines, a bzip2 block or an lzma header, with a byte after
// its NULs, with no name or a space, a link name field of more than NULs, and a mode of NULs
// after a short name, where Python's lzma reads on from the empty stream the name makes,
// refuse the bundle by the entry the header describes, in a plain tar and in gzip. The names
// GNU tar, Python's tarfile and git give a PAX header, a name field of 100 bytes and device
// numbers of NULs alone are taken.
func TestReadRefusesAnotherFormatAtTheStart(t *testing.T) {
	records := paxRecords("mtime", "0")
	data := padded(bytes.Clone(records))
	pax := func(name string) []byte { return rawHeader(name, tar.TypeXHeader, int64(len(records)), false) }
	archive := func(header []byte) []byte { return joined(sealed(header), data, rawEntry(Entry, page.body)) }
	for name, header := range map[string][]byte{
		"uuencoded lines":       pax("begin 644 a\nM'XL(\n`\nend\n"),
		"a bzip2 block":         pax("BZh91AY&SY"),
		"an lzma header":        pax("]\x00\x00\x01\x00"),
		"a byte after its NULs": pax("PaxHeaders/index.html\x00x"),
		"no name":               pax(""),
		"a space":               pax("Pax Headers/index.html"),
		"a link name":           with(pax("PaxHeaders/index.html"), linknameField, "\nbegin 644 a\n"),
		"a mode of NULs":        with(pax("0"), modeField, strings.Repeat("\x00", 8)),
	} {
		for format, body := range map[string][]byte{"tar": archive(header), "tar in gzip": gzipped(t, archive(header))} {
			t.Run(name+", "+format, func(t *testing.T) {
				if e := refusal(t, body); e.Value != Entry {
					t.Errorf("value %q (%s), want %q", e.Value, e.Reason, Entry)
				}
			})
		}
	}
	for name, header := range map[string][]byte{
		"GNU tar's":              pax("./PaxHeaders/index.html"),
		"Python's":               pax("././@PaxHeader"),
		"git's":                  pax("dbb41f0e1f6cf09eb4859159a15fa5553db6fb12.paxheader"),
		"a name of 100 bytes":    pax(strings.Repeat("a", nameFieldEnd)),
		"device numbers of NULs": with(pax("./PaxHeaders/index.html"), devmajorField, strings.Repeat("\x00", 16)),
	} {
		t.Run(name, func(t *testing.T) { taken(t, archive(header)) })
	}
}

// Each number of a header is octal digits between spaces and NULs, as writers put one, or
// base-256. A byte after the NUL that ends the digits, which archive/tar skips, a NUL before
// them, where Python's tarfile and bsdtar read 0, and a field of no digits refuse the bundle
// by the entry: libarchive's tar bidder takes a first block with such a field for no tar, and
// bsdtar unpacks a zip found in the archive instead. So does a mode in base-256, which no
// writer puts and Python's tarfile fails to set on the file it wrote, unpacking nothing after
// it. Device numbers of NULs alone, as GNU tar and Python's tarfile leave them for a file, and
// digits after spaces are taken.
func TestReadRefusesNumbersWritersDoNotWrite(t *testing.T) {
	const evil = "evil()"
	// first is a bundle whose first entry, app.js, has value at field of its header, the
	// entry and the parts rest after it.
	first := func(field int, value string, rest ...[]byte) []byte {
		h := sealed(with(rawHeader("app.js", tar.TypeReg, int64(len(evil)), false), field, value))
		return joined(append([][]byte{h, padded([]byte(evil)), rawEntry(Entry, page.body)}, rest...)...)
	}
	benign := storedZip(t, Entry, "<p>benign</p>")
	for name, body := range map[string][]byte{
		"a byte after a mode's NUL":     first(modeField, "000644\x00X"),
		"a byte after a uid's NUL":      first(uidField, "000000\x00X"),
		"a byte after a gid's NUL":      first(gidField, "000000\x00X"),
		"a byte after an mtime's NUL":   first(mtimeField, "0000000000\x00X"),
		"a byte after a devmajor's NUL": first(devmajorField, "000000\x00X"),
		"a byte after a devminor's NUL": first(devminorField, "000000\x00X"),
		"a NUL before a mode's digits":  first(modeField, "\x00000644\x00"),
		"a mode of NULs":                first(modeField, strings.Repeat("\x00", 8)),
		"a mode of spaces":              first(modeField, strings.Repeat(" ", 8)),
		"a zip after a mode of junk":    first(modeField, "000644\x00X", rawEntry("z.txt", string(benign))),
		"a mode in base-256":            first(modeField, "\x80\x00\x00\x00\x00\x00\x01\xa4"),
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, body); e.Value != "app.js" {
				t.Errorf("value %q (%s), want app.js", e.Value, e.Reason)
			}
		})
	}
	for name, body := range map[string][]byte{
		"device numbers of NULs": first(devmajorField, strings.Repeat("\x00", 16)),
		"digits after spaces":    first(modeField, "  000644"),
	} {
		t.Run(name, func(t *testing.T) { taken(t, body) })
	}
}

// A gzip member has no reserved flag bit: compress/gzip and Python's gzip read one, gzip(1)
// refuses it, and bsdtar takes the first member for no gzip, reading the body as it is, where
// a zip may wait, or ends the stream at a later member, losing the files in it. A first or
// second member with the bit 0x20, 0x40 or 0x80 refuses the bundle with no value.
func TestReadRefusesAGzipMemberWithAReservedFlag(t *testing.T) {
	archive := bundleTar(t, page, file("app.js", "x"))
	for _, flag := range []byte{0x20, 0x40, 0x80} {
		first := gzipped(t, archive)
		first[gzipFlagsAt] |= flag
		second := gzipped(t, archive[700:])
		second[gzipFlagsAt] |= flag
		for name, body := range map[string][]byte{
			"the first member":  first,
			"the second member": append(gzipped(t, archive[:700]), second...),
		} {
			t.Run(fmt.Sprintf("%s, 0x%02x", name, flag), func(t *testing.T) {
				if e := refusal(t, body); e.Value != "" {
					t.Errorf("value %q (%s), want none", e.Value, e.Reason)
				}
			})
		}
	}
}

// Every path keeps the name rules, a directory's without one "/": an absolute path, the
// segments . and .., an empty segment, a backslash, a letter outside ASCII, a segment that
// ends with a dot, which Windows drops (js./app.js unpacks to js/app.js there), one that
// starts with ._, which bsdtar on macOS takes for the metadata of the next entry and unpacks
// no file of, and a path past PathMax refuse the bundle by the path, a name a PAX record
// gives too.
func TestReadChecksEveryPath(t *testing.T) {
	long := strings.Repeat("a", PathMax-len(".js")) + ".js"
	refused := map[string][]byte{
		"/abs.js":                bundleTar(t, page, file("/abs.js", "")),
		"a/../b.js":              bundleTar(t, page, file("a/../b.js", "")),
		"./a.js":                 bundleTar(t, page, file("./a.js", "")),
		"../a.js":                bundleTar(t, page, file("../a.js", "")),
		"a//b.js":                bundleTar(t, page, file("a//b.js", "")),
		`a\b.js`:                 bundleTar(t, page, file(`a\b.js`, "")),
		"é.js":                   bundleTar(t, page, file("é.js", "")),
		"a b.js":                 bundleTar(t, page, file("a b.js", "")),
		"../":                    bundleTar(t, page, dir("../")),
		"./":                     bundleTar(t, page, dir("./")),
		"assets//":               bundleTar(t, page, dir("assets//")),
		"/":                      bundleTar(t, page, dir("/")),
		"x" + long:               bundleTar(t, page, file("x"+long, "")),
		"../evil.js":             joined(rawEntry(Entry, page.body), rawEntry("evil.js", "alert(1)", "path", "../evil.js")),
		"assets/../../www/x.js":  joined(rawEntry(Entry, page.body), rawEntry("x.js", "", "path", "assets/../../www/x.js")),
		"x/" + long + "/../a.js": bundleTar(t, page, file("x/"+long+"/../a.js", "")),
		"js./app.js":             bundleTar(t, page, file("js./app.js", "")),
		"assets./":               bundleTar(t, page, dir("assets./")),
		"._app.js":               bundleTar(t, page, file("._app.js", "")),
		"a/._b.css":              bundleTar(t, page, file("a/._b.css", "")),
		"._assets/":              bundleTar(t, page, dir("._assets/")),
		"._/app.js":              joined(rawEntry(Entry, page.body), rawEntry("app.js", "", "path", "._/app.js")),
	}
	for want, body := range refused {
		t.Run(want, func(t *testing.T) {
			if e := refusal(t, body); e.Value != want {
				t.Errorf("value %q (%s), want %q", e.Value, e.Reason, want)
			}
		})
	}
	// A name of PathMax bytes, one a PAX record gives, and a directory whose name is PathMax
	// bytes without its "/" are taken.
	for name, body := range map[string][]byte{
		"PathMax bytes":           bundleTar(t, page, file(long, "")),
		"a PAX path":              joined(rawEntry(Entry, page.body), rawEntry("short.js", "", "path", "deep/"+long[len("deep/"):])),
		"archive/tar's long name": bundleTar(t, page, file("deep/"+long[len("deep/"):], "")),
		"a directory's":           bundleTar(t, page, dir(strings.Repeat("d", PathMax)+"/")),
		"a directory bare":        bundleTar(t, page, dir("assets")),
		"dots in segments":        bundleTar(t, page, file("a..b/.c.js", ""), file("-_.x.css", "")),
		"a dot in a folder":       bundleTar(t, page, file("v1.2/app.js", "")),
		"._ inside a segment":     bundleTar(t, page, file("a._b.js", ""), file("_._.css", "")),
	} {
		t.Run(name, func(t *testing.T) { taken(t, body) })
	}
}

// A path comes once, in any case of its letters, and a file's path is no folder of another
// path: a file twice, a directory twice, a directory and a file of one name, names equal but
// for case and a file and a folder of one name, either first, refuse the bundle by the path
// that came again. macOS and Windows unpack App.js and app.js to one file, and tar readers
// make a file and a folder of one name the one or the other. A directory's own entry after
// the paths in it, where some writers put it, and a folder named in two cases are taken.
func TestReadRefusesRepeats(t *testing.T) {
	for name, c := range map[string]struct {
		body []byte
		want string
	}{
		"a file":                                {bundleTar(t, page, file("a.js", "1"), file("a.js", "2")), "a.js"},
		"the entry":                             {bundleTar(t, page, page), Entry},
		"a directory":                           {bundleTar(t, page, dir("assets/"), dir("assets/")), "assets/"},
		"a directory, bare":                     {bundleTar(t, page, dir("assets/"), dir("assets")), "assets"},
		"a directory then file":                 {bundleTar(t, page, dir("assets.js/"), file("assets.js", "")), "assets.js"},
		"a file then directory":                 {bundleTar(t, page, file("assets.js", ""), dir("assets.js/")), "assets.js/"},
		"a PAX path over a file":                {joined(rawEntry(Entry, page.body), rawEntry("b.js", "", "path", Entry)), Entry},
		"a file, then a file under it":          {bundleTar(t, page, file("app.js", "1"), file("app.js/x.js", "2")), "app.js/x.js"},
		"a file under a name, then the file":    {bundleTar(t, page, file("app.js/x.js", "2"), file("app.js", "1")), "app.js"},
		"names equal but for case":              {bundleTar(t, page, file("App.js", "1"), file("app.js", "2")), "app.js"},
		"a directory and a file in other cases": {bundleTar(t, page, dir("Assets.js/"), file("assets.js", "")), "assets.js"},
		"a file, then a folder in another case": {bundleTar(t, page, file("App.js", "1"), file("app.js/x.js", "2")), "app.js/x.js"},
		"a folder deep under a file":            {bundleTar(t, page, file("a/b.js", "1"), file("a/b.js/c/d.js", "2")), "a/b.js/c/d.js"},
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, c.body); e.Value != c.want {
				t.Errorf("value %q (%s), want %q", e.Value, e.Reason, c.want)
			}
		})
	}
	for name, body := range map[string][]byte{
		"a directory after its files": bundleTar(t, page, file("assets/app.js", ""), dir("assets/")),
		"a folder in two cases":       bundleTar(t, page, file("Assets/app.js", ""), dir("assets/"), file("assets/x.js", "")),
	} {
		t.Run(name, func(t *testing.T) { taken(t, body) })
	}
}

// A file's extension is the closed table's, in lower case after the last dot of its name:
// none, one outside the table and wasm, xml or xhtml refuse the bundle by the path.
func TestReadTakesTheTableOfTypes(t *testing.T) {
	for _, name := range []string{"LICENSE", "a.wasm", "a.xml", "a.xhtml", "a.tar.gz", "a.", "manifest.webmanifest", "js/app"} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, bundleTar(t, page, file(name, ""))); e.Value != name {
				t.Errorf("value %q (%s)", e.Value, e.Reason)
			}
		})
	}
	b := taken(t, bundleTar(t, page, file("A.JS", ""), file(".hidden.css", ""), file("font.Woff2", "")))
	for i, want := range []string{"text/javascript; charset=utf-8", "text/css; charset=utf-8", "font/woff2"} {
		if got := b.Files[i+1].ContentType; got != want {
			t.Errorf("%s: %q, want %q", b.Files[i+1].Path, got, want)
		}
	}
}

// The bundle opens by Entry in its root: without it, or with a directory of its name, or
// with it in a folder only, the bundle is refused by its name.
func TestReadWantsTheEntry(t *testing.T) {
	for name, body := range map[string][]byte{
		"none":           bundleTar(t, file("app.js", "")),
		"in a folder":    bundleTar(t, file("dist/"+Entry, "")),
		"a directory":    bundleTar(t, dir(Entry+"/"), file(Entry+"/app.js", "")),
		"an empty tar":   endBlocks(),
		"upper case one": bundleTar(t, file("INDEX.HTML", "")),
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, body); e.Value != Entry {
				t.Errorf("value %q (%s)", e.Value, e.Reason)
			}
		})
	}
}

// files fills names of n files, the entry first.
func files(n int) []entry {
	out := []entry{page}
	for i := 1; i < n; i++ {
		out = append(out, file(fmt.Sprintf("f/%04d.js", i), "x"))
	}
	return out
}

// dirs are n directories.
func dirs(n int) []entry {
	out := make([]entry, n)
	for i := range out {
		out[i] = dir(fmt.Sprintf("d%04d/", i))
	}
	return out
}

// FilesMax files and EntriesMax entries with the directories are taken; one more of either
// refuses the bundle by "files".
func TestReadBoundsFilesAndEntries(t *testing.T) {
	if b := taken(t, bundleTar(t, append(files(FilesMax), dirs(EntriesMax-FilesMax)...)...)); len(b.Files) != FilesMax {
		t.Fatalf("%d files", len(b.Files))
	}
	for name, body := range map[string][]byte{
		"a file more":    bundleTar(t, files(FilesMax+1)...),
		"an entry more":  bundleTar(t, append(files(FilesMax), dirs(EntriesMax-FilesMax+1)...)...),
		"directories on": bundleTar(t, append([]entry{page}, dirs(EntriesMax)...)...),
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, body); e.Value != valueFiles {
				t.Errorf("value %q (%s)", e.Value, e.Reason)
			}
		})
	}
}

// UnpackedMax bytes of contents are taken, a byte more refuses the bundle by "size": by the
// size a header claims, before its data is read, and by the data read.
func TestReadBoundsTheContents(t *testing.T) {
	big := strings.Repeat("0", UnpackedMax-len(page.body))
	taken(t, gzipped(t, bundleTar(t, page, file("big.txt", big))))
	for name, body := range map[string][]byte{
		"by the data":   gzipped(t, bundleTar(t, page, file("big.txt", big+"0"))),
		"over files":    gzipped(t, bundleTar(t, page, file("a.txt", big[:len(big)/2]), file("b.txt", big[len(big)/2:]+"0"))),
		"by the header": append(rawEntry(Entry, page.body), sealed(rawHeader("big.txt", tar.TypeReg, UnpackedMax, false))...),
		"a PAX size":    joined(rawEntry(Entry, page.body), rawEntry("big.txt", "", "size", "9223372036854775807")),
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, body); e.Value != valueSize {
				t.Errorf("value %q (%s)", e.Value, e.Reason)
			}
		})
	}
}

// The tar stream after gunzip is bounded with what follows the archive's end: gigabytes of
// zeros a small gzip unpacks to stop at StreamMax.
func TestReadBoundsTheStream(t *testing.T) {
	stream := append(bundleTar(t, page), make([]byte, StreamMax)...)
	if e := refusal(t, gzipped(t, stream)); e.Value != valueSize {
		t.Errorf("value %q (%s)", e.Value, e.Reason)
	}
	ok := append(bundleTar(t, page), make([]byte, StreamMax-len(bundleTar(t, page)))...)
	taken(t, gzipped(t, ok))
}

// A body past BodyMax is ErrTooLarge, whatever it holds: the panel answers 413.
func TestReadBoundsTheBody(t *testing.T) {
	body := bundleTar(t, page, file("big.txt", strings.Repeat("x", BodyMax)))
	if _, err := Read(bytes.NewReader(body)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("%v, want ErrTooLarge", err)
	}
	trailing := append(bundleTar(t, page), make([]byte, BodyMax)...)
	if _, err := Read(bytes.NewReader(trailing)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("zeros after the end: %v, want ErrTooLarge", err)
	}
	if b := taken(t, trailing[:BodyMax]); b.SHA256 != sumOf(trailing[:BodyMax]) {
		t.Fatal("BodyMax bytes with zeros after the end: another sha256")
	}
}

// What follows the archive's end, the zeros writers fill their last record with, is in the
// sha256, in a plain tar and after the tar inside a gzip; a tar split over two gzip members
// is one stream.
func TestReadHashesTheTail(t *testing.T) {
	archive := bundleTar(t, page)
	record := append(bytes.Clone(archive), make([]byte, 10*blockSize)...)
	for name, body := range map[string][]byte{
		"zeros":            record,
		"zeros in gzip":    gzipped(t, record),
		"two gzip members": append(gzipped(t, archive[:700]), gzipped(t, archive[700:])...),
	} {
		t.Run(name, func(t *testing.T) {
			if b := taken(t, body); b.SHA256 != sumOf(body) {
				t.Errorf("sha256 %s, want that of the whole body", b.SHA256)
			}
		})
	}
}

// After the archive's end come zeros alone: text, in a plain tar or in gzip, or another
// archive, whose index.html GNU tar's --ignore-zeros would unpack over the first one's,
// refuses the bundle with no value.
func TestReadRefusesDataAfterTheEnd(t *testing.T) {
	archive := bundleTar(t, page)
	for name, body := range map[string][]byte{
		"text":                   append(bytes.Clone(archive), "trailing words"...),
		"text in gzip":           gzipped(t, append(bytes.Clone(archive), "trailing words"...)),
		"a byte after the zeros": append(append(bytes.Clone(archive), make([]byte, 10*blockSize)...), 1),
		"another archive":        append(bytes.Clone(archive), bundleTar(t, file(Entry, "<p>another</p>"))...),
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, body); e.Value != "" {
				t.Errorf("value %q (%s), want none", e.Value, e.Reason)
			}
		})
	}
}

// A body that is no tar, a broken gzip and an archive cut short anywhere are refused: by the
// path of the file cut, or with no value when no entry is at fault.
func TestReadRefusesBrokenArchives(t *testing.T) {
	archive := bundleTar(t, page, file("app.js", strings.Repeat("x", 1000)))
	zipped := gzipped(t, archive)
	broken := bytes.Clone(zipped)
	broken[len(broken)-5] ^= 0xff // the CRC of the member
	for name, c := range map[string]struct {
		body []byte
		want string
	}{
		"empty":                 {nil, ""},
		"text":                  {[]byte("<html>not a tar</html>"), ""},
		"a zip":                 {[]byte("PK\x03\x04 a zip archive, not a tar"), ""},
		"a header's checksum":   {append([]byte{'x'}, archive[1:]...), ""},
		"inside a file":         {archive[:blockSize*3+100], "app.js"},
		"at an entry's border":  {archive[:blockSize*5], ""},
		"in the end blocks":     {archive[:blockSize*6], ""},
		"in a file's padding":   {archive[:blockSize*3+1000+4], ""},
		"a gzip's CRC":          {broken, ""},
		"a gzip cut":            {zipped[:len(zipped)-20], ""},
		"garbage after a gzip":  {append(bytes.Clone(zipped), "garbage"...), ""},
		"a gzip of no tar":      {gzipped(t, []byte("plain text")), ""},
		"a tar in a tar":        {bundleTar(t, file("inner.tar", string(archive))), "inner.tar"},
		"a gzip in a gzip":      {gzipped(t, zipped), ""},
		"a PAX record mangled":  {joined(rawEntry(Entry, page.body), append(sealed(rawHeader("x", tar.TypeXHeader, 5, false)), padded([]byte("junk!"))...)), ""},
		"a header past the end": {append(archive[:len(archive)-blockSize], rawEntry("late.js", "")...), ""},
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, c.body); e.Value != c.want {
				t.Errorf("value %q (%s), want %q", e.Value, e.Reason, c.want)
			}
		})
	}
}

// failingReader fails after the bytes it has.
type failingReader struct{ r io.Reader }

var errLost = errors.New("connection lost")

func (f failingReader) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if errors.Is(err, io.EOF) {
		return n, errLost
	}
	return n, err
}

// A body that cannot be read is no fault of the bundle: the reader's error comes back, not
// an *Error, so the panel does not tell the addon its archive is wrong.
func TestReadPassesTheBodysError(t *testing.T) {
	archive := bundleTar(t, page, file("app.js", strings.Repeat("x", 1000)))
	for name, body := range map[string][]byte{"in a file": archive[:blockSize*3], "past the end": archive} {
		t.Run(name, func(t *testing.T) {
			_, err := Read(failingReader{bytes.NewReader(body)})
			var e *Error
			if !errors.Is(err, errLost) || errors.As(err, &e) {
				t.Fatalf("%v, want the reader's error", err)
			}
		})
	}
}

// A name of the archive may be a mebibyte long (a PAX path, a GNU long name): the value
// carries its start, cut where it says so, rather than the whole of it.
func TestReadCutsALongValue(t *testing.T) {
	name := strings.Repeat("a", 10<<10) + ".js"
	e := refusal(t, bundleTar(t, page, file(name, "")))
	if len(e.Value) != valueMax+len(valueCut) || !strings.HasPrefix(name, e.Value[:valueMax]) || !strings.HasSuffix(e.Value, valueCut) {
		t.Fatalf("value of %d bytes: %.40q…", len(e.Value), e.Value)
	}
}
