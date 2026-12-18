// Command addonspec packs the addon contract of spec/addons into the spec asset that the
// marketplace's validators of the catalog and the registry read (§4.5 of the addons v3
// spec): addon-spec-<version>.tgz with every YAML file, manifest.schema.json and
// trust/*.schema.json, by their paths in spec/addons.
//
//	go run ./spec/addons/cmd/addonspec -version 3.0-rc.1 -out dist
//
// The version is the contract's addon-api minor (features.yaml): 3.0-rc.N while the
// contract may still change, then 3.0 once, together with its frozen copy
// spec/addons/history/3.0. .github/workflows/addon-spec.yml runs it on a tag
// addon-spec-<version>, then signs and publishes what it writes.
//
// One contract gives the same bytes on every run and checkout, so anyone can make the asset
// again from its tag and compare it with the published one: the files go in the byte order
// of their paths with the line breaks git keeps (LF), a tar header holds only the path, the
// size and a fixed mode, owner and time, and the gzip header has no name and no time. What
// stays outside the contract is compress/flate of the Go that go.mod names.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	addonspec "mikan/spec/addons"
)

// historyDir holds the released contracts, one folder a minor, seen from the repository root.
const historyDir = "spec/addons/history"

// Every entry has the same mode and time: the asset depends on the contract alone, not on the
// checkout or the clock.
var (
	fileMode int64 = 0o644
	modTime        = time.Unix(0, 0)
)

// versionPattern is a version of the asset: an addon-api minor, with -rc.N before its freeze.
var versionPattern = regexp.MustCompile(`^([0-9]+\.[0-9]+)(-rc\.[1-9][0-9]*)?$`)

func main() {
	version := flag.String("version", "", "the asset's version: 3.0-rc.N before the contract is frozen, 3.0 with history/3.0")
	out := flag.String("out", "dist", "directory of addon-spec-<version>.tgz")
	history := flag.String("history", historyDir, "the released contracts, one folder a minor")
	flag.Parse()
	written, err := run(*version, *out, *history)
	if err != nil {
		fmt.Fprintln(os.Stderr, "addonspec:", err)
		os.Exit(1)
	}
	fmt.Println(written)
}

// run writes the asset of version into outDir once the version is checked against the
// contract and history/, and returns its path.
func run(version, outDir, history string) (string, error) {
	c, err := addonspec.Load()
	if err != nil {
		return "", err
	}
	contract := addonspec.Files()
	if err := checkVersion(version, c.Features.AddonAPI, contract, history); err != nil {
		return "", err
	}
	var asset bytes.Buffer
	if err := pack(&asset, contract); err != nil {
		return "", err
	}
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		return "", err
	}
	written := filepath.Join(outDir, "addon-spec-"+version+".tgz")
	return written, os.WriteFile(written, asset.Bytes(), 0o600)
}

// checkVersion says whether the asset of version may come from this contract: the version is
// the contract's addon-api minor; a candidate (-rc.N) only while history/ does not hold that
// minor; the minor itself only once history/ holds it, as the same files.
func checkVersion(version, addonAPI string, contract fs.FS, history string) error {
	m := versionPattern.FindStringSubmatch(version)
	if m == nil {
		return fmt.Errorf("-version %q: want the addon-api minor, with -rc.N before the contract is frozen (3.0-rc.1, 3.0)", version)
	}
	minor, candidate := m[1], m[2] != ""
	if minor != addonAPI {
		return fmt.Errorf("-version %s: the contract is addon-api %s (features.yaml)", version, addonAPI)
	}
	snapshot := filepath.Join(history, minor)
	_, err := os.Stat(snapshot)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	released := err == nil
	switch {
	case candidate && released:
		return fmt.Errorf("-version %s: %s is released (%s), its candidates come before it", version, minor, snapshot)
	case candidate:
		return nil
	case !released:
		return fmt.Errorf("-version %s: the final asset comes with the frozen contract, and %s is missing", version, snapshot)
	}
	return sameFiles(contract, os.DirFS(snapshot), snapshot)
}

// sameFiles says whether snapshot holds the files of the contract and only them, each as git
// keeps it.
func sameFiles(contract, snapshot fs.FS, where string) error {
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
			return fmt.Errorf("%s: %s is not a file of the contract", where, name)
		}
	}
	for _, name := range names {
		want, err := readAsCommitted(contract, name)
		if err != nil {
			return err
		}
		got, err := readAsCommitted(snapshot, name)
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("%s: %s differs from the contract", where, name)
		}
	}
	return nil
}

// pack writes the files of the contract to w as a gzip-compressed tar, in the byte order of
// their paths.
func pack(w io.Writer, contract fs.FS) error {
	names, err := fileNames(contract)
	if err != nil {
		return err
	}
	zw, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(zw)
	for _, name := range names {
		if err := addFile(tw, contract, name); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}

// addFile writes one file as a plain ustar entry: a PAX record would carry more than needed.
func addFile(tw *tar.Writer, contract fs.FS, name string) error {
	body, err := readAsCommitted(contract, name)
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     name,
		Size:     int64(len(body)),
		Mode:     fileMode,
		ModTime:  modTime,
		Format:   tar.FormatUSTAR,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	_, err = tw.Write(body)
	return err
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
