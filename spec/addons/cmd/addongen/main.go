// Command addongen writes the code generated from the addon contract in spec/addons: the
// shared decision tables of sdk/addon-go/addonauth, the signing contexts of
// sdk/addon-go/addontrust, the schema of the manifest as the rules of sdk/addon-go/manifest,
// the rules of a page bundle of sdk/addon-go/uibundle, the panel's internal/panel/addons/spec
// and internal/panel/addons/v3host, internal/egress of the panel and the egress proxy, the
// admin's web/src/gen/addons.ts, the bridge of an addon's page for the admin panel and for
// sdk/addon-ui, the clients of the addon SDKs (sdk/addon-go/api, events and bot,
// sdk/addon-typescript/src/gen and sdk/addon-python/mikan_addon/gen), the host's
// installer/src/addon/gen.rs and the sha256 of the spec asset in spec/addons/asset.sha256.
//
//	go run ./spec/addons/cmd/addongen
//
// Run it from the repository root after any change in spec/addons; the test of this
// package fails while a committed file differs from what it writes. The clients follow
// web/src/api/openapi.json too, which the panel marks by the tables written here: after an
// operation of addons is added or changed, run this, then go run ./cmd/mikan openapi, then this
// again.
package main

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	addonspec "mikan/spec/addons"
)

// target renders the files of one consumer, by slash path relative to the repository root.
type target struct {
	name   string
	render func(*addonspec.Contract) (map[string][]byte, error)
}

// targets are registered by the target_*.go files of this package, one file a consumer, so
// adding a consumer touches no shared code.
var targets []target

func register(t target) { targets = append(targets, t) }

func main() {
	root := flag.String("root", ".", "repository root")
	flag.Parse()
	if err := run(*root); err != nil {
		fmt.Fprintln(os.Stderr, "addongen:", err)
		os.Exit(1)
	}
}

func run(root string) error {
	files, err := generate()
	if err != nil {
		return err
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(full, files[p], 0o600); err != nil {
			return err
		}
	}
	return nil
}

// generate renders every target. Two targets writing one path is a bug of the generator.
func generate() (map[string][]byte, error) {
	c, err := addonspec.Load()
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, t := range targets {
		files, err := t.render(c)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t.name, err)
		}
		for p, b := range files {
			if _, dup := out[p]; dup {
				return nil, fmt.Errorf("%s: %s is written by two targets", t.name, p)
			}
			out[p] = b
		}
	}
	return out, nil
}
