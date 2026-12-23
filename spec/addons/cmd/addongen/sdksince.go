package main

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	addonspec "mikan/spec/addons"
)

// contractHistory holds a copy of spec/addons for each released minor of the addon API
// (history_test.go of the contract).
const contractHistory = "history"

// operationsSince is the minor of the addon API that opened each operation to addons: the first
// release in the history of spec/addons that has it, or the minor of c.
func operationsSince(c *addonspec.Contract, spec fs.FS) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range openOperations(c) {
		out[id] = c.Features.AddonAPI
	}
	entries, err := fs.ReadDir(spec, contractHistory)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	versions := make([]string, len(entries))
	for i, e := range entries {
		versions[i] = e.Name()
		if !panelMinor.MatchString(e.Name()) {
			return nil, fmt.Errorf("%s/%s is not a minor such as 3.0", contractHistory, e.Name())
		}
	}
	slices.SortFunc(versions, func(a, b string) int { return cmp.Compare(minorOf(b), minorOf(a)) })
	for _, version := range versions { // the newest first, so the oldest has the last word
		snapshot, err := fs.Sub(spec, path.Join(contractHistory, version))
		if err != nil {
			return nil, err
		}
		released, err := addonspec.LoadFS(snapshot)
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", contractHistory, version, err)
		}
		for _, id := range openOperations(released) {
			if _, still := out[id]; still {
				out[id] = version
			}
		}
	}
	return out, nil
}

// minorOf is N of 3.N; panelMinor has checked the form.
func minorOf(version string) int {
	_, minor, _ := strings.Cut(version, ".")
	n, _ := strconv.Atoi(minor)
	return n
}

// openOperations are the operationIds of c an addon may call.
func openOperations(c *addonspec.Contract) []string {
	var out []string
	for _, op := range c.AllOperations() {
		if op.Never == "" && op.Scope != "" {
			out = append(out, op.Op)
		}
	}
	for _, area := range c.AddonAPI.Areas {
		for _, op := range area.Operations {
			out = append(out, op.Op)
		}
	}
	return out
}
