package uibundle

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"strconv"
	"testing"
)

// entry is one entry of an archive a test builds with archive/tar.
type entry struct {
	name string
	typ  byte // tar.TypeReg when zero
	body string
	link string
}

func file(name, body string) entry { return entry{name: name, body: body} }

func dir(name string) entry { return entry{name: name, typ: tar.TypeDir} }

// page is the entry a bundle cannot go without.
var page = file(Entry, "<!doctype html><script src=./app.js></script>")

// tarOf is a tar of entries as archive/tar writes it, in format, end blocks included.
func tarOf(t testing.TB, format tar.Format, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o644, Size: int64(len(e.body)), Linkname: e.link, Format: format}
		if typ != tar.TypeReg {
			h.Size = 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatalf("header %q: %v", e.name, err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatalf("body %q: %v", e.name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// bundleTar is a PAX tar of entries.
func bundleTar(t testing.TB, entries ...entry) []byte {
	t.Helper()
	return tarOf(t, tar.FormatPAX, entries...)
}

// gzipped is b in gzip, one member.
func gzipped(t testing.TB, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	if _, err := z.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// storedZip is a zip of one file, stored: its bytes stand in a tar as they are, where a zip
// reader that looks for a zip's end anywhere in a file finds them.
func storedZip(t testing.TB, name, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The raw blocks below make what archive/tar refuses to write: a PAX record that renames
// the next entry, the GNU sparse forms, a global header, headers other writers make.

// rawHeader is a header block of name, type and size with its checksum: ustar, or GNU's
// old form (magic "ustar  ") when gnu is true.
func rawHeader(name string, typ byte, size int64, gnu bool) []byte {
	b := make([]byte, blockSize)
	copy(b[0:100], name)
	for _, f := range []struct{ at, width int }{{100, 8}, {108, 8}, {116, 8}, {136, 12}, {329, 8}, {337, 8}} {
		copy(b[f.at:], fmt.Sprintf("%0*o\x00", f.width-1, 0))
	}
	copy(b[sizeField:], fmt.Sprintf("%011o\x00", size))
	b[typeflagField] = typ
	if gnu {
		copy(b[magicField:], gnuMagic)
	} else {
		copy(b[magicField:], ustarMagic)
	}
	return b
}

// unameField is where a ustar header holds the file's owner, in 32 bytes: a field a test
// fills as another writer would.
const unameField = 265

// with is header b with value written at offset at: a field another writer fills otherwise.
func with(b []byte, at int, value string) []byte {
	copy(b[at:], value)
	return b
}

// paxHeader is a PAX header block ('x') named for name and its records kv.
func paxHeader(name string, kv ...string) []byte {
	return paxData(name, paxRecords(kv...))
}

// paxData is a PAX header block ('x') named for name with records written as they come, not
// necessarily as POSIX has them.
func paxData(name string, records []byte) []byte {
	return paxPadded(name, records, "")
}

// paxPadded is paxData with tail written after the records, in the padding of their last
// block: the header's size covers the records alone.
func paxPadded(name string, records []byte, tail string) []byte {
	data := padded(append(bytes.Clone(records), tail...))
	return append(sealed(rawHeader("PaxHeaders/"+name, tar.TypeXHeader, int64(len(records)), false)), data...)
}

// gnuLong is GNU's header of a long name (tar.TypeGNULongName) or link name
// (tar.TypeGNULongLink) for the next entry, with the ustar magic: readers take it by its type.
func gnuLong(typ byte, name string) []byte {
	data := name + "\x00"
	return append(sealed(rawHeader("././@LongLink", typ, int64(len(data)), false)), padded([]byte(data))...)
}

// sealed sets the header's checksum, after every other field, as tar writers write it.
func sealed(b []byte) []byte {
	return sealedAs(b, "%06o\x00 ")
}

// sealedAs sets the header's checksum, after every other field, in form, which fills the
// field's 8 bytes with the sum: another writer's form.
func sealedAs(b []byte, form string) []byte {
	copy(b[chksumField:chksumFieldEnd], "        ")
	sum := 0
	for _, c := range b {
		sum += int(c)
	}
	copy(b[chksumField:chksumFieldEnd], fmt.Sprintf(form, sum))
	return b
}

// paxRecords is the data of a PAX header: each record's length counts itself.
func paxRecords(kv ...string) []byte {
	var b bytes.Buffer
	for i := 0; i+1 < len(kv); i += 2 {
		rest := " " + kv[i] + "=" + kv[i+1] + "\n"
		n := len(rest) + 1
		for len(strconv.Itoa(n))+len(rest) != n {
			n = len(strconv.Itoa(n)) + len(rest)
		}
		b.WriteString(strconv.Itoa(n) + rest)
	}
	return b.Bytes()
}

// padded is data with zeros up to whole blocks.
func padded(data []byte) []byte {
	return append(data, make([]byte, (blockSize-len(data)%blockSize)%blockSize)...)
}

// rawEntry is the header of a regular file of name and its data, the PAX records kv before
// them when there are any.
func rawEntry(name, body string, kv ...string) []byte {
	var b []byte
	if len(kv) > 0 {
		b = paxHeader(name, kv...)
	}
	b = append(b, sealed(rawHeader(name, tar.TypeReg, int64(len(body)), false))...)
	return append(b, padded([]byte(body))...)
}

// endBlocks are the two zero blocks that end an archive.
func endBlocks() []byte { return make([]byte, 2*blockSize) }

// joined is the archive of parts, end blocks last.
func joined(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return append(b, endBlocks()...)
}

// oldGNUSparse is a file of GNU's old sparse form ('S'): one region of data at offset 0
// that makes up the whole file.
func oldGNUSparse(name, body string) []byte {
	h := rawHeader(name, tar.TypeGNUSparse, int64(len(body)), true)
	copy(h[386:], fmt.Sprintf("%011o\x00", 0))         // the region's offset
	copy(h[398:], fmt.Sprintf("%011o\x00", len(body))) // its length
	copy(h[483:], fmt.Sprintf("%011o\x00", len(body))) // the file's real size
	return append(sealed(h), padded([]byte(body))...)
}
