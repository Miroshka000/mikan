// Command addonspec writes the spec asset of the addon contract (addonspec.WriteAsset) that
// the marketplace's validators of the catalog and the registry read (§4.5 of the addons v3
// spec): addon-spec-<version>.tgz with the files of the contract and a JSON copy of each YAML
// file, the same bytes for the same contract.
//
//	go run ./spec/addons/cmd/addonspec -version 3.0-rc.1 -out dist
//
// The version is the contract's addon-api minor (features.yaml): 3.0-rc.N while the
// contract may still change, then 3.0 once, together with its frozen copy
// spec/addons/history/3.0. Run it from the repository root, where -history points by default.
// .github/workflows/addon-spec.yml runs it on a tag addon-spec-<version>, then signs and
// publishes what it writes.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	addonspec "mikan/spec/addons"
)

const (
	// historyDir holds the released contracts, one folder a minor, seen from the repository
	// root.
	historyDir = "spec/addons/history"
	// featuresFile names the contract's minor. It sits next to history/ in spec/addons, so a
	// history folder without it is not the contract's.
	featuresFile = "features.yaml"
)

// versionPattern is a version of the asset: an addon-api minor, with -rc.N before its freeze.
var versionPattern = regexp.MustCompile(`^([0-9]+\.[0-9]+)(-rc\.[1-9][0-9]*)?$`)

func main() {
	version := flag.String("version", "", "the asset's version: 3.0-rc.N before the contract is frozen, 3.0 with history/3.0")
	out := flag.String("out", "dist", "directory of addon-spec-<version>.tgz")
	history := flag.String("history", historyDir, "the released contracts, one folder a minor, in spec/addons")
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
	if err := checkVersion(version, c.Features.AddonAPI, history); err != nil {
		return "", err
	}
	var asset bytes.Buffer
	if err := addonspec.WriteAsset(&asset); err != nil {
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
func checkVersion(version, addonAPI, history string) error {
	m := versionPattern.FindStringSubmatch(version)
	if m == nil {
		return fmt.Errorf("-version %q: want the addon-api minor, with -rc.N before the contract is frozen (3.0-rc.1, 3.0)", version)
	}
	minor, candidate := m[1], m[2] != ""
	if minor != addonAPI {
		return fmt.Errorf("-version %s: the contract is addon-api %s (features.yaml)", version, addonAPI)
	}
	snapshot := filepath.Join(history, minor)
	released, err := isReleased(history, snapshot)
	if err != nil {
		return err
	}
	switch {
	case candidate && released:
		return fmt.Errorf("-version %s: %s is released (%s), its candidates come before it", version, minor, snapshot)
	case candidate:
		return nil
	case !released:
		return fmt.Errorf("-version %s: the final asset comes with the frozen contract, and %s is missing", version, snapshot)
	}
	if err := addonspec.CheckSnapshot(os.DirFS(snapshot)); err != nil {
		return fmt.Errorf("%s: %w", snapshot, err)
	}
	return nil
}

// isReleased says whether history holds snapshot. A missing snapshot reads as a minor not
// released yet, so history must be the folder in spec/addons, next to features.yaml: looked
// for anywhere else, from another directory or by a wrong -history, every minor would read as
// not released and a candidate of a released one would pass. features.yaml is looked for in
// history/.., not in filepath.Dir(history): Dir of "history/" or of "." is that folder itself,
// and a released minor's folder holds a features.yaml of its own.
func isReleased(history, snapshot string) (bool, error) {
	if _, err := os.Stat(filepath.Join(history, "..", featuresFile)); err != nil {
		return false, fmt.Errorf("-history %s is not the history/ of spec/addons, no %s next to it (%w): run from the repository root", history, featuresFile, err)
	}
	_, err := os.Stat(snapshot)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
