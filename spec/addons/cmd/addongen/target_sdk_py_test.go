package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSDKPyGolden(t *testing.T) {
	files, err := sdkPyFiles(sdkTestModel(t))
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "py", files)
}

// The files compile without a warning, reserved words in the names of the API or not, and
// testdata/sdk/py/*_check.py calls them.
func TestSDKPyRuns(t *testing.T) {
	python := ""
	for _, name := range []string{"python3", "python"} {
		// On Windows python3 may be a stub that opens the store.
		if found, err := exec.LookPath(name); err == nil && exec.CommandContext(t.Context(), found, "-c", "import sys; assert sys.version_info >= (3, 11)").Run() == nil {
			python = found
			break
		}
	}
	if python == "" {
		t.Skip("no Python 3.11 here")
	}
	reserved, err := sdkPyFiles(reservedModel(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, client := range map[string]struct {
		files map[string][]byte
		check string
	}{"the contract": {renderSDK(t, "sdk-py"), "contract_check.py"}, "reserved words": {reserved, "reserved_check.py"}} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "gen")
			writeClient(t, dir, client.files, filepath.Join("testdata", "sdk", "py", client.check))
			runIn(t, filepath.Dir(dir), python, "-W", "error", "-m", "compileall", "-q", "gen")
			runIn(t, filepath.Dir(dir), python, "-W", "error", "-m", "gen."+client.check[:len(client.check)-len(".py")])
		})
	}
}
