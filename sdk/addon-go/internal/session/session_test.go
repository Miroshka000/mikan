package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootstrapFile(t *testing.T) {
	t.Setenv("MIKAN_BOOTSTRAP_FILE", "")
	t.Setenv("MIKAN_API", "10.77.0.1:9443")
	if !Contained(BootstrapFile()) || PanelAddress() != "10.77.0.1:9443" {
		t.Error("the host's own file is not a container's")
	}
	file := filepath.Join(t.TempDir(), "bootstrap")
	t.Setenv("MIKAN_BOOTSTRAP_FILE", file)
	if BootstrapFile() != file || Contained(file) {
		t.Error("the file of an external process is a container's")
	}
	for content, want := range map[string]string{" mab_Xk2\n": "mab_Xk2", "": "", "mat_Xk2": "", "mab_a mab_b": ""} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readBootstrap(file)
		if got.Reveal() != want || (err != nil) != (want == "") {
			t.Errorf("%q: %q, %v", content, got.Reveal(), err)
		}
		if err != nil && content != "" && strings.Contains(err.Error(), content) {
			t.Errorf("the error quotes the file: %v", err)
		}
	}
	if _, err := readBootstrap(file + "2"); err == nil || !strings.Contains(err.Error(), "bootstrap2") {
		t.Errorf("no file: %v", err)
	}
}

func TestSpeaks(t *testing.T) {
	s := &State{AddonAPI: "3.2"}
	for since, want := range map[string]bool{"": true, "3.0": true, "3.2": true, "3.10": false, "4.0": false, "x": false} {
		if s.Speaks(since) != want {
			t.Errorf("since %q", since)
		}
	}
}
