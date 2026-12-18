package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	addonspec "mikan/spec/addons"
)

// specRoot is spec/addons seen from this package's directory.
const specRoot = "../.."

// contractMinor is the addon-api minor the contract describes (features.yaml).
func contractMinor(t *testing.T) string {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c.Features.AddonAPI
}

// Two runs over one contract write the same bytes: the asset is made again from its tag and
// compared with the published one.
func TestTwoRunsWriteTheSameBytes(t *testing.T) {
	version := contractMinor(t) + "-rc.1"
	var assets [][]byte
	for range 2 {
		out := t.TempDir()
		written, err := run(version, out, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(out, "addon-spec-"+version+".tgz"); written != want {
			t.Fatalf("wrote %s, want %s", written, want)
		}
		b, err := os.ReadFile(written)
		if err != nil {
			t.Fatal(err)
		}
		assets = append(assets, b)
	}
	if !bytes.Equal(assets[0], assets[1]) {
		t.Fatal("two runs over one contract wrote different bytes")
	}
}

// The asset holds the contract and nothing else: every YAML file of spec/addons outside
// history/ and cmd/, manifest.schema.json and trust/*.schema.json, by their paths and with
// what git keeps in them; and it loads as a contract.
func TestAssetHoldsExactlyTheContract(t *testing.T) {
	var asset bytes.Buffer
	if err := pack(&asset, addonspec.Files()); err != nil {
		t.Fatal(err)
	}
	got, want := unpack(t, asset.Bytes()), contractOnDisk(t)
	for _, name := range slices.Sorted(maps.Keys(want)) {
		body, ok := got[name]
		switch {
		case !ok:
			t.Errorf("%s of spec/addons is not in the asset", name)
		case !bytes.Equal(body, want[name]):
			t.Errorf("%s in the asset differs from spec/addons", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[name]; !ok {
			t.Errorf("%s in the asset is not a file of the contract", name)
		}
	}
	fsys := fstest.MapFS{}
	for name, body := range got {
		fsys[name] = &fstest.MapFile{Data: body}
	}
	if _, err := addonspec.LoadFS(fsys); err != nil {
		t.Fatalf("the asset does not load as a contract: %v", err)
	}
}

// A checkout that turns LF into CRLF (Windows, text=auto) packs the same asset: it holds the
// files as git keeps them.
func TestCheckoutLineBreaksDoNotChangeTheAsset(t *testing.T) {
	lf := fstest.MapFS{
		"scopes.yaml":                 {Data: []byte("format: 1\nscopes: {}\n")},
		"trust/addon_doc.schema.json": {Data: []byte("{\n  \"type\": \"object\"\n}\n")},
	}
	crlf := fstest.MapFS{}
	for name, f := range lf {
		crlf[name] = &fstest.MapFile{Data: bytes.ReplaceAll(f.Data, []byte("\n"), []byte("\r\n"))}
	}
	var a, b bytes.Buffer
	if err := pack(&a, lf); err != nil {
		t.Fatal(err)
	}
	if err := pack(&b, crlf); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("a CRLF checkout packs other bytes than an LF one")
	}
}

// A version is the contract's own addon-api minor, with -rc.N while history/ does not hold
// that minor; anything else is refused before anything is written.
func TestVersionIsTheContractsMinor(t *testing.T) {
	minor, contract, history := contractMinor(t), addonspec.Files(), t.TempDir()
	for _, v := range []string{minor + "-rc.1", minor + "-rc.12"} {
		if err := checkVersion(v, minor, contract, history); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	for _, v := range []string{
		"", minor, "v" + minor, minor + ".1", minor + "-rc", minor + "-rc.0", minor + "-rc.01",
		minor + "-beta.1", minor + "-rc.1 ", "99.0-rc.1", strings.SplitN(minor, ".", 2)[0],
	} {
		if err := checkVersion(v, minor, contract, history); err == nil {
			t.Errorf("version %q accepted", v)
		}
	}
	out := t.TempDir()
	if _, err := run("99.0-rc.1", out, history); err == nil {
		t.Error("run took a version of another contract")
	}
	if written, _ := os.ReadDir(out); len(written) != 0 {
		t.Errorf("a refused version wrote %v", written)
	}
}

// The final asset of a minor is the frozen contract: it comes only with history/<minor>,
// which must hold the files of the contract and only them, and that minor takes no more
// candidates.
func TestFinalVersionIsItsSnapshot(t *testing.T) {
	minor, contract, history := contractMinor(t), addonspec.Files(), t.TempDir()
	snapshot := filepath.Join(history, minor)
	copyContract(t, snapshot)
	if _, err := run(minor, t.TempDir(), history); err != nil {
		t.Fatalf("the final asset with its snapshot: %v", err)
	}
	if err := checkVersion(minor+"-rc.2", minor, contract, history); err == nil {
		t.Error("a candidate of a released minor accepted")
	}
	for name, edit := range map[string]func() error{
		"a file changed": func() error { return appendTo(filepath.Join(snapshot, "scopes.yaml"), "# later\n") },
		"a file missing": func() error { return os.Remove(filepath.Join(snapshot, "trust", "addon_doc.schema.json")) },
		"a file more":    func() error { return appendTo(filepath.Join(snapshot, "notes.yaml"), "x: 1\n") },
	} {
		copyContract(t, snapshot)
		if err := edit(); err != nil {
			t.Fatal(err)
		}
		if err := checkVersion(minor, minor, contract, history); err == nil {
			t.Errorf("%s: the final asset accepted", name)
		}
	}
}

// unpack reads the asset as a client does and checks on the way that nothing but the paths,
// the sizes and the contents depends on where and when it was made.
func unpack(t *testing.T, asset []byte) map[string][]byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(asset))
	if err != nil {
		t.Fatal(err)
	}
	if zr.Name != "" || zr.Comment != "" || !zr.ModTime.IsZero() || zr.Extra != nil || zr.OS != 255 {
		t.Errorf("the gzip header carries more than the data: %+v", zr.Header)
	}
	tr := tar.NewReader(zr)
	out := map[string][]byte{}
	var names []string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		checkHeader(t, hdr)
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, hdr.Name)
		out[hdr.Name] = body
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Errorf("entries are not in the byte order of their paths: %s before %s", names[i-1], names[i])
		}
	}
	return out
}

