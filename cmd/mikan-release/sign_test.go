package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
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

// specAsset writes body as addon-spec-<version>.tgz in a directory of its own, next to a sum
// file that pins it as spec/addons/asset.sha256 does, and returns both paths.
func specAsset(t *testing.T, version string, body []byte) (asset, sum string) {
	t.Helper()
	dir := t.TempDir()
	asset, sum = filepath.Join(dir, "addon-spec-"+version+".tgz"), filepath.Join(dir, "asset.sha256")
	h := sha256.Sum256(body)
	if err := os.WriteFile(asset, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sum, []byte(hex.EncodeToString(h[:])+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return asset, sum
}

// refused runs sign and wants it to stop with a reason holding want and write no signature.
func refused(t *testing.T, what string, args []string, want string) {
	t.Helper()
	if err := signArchive(args); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %v, want a refusal for %q", what, err, want)
	}
	for i, a := range args {
		if a != "-in" || i+1 == len(args) {
			continue
		}
		if _, err := os.Stat(args[i+1] + ".sig"); err == nil {
			t.Errorf("%s: a signature written", what)
		}
	}
}

// The spec asset is signed in the context of its version: <asset>.sig is base64 of the
// signature over "mikan addon spec <version>\n" and then the asset's exact bytes, and a newline.
// It holds neither over the bytes alone, as a release's own manifest is signed, nor for the
// asset of another version put under that name.
func TestSignNamesTheVersion(t *testing.T) {
	f := newFixture(t, changelog)
	body := gzipped(t, "format: 1\n", gzip.BestCompression)
	asset, sum := specAsset(t, "3.0-rc.1", body)
	if err := signArchive([]string{"-in", asset, "-sum", sum}); err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(asset + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(sig), "\n") || strings.Count(string(sig), "\n") != 1 {
		t.Errorf("the signature is not one line: %q", sig)
	}
	if err := release.VerifyIn("mikan addon spec 3.0-rc.1\n", body, string(sig), f.pub); err != nil {
		t.Fatalf("the signature does not verify in its context: %v", err)
	}
	for _, context := range []string{"", "mikan addon spec 3.0-rc.2\n", "mikan addon spec 3.0\n"} {
		if release.VerifyIn(context, body, string(sig), f.pub) == nil {
			t.Errorf("the signature holds in the context %q", context)
		}
	}
}

// The job that signs runs none of the contract's code and takes the asset from the job that
// built it, so only the bytes the checkout pins are signed, and only under a name that is a
// version of the asset.
func TestSignTakesOnlyThePinnedAsset(t *testing.T) {
	newFixture(t, changelog)
	asset, sum := specAsset(t, "3.0-rc.1", gzipped(t, "format: 1\n", gzip.BestCompression))
	other, _ := specAsset(t, "3.0-rc.1", gzipped(t, "format: 2\n", gzip.BestCompression))
	refused(t, "other bytes", []string{"-in", other, "-sum", sum}, "pins")
	junk := filepath.Join(t.TempDir(), "junk.sha256")
	if err := os.WriteFile(junk, []byte("sha256:"+strings.Repeat("a", 64)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused(t, "a sum file without a sum", []string{"-in", asset, "-sum", junk}, "no sha256")
	refused(t, "no sum file", []string{"-in", asset, "-sum", filepath.Join(t.TempDir(), "missing")}, "missing")
	for _, name := range []string{"addon-spec-3.0-rc.01.tgz", "addon-spec-3.0.tar.gz", "addon-spec-.tgz", "spec-3.0.tgz", "addon-spec-3.0-rc.1.tgz.sig"} {
		renamed := filepath.Join(t.TempDir(), name)
		if err := os.Rename(asset, renamed); err != nil {
			t.Fatal(err)
		}
		refused(t, name, []string{"-in", renamed, "-sum", sum}, "want addon-spec-<version>.tgz")
		asset = renamed
	}
	refused(t, "no -sum", []string{"-in", asset}, "usage")
	refused(t, "no -in", []string{"-sum", sum}, "usage")
	refused(t, "an argument more", []string{"-in", asset, "-sum", sum, asset}, "usage")
}

// The release key's signature over bytes as they are makes a manifest or the release index
// the release's, and install.sh checks no JSON: it finds a field by its name after dropping
// spaces and line breaks (tr), NUL (bash) and, in a UTF-8 locale, Unicode spaces it takes for
// blanks (sed [[:blank:]]). So whatever stands next to a field name, a message holding one
// once the bytes outside printable ASCII are dropped is not signed. Deflate keeps
// incompressible input as it is, in a stored block, as these cases do.
func TestSignRefusesWhatInstallShReadsAsAManifestOrTheIndex(t *testing.T) {
	newFixture(t, changelog)
	sha := strings.Repeat("a", 64)
	url := `"url":"https://github.com/Miroshka000/mikan/releases/download/v9.9.9/mikan-x86_64",`
	for name, body := range map[string]string{
		"spaces and a line break":   `{"x86_64": {` + url + "\n" + `"sha256" : "` + sha + `"}}`,
		"a tab":                     `{"version":` + "\t" + `"0.5.3.1", "channel": "stable"}`,
		"NUL after the name":        `{"x86_64":{` + url + `"sha256"` + "\x00" + `:"` + sha + `"}}`,
		"NUL inside the name":       `{"x86_64":{` + url + `"sha` + "\x00" + `256":"` + sha + `"}}`,
		"U+3000 after the name":     `{"version"` + "\u3000" + `:"9.9.9","channel":"stable"}{`,
		"U+2000 after the name":     `{"version"` + "\u2000" + `:"1.2.3","channel":"stable"}`,
		"U+1680 before the value":   `{"version":` + "\u1680" + `"1.2.3","channel":"stable"}`,
		"a blank of another locale": `{"version"` + "\x81\x40" + `:"1.2.3","channel":"stable"}`,
		"a field name alone":        `"sha256"`,
	} {
		asset, sum := specAsset(t, "3.0-rc.1", gzipped(t, body, gzip.NoCompression))
		refused(t, name, []string{"-in", asset, "-sum", sum}, "install.sh")
	}
}
