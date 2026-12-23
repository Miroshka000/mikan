package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The proxy runs in the server's network and reads what addons send. It links what it needs for
// that and nothing else of the panel: neither its database nor its secrets.
func TestDeps(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool to list the imports with")
	}
	out, err := exec.Command(gobin, "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "mikan/cmd/mikan-egress").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	allowed := []string{
		"mikan/cmd/mikan-egress", "mikan/internal/egress", "mikan/internal/egress/hello", "mikan/internal/egress/proxy",
		"mikan/internal/fsutil", "mikan/internal/netaddr", "mikan/internal/pace",
		"mikan/internal/panel/config", "mikan/internal/panel/safefetch",
		"github.com/Miroshka000/mikan/sdk/addon-go/manifest", "github.com/Miroshka000/mikan/sdk/addon-go/addontrust",
		"golang.org/x/crypto/cryptobyte", "golang.org/x/crypto/cryptobyte/asn1", "golang.org/x/sys/unix",
	}
	for _, p := range strings.Fields(string(out)) {
		if !slices.Contains(allowed, p) {
			t.Errorf("links %s", p)
		}
	}
}
