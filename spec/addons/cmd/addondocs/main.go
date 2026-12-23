// Command addondocs writes the author reference of addon protocol v3 (scopes, operations,
// events, errors, budgets, Bot API methods, the inbox, the bridge of pages, the way out, features
// and trust) from spec/addons into the docs site.
//
//	go run ./spec/addons/cmd/addondocs
//
// Run it from the repository root after any change in spec/addons; the test of this
// package fails while the committed pages differ from what it writes.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	addonspec "mikan/spec/addons"
)

// refDir is where the reference pages live, relative to the repository root.
const refDir = "site/src/content/docs/addons-v3/reference"

func main() {
	out := flag.String("out", refDir, "directory of the reference pages")
	flag.Parse()
	if err := run(*out); err != nil {
		fmt.Fprintln(os.Stderr, "addondocs:", err)
		os.Exit(1)
	}
}

func run(dir string) error {
	c, err := addonspec.Load()
	if err != nil {
		return err
	}
	pages := render(c)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	names := make([]string, 0, len(pages))
	for name := range pages {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(pages[name]), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// render returns every reference page by file name.
func render(c *addonspec.Contract) map[string]string {
	return map[string]string{
		"scopes.md":      scopesPage(c),
		"operations.md":  operationsPage(c),
		"events.md":      eventsPage(c),
		"errors.md":      errorsPage(c),
		"budgets.md":     budgetsPage(c),
		"bot-methods.md": botMethodsPage(c),
		"inbox.md":       inboxPage(c),
		"bridge.md":      bridgePage(c),
		"egress.md":      egressPage(c),
		"features.md":    featuresPage(c),
		"trust.md":       trustPage(c),
	}
}
