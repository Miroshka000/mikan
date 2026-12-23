package bundle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func manifestWith(t *testing.T, bundle string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../examples/holder-bot/" + ManifestFile)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if bundle != "" {
		m["contributes"].(map[string]any)["ui"] = map[string]any{"bundle": bundle,
			"pages": []any{map[string]any{"id": "main", "title": map[string]any{"ru": "Главная", "en": "Main"}}}}
	}
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRead(t *testing.T) {
	archive := []byte("the archive")
	sum := sha256.Sum256(archive)
	own := "sha256:" + hex.EncodeToString(sum[:])
	for _, c := range []struct {
		name, bundle string
		archive      []byte
		fault        string
	}{
		{"its own", own, archive, ""},
		{"no pages", "", nil, ""},
		{"another", "sha256:" + strings.Repeat("0", 64), archive, "mikan-addon pack"},
		{"none beside", own, nil, "is not beside the program"},
	} {
		dir := fstest.MapFS{ManifestFile: {Data: manifestWith(t, c.bundle)}}
		if c.archive != nil {
			dir[ArchiveFile] = &fstest.MapFile{Data: c.archive}
		}
		m, err := ReadManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		b, err := Read(dir, m)
		switch {
		case c.fault != "":
			if err == nil || !strings.Contains(err.Error(), c.fault) {
				t.Errorf("%s: %v", c.name, err)
			}
		case err != nil || (b != nil) != (c.bundle != "") || (b != nil && b.SHA256 != own):
			t.Errorf("%s: %v %v", c.name, b, err)
		}
	}
	if _, err := ReadManifest(fstest.MapFS{}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no manifest: %v", err)
	}
}
