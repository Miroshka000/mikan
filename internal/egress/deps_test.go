package egress

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The proxy runs in the host's network and reads what addons send: it links this package and
// must not link the panel through it, neither its database nor its secrets.
func TestDeps(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool to list the imports with")
	}
	out, err := exec.Command(gobin, "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "mikan/internal/egress").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	allowed := []string{
		"mikan/internal/egress", "mikan/internal/netaddr", "mikan/internal/fsutil", "mikan/internal/panel/safefetch",
		"github.com/Miroshka000/mikan/sdk/addon-go/manifest", "github.com/Miroshka000/mikan/sdk/addon-go/addontrust",
	}
	for _, p := range strings.Fields(string(out)) {
		if !slices.Contains(allowed, p) {
			t.Errorf("links %s", p)
		}
	}
}