// checkHeader holds an entry to a regular file with fixed mode, owner and time.
func checkHeader(t *testing.T, hdr *tar.Header) {
	t.Helper()
	fixed := hdr.Typeflag == tar.TypeReg && hdr.Mode == 0o644 && hdr.Uid == 0 && hdr.Gid == 0 &&
		hdr.Uname == "" && hdr.Gname == "" && hdr.ModTime.Equal(time.Unix(0, 0)) &&
		hdr.AccessTime.IsZero() && hdr.ChangeTime.IsZero() && len(hdr.PAXRecords) == 0
	if !fixed {
		t.Errorf("%s: the header carries more than the path and the size: %+v", hdr.Name, hdr)
	}
}

// contractOnDisk reads what spec/addons holds of the contract, by slash path, with the line
// breaks git keeps.
func contractOnDisk(t *testing.T) map[string][]byte {
	t.Helper()
	root := os.DirFS(specRoot)
	out := map[string][]byte{}
	err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (p == "history" || p == "cmd") {
			return fs.SkipDir
		}
		if d.IsDir() || !contractFile(p) {
			return nil
		}
		b, err := fs.ReadFile(root, p)
		out[p] = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatalf("no contract files in %s", specRoot)
	}
	return out
}

func contractFile(p string) bool {
	if path.Ext(p) == ".yaml" || p == "manifest.schema.json" {
		return true
	}
	trust, _ := path.Match("trust/*.schema.json", p)
	return trust
}

// copyContract makes dir a fresh snapshot of the contract, as the release PR of a minor does.
func copyContract(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(dir, addonspec.Files()); err != nil {
		t.Fatal(err)
	}
}

func appendTo(name, text string) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}
