package v3trust_test

import (
	"bytes"
	"flag"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

var update = flag.Bool("update", false, "write testdata/addons-v3/chains anew")

// chainsDir is testdata/addons-v3/chains, which the host's tests read too.
var chainsDir = filepath.Join("..", "..", "..", "..", "testdata", "addons-v3", "chains")

// The committed fixtures are what their generator writes, byte for byte: a line ending a checkout
// turned over would break every hash and signature in them.
func TestFixturesAreCurrent(t *testing.T) {
	want := v3trusttest.FixtureFiles()
	if *update {
		writeFixtures(t, want)
	}
	have := readFixtures(t)
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if !bytes.Equal(have[name], want[name]) {
			t.Errorf("%s is stale: run go test ./internal/panel/addons/v3trust -run TestFixturesAreCurrent -update", name)
		}
	}
	for name := range have {
		if _, known := want[name]; !known {
			t.Errorf("%s is no file of the fixtures", name)
		}
	}
}

func readFixtures(t *testing.T) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(chainsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, err := filepath.Rel(chainsDir, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(name)], err = os.ReadFile(path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// writeFixtures writes the files and deletes those the fixtures no longer have.
func writeFixtures(t *testing.T, files map[string][]byte) {
	t.Helper()
	if _, err := os.Stat(chainsDir); err == nil {
		for name := range readFixtures(t) {
			if _, kept := files[name]; kept {
				continue
			}
			if err := os.Remove(filepath.Join(chainsDir, filepath.FromSlash(name))); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, body := range files {
		path := filepath.Join(chainsDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Every file of a release is one its documents name, so nothing in the fixtures goes unread.
func TestFixturesHaveNoStrayFiles(t *testing.T) {
	for name, r := range releases() {
		named := map[string]bool{v3trusttest.RootFile: true}
		if r.Timestamp.Key != nil {
			named[v3trusttest.TimestampFile] = true
		}
		for _, doc := range r.Index(t, now).Docs {
			named[doc.Entry.Doc] = true
			if doc.PublisherDoc != "" {
				named[doc.PublisherDoc] = true
			}
			for _, v := range doc.Versions {
				named[v3trust.ManifestFile(v.ManifestSHA256)] = true
			}
		}
		for file := range r.Files() {
			if !named[strings.TrimSuffix(file, v3trust.SignatureSuffix)] {
				t.Errorf("%s: %s is named by no document", name, file)
			}
		}
	}
}
