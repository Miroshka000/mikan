package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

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
	var direct bytes.Buffer
	if err := addonspec.WriteAsset(&direct); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(assets[0], direct.Bytes()) {
		t.Fatal("the command wrote other bytes than addonspec.WriteAsset, which addongen sums")
	}
}

// A version is the contract's own addon-api minor, with -rc.N while history/ does not hold
// that minor; anything else is refused before anything is written.
func TestVersionIsTheContractsMinor(t *testing.T) {
	minor, history := contractMinor(t), t.TempDir()
	for _, v := range []string{minor + "-rc.1", minor + "-rc.12"} {
		if err := checkVersion(v, minor, history); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	for _, v := range []string{
		"", minor, "v" + minor, minor + ".1", minor + "-rc", minor + "-rc.0", minor + "-rc.01",
		minor + "-beta.1", minor + "-rc.1 ", "99.0-rc.1", strings.SplitN(minor, ".", 2)[0],
	} {
		if err := checkVersion(v, minor, history); err == nil {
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
	minor, history := contractMinor(t), t.TempDir()
	snapshot := filepath.Join(history, minor)
	copyContract(t, snapshot)
	if _, err := run(minor, t.TempDir(), history); err != nil {
		t.Fatalf("the final asset with its snapshot: %v", err)
	}
	if err := checkVersion(minor+"-rc.2", minor, history); err == nil {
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
		if err := checkVersion(minor, minor, history); err == nil {
			t.Errorf("%s: the final asset accepted", name)
		}
	}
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
