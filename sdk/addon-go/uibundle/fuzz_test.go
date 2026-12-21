package uibundle

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// Whatever the body, Read does not panic and refuses with an *Error, a bytes.Reader having
// nothing else to fail with; what it takes keeps every rule and the sha256 of the body.
func FuzzRead(f *testing.F) {
	plain := bundleTar(f, dir("assets/"), page, file("assets/app.js", "console.log(1)"))
	flagged, flaggedTail := gzipped(f, plain), gzipped(f, plain[700:])
	flagged[gzipFlagsAt] |= 0x20
	flaggedTail[gzipFlagsAt] |= 0x40
	mtime := paxRecords("mtime", "0")
	uuencoded := append(sealed(rawHeader("begin 644 a\nM'XL(\n`\nend\n", tar.TypeXHeader, int64(len(mtime)), false)), padded(mtime)...)
	for _, seed := range [][]byte{
		plain,
		gzipped(f, plain),
		tarOf(f, tar.FormatGNU, page, file("deep/"+string(bytes.Repeat([]byte("a"), 120))+".js", "x")),
		joined(rawEntry(Entry, page.body), rawEntry("evil.js", "x", "path", "../evil.js")),
		joined(rawEntry(Entry, page.body), oldGNUSparse("x", "hello")),
		bundleTar(f, page, entry{name: "x", typ: tar.TypeSymlink, link: Entry}),
		append(bytes.Clone(plain), "tail"...),
		append(bytes.Clone(plain), plain...),
		plain[:len(plain)-blockSize],
		joined(paxHeader("a.js", "path", "a.js"), rawEntry("b.js", "x", "path", Entry)),
		joined(gnuLong(tar.TypeGNULongName, Entry), rawEntry("b.js", "x", "path", "a.js")),
		joined(sealed(rawHeader("x/", '\x00', blockSize, false)), rawEntry(Entry, page.body)),
		bundleTar(f, page, file("App.js", "1"), file("app.js/x.js", "2"), dir("assets/")),
		joined(rawEntry(Entry, page.body), rawEntry("x.js", "x", "linkpath", Entry, "size", "+1")),
		joined(rawEntry(Entry, page.body), paxData("x.js", []byte("+16 path=app.js\n")), rawEntry("x.js", "x")),
		joined(rawEntry(Entry, page.body), paxData("x.js", []byte("16  path=app.js\n")), rawEntry("x.js", "x")),
		joined(rawEntry(Entry, page.body), paxHeader("x.js", strings.Repeat("k", paxKeyMax+1), "1", "path", "app.js"), rawEntry("x.js", "x")),
		joined(rawEntry(Entry, page.body), sealed(with(rawHeader("notes.txt", tar.TypeReg, 0, false), sizeField, "\x000000002000\x00")), rawEntry("app.js", "x")),
		joined(rawEntry(Entry, page.body), paxPadded("x.js", paxRecords("path", "x.js"), string(paxRecords("path", "app.js"))), rawEntry("x.js", "x")),
		joined(rawEntry(Entry, page.body), sealedAs(rawHeader("app.js", tar.TypeReg, 0, false), "%06o\x00x")),
		joined(rawEntry(Entry, page.body), sealed(with(rawHeader("app.js", tar.TypeReg, 0, false), uidField, "\x81\x00\x00\x00\x00\x00\x00\x00"))),
		joined(uuencoded, rawEntry(Entry, page.body)),
		joined(sealed(with(rawHeader("app.js", tar.TypeReg, 0, false), modeField, "000644\x00X")), rawEntry(Entry, page.body)),
		joined(sealed(with(rawHeader("app.js", tar.TypeReg, 0, false), linknameField, "\nbegin 644 a\n")), rawEntry(Entry, page.body)),
		flagged,
		append(gzipped(f, plain[:700]), flaggedTail...),
		joined(rawEntry(Entry, page.body), rawEntry("app.js", "x", "size", "01")),
		bundleTar(f, page, file("._app.js", "x")),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		b, err := Read(bytes.NewReader(body))
		if err != nil {
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("refused by %v, want an *Error", err)
			}
			return
		}
		checkTaken(t, body, b)
	})
}

// checkTaken holds a bundle Read took from body to the rules.
func checkTaken(t *testing.T, body []byte, b *Bundle) {
	t.Helper()
	if b.SHA256 != sumOf(body) {
		t.Fatalf("sha256 %s, not that of the body", b.SHA256)
	}
	if len(b.Files) > FilesMax || b.Size > UnpackedMax {
		t.Fatalf("%d files of %d bytes", len(b.Files), b.Size)
	}
	checkPaths(t, b.Files)
	size, entry := int64(0), false
	for _, f := range b.Files {
		if ct, ok := typeOf(f.Path); !ok || ct != f.ContentType {
			t.Fatalf("%q of type %q", f.Path, f.ContentType)
		}
		sum := sha256.Sum256(f.Data)
		if f.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("%q: sha256 %s, not that of its data", f.Path, f.SHA256)
		}
		size += int64(len(f.Data))
		entry = entry || f.Path == Entry
	}
	if size != b.Size || !entry {
		t.Fatalf("size %d of %d counted, entry %t", b.Size, size, entry)
	}
}

// checkPaths holds the paths of files taken to the name rules, each path to one file in any
// case of its letters and no file's path to a folder of another path.
func checkPaths(t *testing.T, files []File) {
	t.Helper()
	seen := map[string]bool{} // the paths in lower case
	for _, f := range files {
		key := strings.ToLower(f.Path)
		if _, ok := cleanPath(f.Path, false); !ok || seen[key] {
			t.Fatalf("path %q taken", f.Path)
		}
		seen[key] = true
	}
	for key := range seen {
		for i := range len(key) {
			if key[i] == pathSeparator[0] && seen[key[:i]] {
				t.Fatalf("the file %q taken as a folder of %q", key[:i], key)
			}
		}
	}
}
