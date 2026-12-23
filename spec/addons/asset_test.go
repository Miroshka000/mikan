package addonspec

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"go.yaml.in/yaml/v3"
)

// The asset holds the contract, the JSON copies of its YAML files and nothing else: every YAML
// file of spec/addons outside history/ and cmd/, manifest.schema.json and trust/*.schema.json,
// by their paths and with what git keeps in them, and json/<path>.json for each YAML file,
// which encoding/json reads, as the marketplace does, into what the YAML file holds. The
// contract part loads as a contract.
func TestAssetHoldsTheContractAndItsJSONCopies(t *testing.T) {
	var asset bytes.Buffer
	if err := WriteAsset(&asset); err != nil {
		t.Fatal(err)
	}
	got, want := unpackAsset(t, asset.Bytes()), contractOnDisk(t)
	contract := fstest.MapFS{}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		body, ok := got[name]
		switch {
		case !ok:
			t.Errorf("%s of spec/addons is not in the asset", name)
			continue
		case !bytes.Equal(body, want[name]):
			t.Errorf("%s in the asset differs from spec/addons", name)
		}
		contract[name] = &fstest.MapFile{Data: body}
		if path.Ext(name) == ".yaml" {
			checkJSONCopy(t, name, body, got[jsonCopyName(name)])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[name]; !ok && !isJSONCopyOf(name, want) {
			t.Errorf("%s in the asset is neither a file of the contract nor a JSON copy of one", name)
		}
	}
	if _, err := LoadFS(contract); err != nil {
		t.Fatalf("the asset does not load as a contract: %v", err)
	}
}

// A checkout that turns LF into CRLF (Windows, text=auto) packs the same asset: it holds the
// files as git keeps them, and the JSON copies are made from those.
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
	if err := writeAsset(&a, lf); err != nil {
		t.Fatal(err)
	}
	if err := writeAsset(&b, crlf); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("a CRLF checkout packs other bytes than an LF one")
	}
}

// A JSON copy is the same content in one form: keys in byte order, two spaces a level, text as
// it is (< and & not escaped for HTML), a newline at the end. What JSON cannot hold is refused,
// not dropped.
func TestJSONCopy(t *testing.T) {
	got, err := jsonCopy([]byte("# a comment\nb: <x> & y\na:\n  - 1\n  - 0.5\n  - true\n  - null\nc: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"a\": [\n    1,\n    0.5,\n    true,\n    null\n  ],\n  \"b\": \"<x> & y\",\n  \"c\": {}\n}\n"
	if string(got) != want {
		t.Errorf("jsonCopy:\n%s\nwant:\n%s", got, want)
	}
	for name, body := range map[string]string{
		"a key that is not a string": "1: one\n",
		"a nested key that is true":  "a:\n  - b: 1\n    true: x\n",
		"a key that is null":         "~: x\n",
		"a key that is a list":       "? [a, b]\n: x\n",
		"infinity":                   "x: .inf\n",
		"not a number":               "x: .nan\n",
		"broken YAML":                "a: [1\n",
		"a repeated key":             "a: 1\na: 2\n",
	} {
		if b, err := jsonCopy([]byte(body)); err == nil {
			t.Errorf("%s: copied as %s", name, b)
		}
	}
	if got := jsonCopyName("official/telegram.yaml"); got != "json/official/telegram.json" {
		t.Errorf("jsonCopyName: %s", got)
	}
}

// checkJSONCopy compares a JSON copy, read with encoding/json, with its YAML file read with the
// YAML decoder; encoding/json reads every number as float64.
func checkJSONCopy(t *testing.T, name string, yamlBody, copied []byte) {
	t.Helper()
	if copied == nil {
		t.Errorf("%s has no JSON copy %s in the asset", name, jsonCopyName(name))
		return
	}
	var fromYAML, fromJSON any
	if err := yaml.Unmarshal(yamlBody, &fromYAML); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if err := json.Unmarshal(copied, &fromJSON); err != nil {
		t.Errorf("%s: %v", jsonCopyName(name), err)
		return
	}
	if !reflect.DeepEqual(asJSONNumbers(fromYAML), fromJSON) {
		t.Errorf("%s does not hold what %s holds", jsonCopyName(name), name)
	}
}

// asJSONNumbers is a decoded YAML value with its numbers as float64.
func asJSONNumbers(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = asJSONNumbers(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = asJSONNumbers(e)
		}
		return out
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case uint64:
		return float64(x)
	}
	return v
}

func isJSONCopyOf(name string, contract map[string][]byte) bool {
	for source := range contract {
		if path.Ext(source) == ".yaml" && jsonCopyName(source) == name {
			return true
		}
	}
	return false
}

// unpackAsset reads the asset as a client does and checks on the way that nothing but the
// paths, the sizes and the contents depends on where and when it was made.
func unpackAsset(t *testing.T, asset []byte) map[string][]byte {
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
		checkAssetHeader(t, hdr)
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

// checkAssetHeader holds an entry to a regular file with fixed mode, owner and time.
func checkAssetHeader(t *testing.T, hdr *tar.Header) {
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
	root := os.DirFS(".")
	out := map[string][]byte{}
	err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (p == "history" || p == "cmd") {
			return fs.SkipDir
		}
		if d.IsDir() || !isContractFile(p) {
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
		t.Fatal("no contract files in spec/addons")
	}
	return out
}

func isContractFile(p string) bool {
	if path.Ext(p) == ".yaml" || p == manifestSchemaFile {
		return true
	}
	trust, _ := path.Match("trust/*.schema.json", p)
	return trust
}
