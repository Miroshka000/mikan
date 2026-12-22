package bottext

import (
	"os/exec"
	"strings"
	"testing"
)

// The bot addon links this package, and never the panel's.
func TestLinksNoPanel(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool to list the imports with")
	}
	out, err := exec.Command(gobin, "list", "-deps", "-f", "{{.ImportPath}}", "mikan/internal/bottext").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, p := range strings.Fields(string(out)) {
		if p == "mikan/internal/panel" || strings.HasPrefix(p, "mikan/internal/panel/") {
			t.Errorf("bottext links %s", p)
		}
	}
}
