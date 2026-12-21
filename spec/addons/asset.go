package addonspec

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// The spec asset (§4.5 of the addons v3 spec) is the contract as the marketplace's validators
// of the catalog and the registry read it, addon-spec-<version>.tgz: the files of the contract
// by their paths in spec/addons, and under json/ a JSON copy of each YAML file
// (json/scopes.json, json/official/telegram.json). The marketplace stays on the standard
// library, which reads no YAML (§4.5), so it reads the copies; the YAML files stay so that the
// asset is the contract as committed, as history/3.N is. cmd/addonspec writes it on a tag
// addon-spec-<version>, and addongen keeps its sha256 in AssetSumFile: the job that signs the
// asset runs none of this code and refuses bytes of another sha256.
//
// One contract gives the same bytes on every run and checkout, so anyone can make the asset
// again from its tag and compare it with the published one: the files go in the byte order of
// their paths with the line breaks git keeps (LF), a tar header holds only the path, the size
// and a fixed mode, owner and time, the gzip header has no name and no time, and a JSON copy
// has the keys of each object in byte order. What stays outside the contract is the Go that
// go.mod names (compress/flate, encoding/json) and the YAML module go.sum pins: a change of
// either that changes the bytes shows as a stale AssetSumFile.

const (
	// AssetSumFile is where addongen keeps the sha256 of the asset, as hex and a newline, by its
	// path from the repository root.
	AssetSumFile = "spec/addons/asset.sha256"

	// assetJSONDir holds the JSON copies in the asset.
	assetJSONDir = "json"

	// assetFileMode is every entry's mode: the asset depends on the contract alone, not on the
	// checkout.
	assetFileMode = 0o644
)

// assetModTime is every entry's time, for the same reason as assetFileMode.
var assetModTime = time.Unix(0, 0)

// assetEntry is one file of the asset: its slash path and what it holds.
type assetEntry struct {
	name string
	body []byte
}

// WriteAsset writes the spec asset of the contract to w.
func WriteAsset(w io.Writer) error {
	return writeAsset(w, files)
}

// CheckSnapshot says whether snapshot holds the files of the contract and only them, each as
// git keeps it: history/3.N, which the final asset of 3.N comes with.
func CheckSnapshot(snapshot fs.FS) error {
	return sameFiles(files, snapshot)
}

// writeAsset writes the files of contract and their JSON copies to w as a gzip-compressed tar.
func writeAsset(w io.Writer, contract fs.FS) error {
	entries, err := assetEntries(contract)
	if err != nil {
		return err
	}
	zw, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		if err := writeEntry(tw, e); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}

// assetEntries are the files of contract as git keeps them and the JSON copy of each YAML file
// among them, in the byte order of their paths.
func assetEntries(contract fs.FS) ([]assetEntry, error) {
	names, err := fileNames(contract)
	if err != nil {
		return nil, err
	}
	entries := make([]assetEntry, 0, 2*len(names))
	for _, name := range names {
		body, err := readAsCommitted(contract, name)
		if err != nil {
			return nil, err
		}
		entries = append(entries, assetEntry{name: name, body: body})
		if path.Ext(name) != ".yaml" {
			continue
		}
		copied, err := jsonCopy(body)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		entries = append(entries, assetEntry{name: jsonCopyName(name), body: copied})
	}
	slices.SortFunc(entries, func(a, b assetEntry) int { return strings.Compare(a.name, b.name) })
	return entries, nil
}

// jsonCopyName is where the asset holds the JSON copy of a YAML file: json/<path>.json.
func jsonCopyName(yamlName string) string {
	return path.Join(assetJSONDir, strings.TrimSuffix(yamlName, ".yaml")+".json")
}

// jsonCopy is a YAML file as JSON with the same content: the keys of each object in byte order
// (encoding/json sorts them), two spaces a level and a newline at the end. What JSON has no
// form for, a mapping key that is not a string or a number such as .inf, is refused, so a
// copy never says less than its file.
func jsonCopy(yamlBody []byte) ([]byte, error) {
	var v any
	if err := yaml.Unmarshal(yamlBody, &v); err != nil {
		return nil, err
	}
	if err := stringKeysOnly(v); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// stringKeysOnly refuses a decoded YAML value with a mapping key that is not a string: JSON
// has only string names, and encoding/json would write the key 1 as "1".
func stringKeysOnly(v any) error {
	switch x := v.(type) {
	case map[any]any:
		for k, e := range x {
			if _, ok := k.(string); !ok {
				return fmt.Errorf("the mapping key %v is not a string", k)
			}
			if err := stringKeysOnly(e); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, e := range x {
			if err := stringKeysOnly(e); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range x {
			if err := stringKeysOnly(e); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeEntry writes one file as a plain ustar entry: a PAX record would carry more than needed.
func writeEntry(tw *tar.Writer, e assetEntry) error {
	hdr := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     e.name,
		Size:     int64(len(e.body)),
		Mode:     assetFileMode,
		ModTime:  assetModTime,
		Format:   tar.FormatUSTAR,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("%s: %w", e.name, err)
	}
	_, err := tw.Write(e.body)
	return err
}

// sameFiles says whether snapshot holds the files of contract and only them, each as git
// keeps it.
func sameFiles(contract, snapshot fs.FS) error {
	names, err := fileNames(contract)
	if err != nil {
		return err
	}
	held, err := fileNames(snapshot)
	if err != nil {
		return err
	}
	for _, name := range held {
		if !slices.Contains(names, name) {
			return fmt.Errorf("%s is not a file of the contract", name)
		}
	}
	for _, name := range names {
		want, err := readAsCommitted(contract, name)
		if err != nil {
			return err
		}
		got, err := readAsCommitted(snapshot, name)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("%s differs from the contract", name)
		}
	}
	return nil
}

// fileNames lists the files of fsys by slash path in byte order, whatever order the file
// system lists them in.
func fileNames(fsys fs.FS) ([]string, error) {
	var names []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, p)
		}
		return err
	})
	slices.Sort(names)
	return names, err
}

// readAsCommitted reads a file with the line breaks git keeps: a Windows checkout turns LF
// into CRLF (.gitattributes: text=auto), and the asset must not depend on the checkout.
func readAsCommitted(fsys fs.FS, name string) ([]byte, error) {
	b, err := fs.ReadFile(fsys, name)
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), err
}
