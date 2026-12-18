package uibundle

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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
// sparse, whatever GNU.sparse record it carries.
func TestReadRefusesEntriesOfOtherTypes(t *testing.T) {
	for name, body := range map[string][]byte{
		"a symlink":          bundleTar(t, page, entry{name: "x", typ: tar.TypeSymlink, link: "../../etc/passwd"}),
		"a hard link":        bundleTar(t, page, entry{name: "x", typ: tar.TypeLink, link: Entry}),
		"a character device": bundleTar(t, page, entry{name: "x", typ: tar.TypeChar}),
		"a block device":     bundleTar(t, page, entry{name: "x", typ: tar.TypeBlock}),
		"a FIFO":             bundleTar(t, page, entry{name: "x", typ: tar.TypeFifo}),
		"a contiguous file":  joined(rawEntry(Entry, page.body), sealed(rawHeader("x", tar.TypeCont, 0, false))),
		"GNU's old sparse":   joined(rawEntry(Entry, page.body), oldGNUSparse("x", "hello")),
		"PAX sparse 0.1": joined(rawEntry(Entry, page.body),
			rawEntry("x", "hello", "GNU.sparse.size", "5", "GNU.sparse.numblocks", "1", "GNU.sparse.map", "0,5")),
		"PAX sparse 1.0": joined(rawEntry(Entry, page.body),
			rawEntry("x", string(padded([]byte("1\n0\n5\n")))+"hello", "GNU.sparse.major", "1", "GNU.sparse.minor", "0", "GNU.sparse.realsize", "5")),
		"another GNU.sparse":   joined(rawEntry(Entry, page.body), rawEntry("x", "hello", "GNU.sparse.name", "x")),
		"a global PAX header":  joined(rawEntry(Entry, page.body), sealed(rawHeader("x", tar.TypeXGlobalHeader, 0, false))),
		"a GNU volume header":  joined(rawEntry(Entry, page.body), sealed(rawHeader("x", 'V', 0, true))),
		"an unknown type flag": joined(rawEntry(Entry, page.body), sealed(rawHeader("x", 'Z', 0, false))),
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, body); e.Value != "x" {
				t.Errorf("value %q (%s), want the entry's path", e.Value, e.Reason)
			}
		})
	}
}

// Every path keeps the name rules, a directory's without one "/": an absolute path, the
// segments . and .., an empty segment, a backslash, a letter outside ASCII and a path past
// PathMax refuse the bundle by the path, a name a PAX record or a GNU long name gives too.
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
		"x/" + long + "/../a.js": tarOf(t, tar.FormatGNU, page, file("x/"+long+"/../a.js", "")),
	}
	for want, body := range refused {
		t.Run(want, func(t *testing.T) {
			if e := refusal(t, body); e.Value != want {
				t.Errorf("value %q (%s), want %q", e.Value, e.Reason, want)
			}
		})
	}
	// A name of PathMax bytes, one a PAX record or a GNU long name gives, and a directory
	// whose name is PathMax bytes without its "/" are taken.
	for name, body := range map[string][]byte{
		"PathMax bytes":     bundleTar(t, page, file(long, "")),
		"a PAX path":        joined(rawEntry(Entry, page.body), rawEntry("short.js", "", "path", "deep/"+long[len("deep/"):])),
		"a GNU long name":   tarOf(t, tar.FormatGNU, page, file("deep/"+long[len("deep/"):], "")),
		"a directory's":     bundleTar(t, page, dir(strings.Repeat("d", PathMax)+"/")),
		"a directory bare":  bundleTar(t, page, dir("assets")),
		"dots in segments":  bundleTar(t, page, file("a..b/.c.js", ""), file("-_.x.css", "")),
		"a dot in a folder": bundleTar(t, page, file("v1.2/app.js", "")),
	} {
		t.Run(name, func(t *testing.T) { taken(t, body) })
	}
}

// A path comes once: a file twice, a directory twice and a directory and a file of one name
// refuse the bundle by the path that came again.
func TestReadRefusesRepeats(t *testing.T) {
	for name, c := range map[string]struct {
		body []byte
		want string
	}{
		"a file":                 {bundleTar(t, page, file("a.js", "1"), file("a.js", "2")), "a.js"},
		"the entry":              {bundleTar(t, page, page), Entry},
		"a directory":            {bundleTar(t, page, dir("assets/"), dir("assets/")), "assets/"},
		"a directory, bare":      {bundleTar(t, page, dir("assets/"), dir("assets")), "assets"},
		"a directory then file":  {bundleTar(t, page, dir("assets.js/"), file("assets.js", "")), "assets.js"},
		"a file then directory":  {bundleTar(t, page, file("assets.js", ""), dir("assets.js/")), "assets.js/"},
		"a PAX path over a file": {joined(rawEntry(Entry, page.body), rawEntry("b.js", "", "path", Entry)), Entry},
	} {
		t.Run(name, func(t *testing.T) {
			if e := refusal(t, c.body); e.Value != c.want {
				t.Errorf("value %q (%s), want %q", e.Value, e.Reason, c.want)
			}
		})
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

// What follows the archive's end is in the sha256, zeros or not, in a plain tar and after
// the tar inside a gzip; a tar split over two gzip members is one stream.
func TestReadHashesTheTail(t *testing.T) {
	archive := bundleTar(t, page)
	for name, body := range map[string][]byte{
		"zeros":            append(bytes.Clone(archive), make([]byte, 10*blockSize)...),
		"text":             append(bytes.Clone(archive), "trailing words"...),
		"in gzip":          gzipped(t, append(bytes.Clone(archive), "trailing words"...)),
		"two gzip members": append(gzipped(t, archive[:700]), gzipped(t, archive[700:])...),
	} {
		t.Run(name, func(t *testing.T) {
			if b := taken(t, body); b.SHA256 != sumOf(body) {
				t.Errorf("sha256 %s, want that of the whole body", b.SHA256)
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

// A name of the archive may be a mebibyte long (a GNU long name, a PAX path): the value
// carries its start, cut where it says so, rather than the whole of it.
func TestReadCutsALongValue(t *testing.T) {
	name := strings.Repeat("a", 10<<10) + ".js"
	e := refusal(t, tarOf(t, tar.FormatGNU, page, file(name, "")))
	if len(e.Value) != valueMax+len(valueCut) || !strings.HasPrefix(name, e.Value[:valueMax]) || !strings.HasSuffix(e.Value, valueCut) {
		t.Fatalf("value of %d bytes: %.40q…", len(e.Value), e.Value)
	}
}
