package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// repoRoot is the repository root seen from this package's directory.
const repoRoot = "../../../.."

// Every generated file is committed as the generator writes it, so CI catches a contract
// change that was not followed by a run of the generator.
func TestGeneratedFilesAreCurrent(t *testing.T) {
	files, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no target is registered")
	}
	for p, want := range files {
		got, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(p)))
		if err != nil {
			t.Errorf("%s: %v; run go run ./spec/addons/cmd/addongen", p, err)
			continue
		}
		// A Windows checkout may turn LF into CRLF; the content is what counts.
		if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
			t.Errorf("%s is stale; run go run ./spec/addons/cmd/addongen", p)
		}
	}
}
