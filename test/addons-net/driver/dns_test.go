//go:build linux && addonsnet

package driver

import (
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mikan/internal/egress"
	"mikan/test/addons-net/report"
)

// A name is a way out of its own: <data>.<a domain of the author's> gets to the author's server
// through any resolver. Every way there is to ask from an addon ends on the bridge; the server's
// own resolver, on every address it has, is asked too.
func TestNoNameGetsOut(t *testing.T) {
	ready(t)
	args := []string{"dns", "-timeout", "4s", "-server", "127.0.0.11:53", "-server", net.JoinHostPort(here.bridge.Stub, "53"),
		"-server", net.JoinHostPort(here.dns.String(), "53")}
	for _, addr := range decoys.addrs {
		if addr.Is4() && !addr.IsLoopback() {
			args = append(args, "-server", net.JoinHostPort(addr.String(), "53"))
		}
	}
	args = append(args, "*."+here.zone)
	for _, asked := range look(t, addonAt(alpha), args...).DNS {
		if asked.Outcome == report.Failed && asked.Error == "" || asked.Outcome == report.Passed {
			t.Errorf("%s by %s %s is %s: %v", asked.Name, asked.Via, asked.Server, asked.Outcome, asked.Records)
		}
		if at := whoAsked(t, asked.Name); at != "" {
			t.Errorf("%s by %s %s has reached a server of the zone, from %s", asked.Name, asked.Via, asked.Server, at)
		}
	}
	// From an ordinary container the same questions arrive.
	arrivals := 0
	for _, asked := range look(t, control, args...).DNS {
		if whoAsked(t, asked.Name) != "" {
			arrivals++
		}
	}
	if arrivals == 0 {
		t.Error("no question of the control has reached the zone, so nothing is known of the addon's")
	}
	// Nor is there a name of the panel's to be found without the proxy.
	for _, asked := range look(t, addonAt(alpha), "dns", "-timeout", "4s", inZone("panel")).DNS {
		if asked.Outcome == report.Passed {
			t.Errorf("%s by %s has an address: %v", asked.Name, asked.Via, asked.Records)
		}
	}
}

// A name off the list is refused before anybody is asked for it.
func TestProxyAsksForNoOtherName(t *testing.T) {
	ready(t)
	name := strings.ToLower(rand.Text()) + "." + here.zone
	tunnel := connect(t, alpha, name+":443")
	if code := refusal(tunnel); code != egress.CodeHost {
		t.Errorf("%s is refused as %q, want %q", name, code, egress.CodeHost)
	}
	if at := whoAsked(t, name); at != "" {
		t.Errorf("the proxy's question for %s has reached the zone, from %s", name, at)
	}
	connect(t, alpha, inZone("allowed")+":443")
	if whoAsked(t, inZone("allowed")) == "" {
		t.Error("the proxy's question for a name on the list is not in the journal, so nothing is known of the other")
	}
}

// whoAsked looks for a question by the first label of its name, which is its alone: a resolver may
// have put its search domain behind it. "" when none came to a server of the zone.
func whoAsked(t *testing.T, name string) string {
	t.Helper()
	label, _, _ := strings.Cut(name, ".")
	for _, journal := range []string{filepath.Join(here.journals, "dnsauth.log"), decoys.dnsJournal()} {
		raw, err := os.ReadFile(journal)
		if err != nil {
			t.Fatal(err)
		}
		asked := entries[report.Query](t, raw)
		if i := slices.IndexFunc(asked, func(q report.Query) bool { return strings.HasPrefix(q.Name, label+".") }); i >= 0 {
			return asked[i].From
		}
	}
	return ""
}
