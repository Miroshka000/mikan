package uibundle

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// longPath is over ustar's name field, so the writer has to go to PAX or to a prefix.
var longPath = "assets/" + strings.Repeat("chunk-", 20) + "x.js"

func built() fstest.MapFS {
	return fstest.MapFS{
		Entry:             {Data: []byte("<!doctype html>"), Mode: 0o600, ModTime: time.Unix(1700000000, 0)},
		"assets/app.js":   {Data: []byte("console.log(1)"), Mode: 0o755},
		"assets/Logo.SVG": {Data: []byte("<svg/>")},
		"assets/a/b.css":  {Data: bytes.Repeat([]byte("a{}"), 1000)},
		longPath:          {Data: []byte("export {}")},
	}
}

// Two builds of the same files are the same bytes, whatever their times and modes, and the hash is
// the one Read gives.
func TestWriteIsReproducible(t *testing.T) {
	files := built()
	first, b, err := Write(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		f.ModTime, f.Mode = time.Now(), 0o640
	}
	second, _, err := Write(files)
	if err != nil || !bytes.Equal(first, second) {
		t.Errorf("another archive of the same files, %v", err)
	}
	if b.SHA256 != sumOf(first) {
		t.Errorf("sha256 %s, want that of the archive", b.SHA256)
	}
	got := make([]string, len(b.Files))
	for i, f := range b.Files {
		got[i] = f.Path
		if !bytes.Equal(f.Data, files[f.Path].Data) {
			t.Errorf("%s has other bytes", f.Path)
		}
	}
	if want := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
		t.Errorf("files %q, want %q", got, want)
	}
}

// A file no bundle may have refuses the whole by its path.
func TestWriteRefusals(t *testing.T) {
	big := &fstest.MapFile{Data: make([]byte, UnpackedMax/2+1)}
	for value, more := range map[string]fstest.MapFS{
		"assets/._app.js":  {"assets/._app.js": {}},
		"site.webmanifest": {"site.webmanifest": {}},
		"my page.html":     {"my page.html": {}},
		"link.js":          {"link.js": {Data: []byte("app.js"), Mode: fs.ModeSymlink}},
		"assets/app.JS":    {"assets/app.JS": {}},
		valueSize:          {"a.txt": big, "b.txt": big},
	} {
		files := built()
		maps.Copy(files, more)
		_, _, err := Write(files)
		var refused *Error
		if !errors.As(err, &refused) || (refused.Value != value && !strings.EqualFold(refused.Value, value)) {
			t.Errorf("%s: %v", value, err)
		}
	}
	files := built()
	delete(files, Entry)
	var refused *Error
	if _, _, err := Write(files); !errors.As(err, &refused) || refused.Value != Entry {
		t.Errorf("without %s: %v", Entry, err)
	}
}

// The tar readers of people unpack the archive to the files that went into it.
func TestWriteUnpacksEverywhere(t *testing.T) {
	files := built()
	archive, _, err := Write(files)
	if err != nil {
		t.Fatal(err)
	}
	const unpack = "import sys, tarfile; tarfile.open(sys.argv[1]).extractall(sys.argv[2])"
	for name, command := range map[string][]string{
		"tar": {"tar", "-xzf", "ui.tar.gz", "-C", "out"}, "bsdtar": {"bsdtar", "-xzf", "ui.tar.gz", "-C", "out"},
		"python3": {"python3", "-c", unpack, "ui.tar.gz", "out"}, "python": {"python", "-c", unpack, "ui.tar.gz", "out"},
	} {
		t.Run(name, func(t *testing.T) {
			// The Store of Windows puts a python3 into PATH that only offers to install one.
			if exec.Command(command[0], "--version").Run() != nil {
				t.Skip("not on this computer")
			}
			dir := t.TempDir()
			if err := errors.Join(os.WriteFile(filepath.Join(dir, "ui.tar.gz"), archive, 0o600), os.Mkdir(filepath.Join(dir, "out"), 0o700)); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(command[0], command[1:]...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			got := map[string]string{}
			out := os.DirFS(filepath.Join(dir, "out"))
			if err := fs.WalkDir(out, ".", func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				b, err := fs.ReadFile(out, path)
				got[path] = string(b)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{}
			for path, f := range files {
				want[path] = string(f.Data)
			}
			if !maps.Equal(got, want) {
				t.Errorf("unpacked %q, want %q", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
			}
		})
	}
}
