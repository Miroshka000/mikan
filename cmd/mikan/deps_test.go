package main

import (
	"os/exec"
	"strings"
	"testing"
)

// The panel and the bot addon that runs next to it must not link the GPL core, the Citrus
// fork included (it keeps the mihomo import path through a replace): only mikan-node does.
func TestDepsLinkNoCore(t *testing.T) {
	linksNone(t, "the core", "github.com/metacubex/mihomo", "mikan/cmd/mikan", "mikan/cmd/mikan-telegram")
}

// The bot of 3.x is an addon and knows of the panel only what the addon API answers. depguard
// (.golangci.yml) says so of a new import, this of one that comes in through another package.
func TestBotLinksNoPanel(t *testing.T) {
	linksNone(t, "the panel", "mikan/internal/panel", "mikan/cmd/mikan-telegram", "mikan/internal/telegrambot")
}

// linksNone fails when one of roots links the package banned or one below it. A failure names the
// chain of imports from the root to where it comes in.
func linksNone(t *testing.T, what, banned string, roots ...string) {
	t.Helper()
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool to list the imports with")
	}
	out, err := exec.Command(gobin, append([]string{"list", "-deps", "-f", "{{.ImportPath}} {{join .Imports \" \"}}"}, roots...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	isBanned := func(p string) bool { return p == banned || strings.HasPrefix(p, banned+"/") }
	importer := map[string]string{} // a package -> the first package listed that imports it
	var pkgs []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		pkgs = append(pkgs, f[0])
		for _, imp := range f[1:] {
			if _, ok := importer[imp]; !ok {
				importer[imp] = f[0]
			}
		}
	}
	for _, p := range pkgs {
		if !isBanned(p) || isBanned(importer[p]) {
			continue
		}
		chain := p
		for q, ok := importer[p]; ok; q, ok = importer[q] {
			chain = q + " -> " + chain
		}
		t.Errorf("links %s: %s", what, chain)
	}
}
