package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSDKTSGolden(t *testing.T) {
	files, err := sdkTSFiles(sdkTestModel(t))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "ts", files)
}

// The files are strict TypeScript on their own, reserved words in the names of the API or not.
// testdata/sdk/ts/check.ts holds what an author writes and what the types refuse.
func TestSDKTSCompiles(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node here")
	}
	tsc, err := filepath.Abs(filepath.Join(repoRoot, "web", "node_modules", "typescript", "bin", "tsc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tsc); err != nil {
		t.Skip("no TypeScript in web/node_modules")
	}
	reserved, err := sdkTSFiles(reservedModel(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, client := range map[string]struct {
		files map[string][]byte
		check string
	}{"the contract": {renderSDK(t, "sdk-ts"), "contract.check.ts"}, "reserved words": {reserved, "reserved.check.ts"}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			client.files["package.json"] = []byte(`{"type": "module"}`)
			writeClient(t, dir, client.files, filepath.Join("testdata", "sdk", "ts", client.check))
			runIn(t, dir, node, tsc, "--noEmit", "--strict", "--noUncheckedIndexedAccess", "--exactOptionalPropertyTypes", "--isolatedModules",
				"--verbatimModuleSyntax", "--target", "ES2022", "--lib", "ES2022,DOM", "--module", "NodeNext", client.check)
		})
	}
}
