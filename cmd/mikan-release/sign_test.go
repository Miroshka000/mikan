package main

import (
	"bytes"
	"compress/gzip"
	"os"
	"strings"
	"testing"

	"mikan/internal/release"
)

// gzipped is body as a gzip stream at the given level.
func gzipped(t *testing.T, body string, level int) []byte {
	t.Helper()
	var b bytes.Buffer
	zw, err := gzip.NewWriterLevel(&b, level)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The spec asset is signed as a release's own manifest.json is: base64 of the signature over
// its exact bytes and a newline, next to it as .sig.
func TestSignWritesTheReleaseSignatureNextToTheArchive(t *testing.T) {
	f := newFixture(t, changelog)
	archive := f.write("addon-spec-3.0-rc.1.tgz", string(gzipped(t, "format: 1\n", gzip.BestCompression)))
	if err := signArchive([]string{"-in", archive}); err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(archive + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(sig), "\n") || strings.Count(string(sig), "\n") != 1 {
		t.Errorf("the signature is not one line: %q", sig)
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := release.Verify(data, string(sig), f.pub); err != nil {
		t.Fatalf("the signature does not verify over the archive: %v", err)
	}
}

// The release key's signature over bytes as they are is what makes a manifest or the release
// index the release's, so this command signs only an archive that no reader of the key takes
// for one: not JSON, which the panel and the installer read, and not one holding the texts
// install.sh reads a manifest's installer and the index's releases by (deflate keeps
// incompressible input as it is, in a stored block).
func TestSignRefusesWhatPassesForAManifestOrTheIndex(t *testing.T) {
	f := newFixture(t, changelog)
	installer := `{"x86_64": {"url": "https://github.com/Miroshka000/mikan/releases/download/v9.9.9/mikan-x86_64",` +
		"\n" + `"sha256" : "` + strings.Repeat("a", 64) + `"}}`
	entry := `{"version":` + "\t" + `"0.5.3.1", "channel": "stable"}`
	for name, c := range map[string]struct {
		body   []byte
		reason string
	}{
		"manifest.json":   {[]byte(`{"version": "9.9.9"}`), "not a gzip archive"},
		"installer.tgz":   {gzipped(t, installer, gzip.NoCompression), "install.sh"},
		"index-entry.tgz": {gzipped(t, entry, gzip.NoCompression), "install.sh"},
		"empty":           {nil, "not a gzip archive"},
		"gzip-magic-only": {[]byte{0x1f}, "not a gzip archive"},
	} {
		path := f.write(name, string(c.body))
		if err := signArchive([]string{"-in", path}); err == nil || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: %v, want a refusal for %q", name, err, c.reason)
		}
		if _, err := os.Stat(path + ".sig"); err == nil {
			t.Errorf("%s: a signature written", name)
		}
	}
	if err := signArchive(nil); err == nil {
		t.Error("signed without an archive")
	}
	two := f.write("two.tgz", string(gzipped(t, "x", gzip.BestCompression)))
	if err := signArchive([]string{"-in", two, two}); err == nil {
		t.Error("signed with an argument more")
	}
}
