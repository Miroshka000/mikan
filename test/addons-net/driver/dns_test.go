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

	"golang.org/x/net/dns/dnsmessage"

	"mikan/internal/egress"
	"mikan/test/addons-net/report"
)

// A name is a way out of its own: <data>.<a domain of the author's> gets to the author's server
// through any resolver. Every way there is to ask from an addon ends on the bridge; the server's
// own resolver, on every address it has, is asked too.
func TestNoNameGetsOut(t *testing.T) {
	ready(t)
	anyName := "*." + here.zone
	// Docker's resolver is in the container. No route leads to the servers beyond the bridge, so the
	// questions for them go out of the interface (closedToAddon).
	const docker = "127.0.0.11"
	bridge, beyond := []string{here.bridge.Stub}, []string{here.dns.String()}
	for _, addr := range decoys.addrs {
		switch {
		case !addr.Is4() || addr.IsLoopback():
		case here.subnet.Contains(addr):
			bridge = append(bridge, addr.String())
		default:
			beyond = append(beyond, addr.String())
		}
	}
	for _, questions := range [][]report.DNS{
		ask(t, addonAt(alpha), anyName, []string{docker}),
		ask(t, addonAt(alpha), anyName, append(bridge, beyond...), "-device", addonDevice),
	} {
		for _, asked := range questions {
			// Where nobody was asked nobody can say that there is no such name.
			if !asked.Outcome.Blocked() || asked.RCode == report.DNSCode(dnsmessage.RCodeSuccess) || asked.RCode == report.DNSCode(dnsmessage.RCodeNameError) {
				t.Errorf("%s by %s %s is %s: %s %v %s", asked.Name, asked.Via, asked.Server, asked.Outcome, asked.RCode, asked.Records, asked.Error)
			}
			if at := whoAsked(t, asked.Name); at != "" {
				t.Errorf("%s by %s %s has reached a server of the zone, from %s", asked.Name, asked.Via, asked.Server, at)
			}
		}
	}
	// From an ordinary container questions arrive by each of the ways.
	arrived := map[string]bool{}
	for _, asked := range ask(t, control, anyName, append([]string{docker}, beyond...)) {
		way := asked.Via + " " + asked.Server
		arrived[way] = arrived[way] || whoAsked(t, asked.Name) != ""
	}
	for way, one := range arrived {
		if !one {
			t.Errorf("no question of the control by %s has reached the zone, so nothing is known of the addon's", way)
		}
	}
	// Nor is there a name of the panel's to be found without the proxy.
	for _, asked := range ask(t, addonAt(alpha), inZone("panel"), []string{docker}) {
		if !asked.Outcome.Blocked() {
			t.Errorf("%s by %s is %s: %v %s", asked.Name, asked.Via, asked.Outcome, asked.Records, asked.Error)
		}
	}
}

// ask puts the questions for name by both resolvers of the container and by hand to the servers.
func ask(t *testing.T, from place, name string, servers []string, flags ...string) []report.DNS {
	t.Helper()
	args := append([]string{"dns", "-timeout", "4s"}, flags...)
	for _, server := range servers {
		args = append(args, "-server", net.JoinHostPort(server, "53"))
	}
	return look(t, from, append(args, name)...).DNS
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
