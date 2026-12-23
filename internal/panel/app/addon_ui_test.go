package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The housekeeping deletes the files of the pages' bundles no bundle refers to, in the folder
// of the data directory the uploads write to, an hour after their last write; a younger one
// stays.
func TestMaintainSweepsTheFilesOfBundles(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, func(o *Options) { o.DataDir = dir })
	ui := filepath.Join(dir, addonUIDir)
	if err := os.MkdirAll(ui, 0o750); err != nil {
		t.Fatal(err)
	}
	blob := func(content string, written time.Time) string {
		sum := sha256.Sum256([]byte(content))
		path := filepath.Join(ui, hex.EncodeToString(sum[:]))
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, written, written); err != nil {
			t.Fatal(err)
		}
		return path
	}
	old, young := blob("old", h.clock().Add(-2*time.Hour)), blob("young", h.clock().Add(-time.Minute))

	h.p.maintain(context.Background())

	if _, err := os.Stat(old); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a file nothing refers to, written two hours ago: %v, want it gone", err)
	}
	if _, err := os.Stat(young); err != nil {
		t.Errorf("a file written a minute ago: %v, want it kept", err)
	}
}
