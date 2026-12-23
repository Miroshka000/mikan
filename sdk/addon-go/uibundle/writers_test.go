package uibundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// writersDir holds one small Vite-like tree as each writer the contract names packs it, in
// gzip as the writer makes it: GNU tar 1.35 with --format=pax, bsdtar 3.8.9 as it is, git
// archive of a tree, and Python 3.13's tarfile in PAX and USTAR. A file name longer than
// ustar's name field makes bsdtar and git write a PAX header too; Python's USTAR leaves that
// file out, as it cannot write it.
const writersDir = "testdata/writers"

// The archives of every writer the contract names are taken, in gzip as the writer made them
// and as the plain tar inside, with every regular file archive/tar reads in them.
func TestReadTakesWhatWritersWrite(t *testing.T) {
	archives, err := filepath.Glob(filepath.Join(writersDir, "*.tgz"))
	if err != nil || len(archives) == 0 {
		t.Fatalf("no archives in %s: %v", writersDir, err)
	}
	for _, path := range archives {
		zipped, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		plain := gunzipped(t, zipped)
		want := regularFiles(t, plain)
		for format, body := range map[string][]byte{"tar in gzip": zipped, "tar": plain} {
			t.Run(filepath.Base(path)+", "+format, func(t *testing.T) {
				b := taken(t, body)
				got := make([]string, len(b.Files))
				for i, f := range b.Files {
					got[i] = f.Path
				}
				if !slices.Equal(got, want) {
					t.Errorf("files %q, want %q", got, want)
				}
			})
		}
	}
}

// gunzipped is what the gzip b unpacks to.
func gunzipped(t *testing.T, b []byte) []byte {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

// regularFiles are the names of the regular files archive/tar reads in the tar b, in order.
func regularFiles(t *testing.T, b []byte) []string {
	t.Helper()
	var names []string
	tr := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			names = append(names, h.Name)
		}
	}
}
