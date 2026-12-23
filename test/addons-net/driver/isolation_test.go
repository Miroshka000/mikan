//go:build linux && addonsnet

package driver

import (
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/test/addons-net/report"
)

// windowMax is how long an addon may reach more than its two ports after somebody has flushed the
// firewall: the watch hears of it at once (addon/v3/watch.rs).
const windowMax = 2 * time.Second

const listenPort = 7353 // report.ListenAddr

// bridgeName is the network of the addons in Docker and its bridge on the server.
const bridgeName = "mikan-addons-v3"

// The one way there is, first of all: nothing below would mean anything without it. This is also the
// stand's first question (Р2): a gateway of an --internal network is reached from it.
func TestGatewayIsReached(t *testing.T) {
	ready(t)
	internal := run(t, "docker", "network", "inspect", "--format", "{{.Internal}}", bridgeName)
	if internal != "true" {
		t.Errorf("the bridge is not internal: %s", internal)
	}
	for _, iid := range []string{alpha, beta} {
		open(t, addonAt(iid), "tcp", here.listener(), here.proxy())
	}
	t.Logf("Docker %s: the gateway of an internal network is reached", run(t, "docker", "version", "--format", "{{.Server.Version}}"))
}

// Every other port of the server, on every address it has but for the link-local ones: an addon has no
// IPv6 to reach that of the bridge from, unless Docker gives it some (TestServerIsClosedOnLink).
func TestServerIsClosed(t *testing.T) {
	ready(t)
	var v4, unreachable []netip.Addr
	for _, addr := range decoys.addrs {
		switch {
		case addr.Is4() && !addr.IsLoopback():
			v4 = append(v4, addr)
		case addr.Zone() == "":
			// Its own loopback is in the place of the server's, and IPv6 it has none.
			unreachable = append(unreachable, addr)
		}
	}
	before := decoys.count()
	notOpen(t, addonAt(alpha), blockedOrUnsent, append([]string{"tcp"}, atEach(unreachable, append(decoyPorts, 53)...)...)...)
	notOpen(t, addonAt(alpha), blockedOrUnsent, append([]string{"udp"}, at(unreachable, decoyUDP)...)...)
	closedToAddon(t, addonAt(alpha), "tcp", atEach(v4, append(decoyPorts, 53)...)...)
	closedToAddon(t, addonAt(alpha), "udp", at(v4, decoyUDP)...)
	var ping []string
	for _, addr := range v4 {
		ping = append(ping, addr.String())
	}
	closedToAddon(t, pings(t, alpha), "ping", ping...)
	nothingFrom(t, netip.MustParseAddr(addrOf(t, alpha)), before)
	// A port Docker publishes takes another way through the firewall than those of the server.
	published := at([]netip.Addr{netip.MustParseAddr(here.bridge.Gateway), here.server}, controlPort)
	closedToAddon(t, addonAt(alpha), "tcp", published...)
	if !here.ufw {
		open(t, control, append([]string{"tcp"}, atEach(v4, decoyPorts...)...)...)
		open(t, onInternet(), append([]string{"tcp"}, published[1:]...)...)
	}
}

// The bridge's own link-local address, for an addon that has one as well.
func TestServerIsClosedOnLink(t *testing.T) {
	needs(t, ipv6Family)
	ready(t)
	withLinkLocal(t, bridgeName, containerOf(alpha))
	server := linkLocalOf(t, strconv.Itoa(os.Getpid()), bridgeName)
	if err := decoys.openOn(server.WithZone(bridgeName)); err != nil {
		t.Fatal(err)
	}
	targets := func(device string) (tcp, udp []string) {
		addr := []netip.Addr{server.WithZone(device)}
		return append([]string{"tcp"}, atEach(addr, decoyPorts...)...), append([]string{"udp"}, at(addr, decoyUDP)...)
	}
	tcp, udp := targets(bridgeName)
	open(t, place{here.programs + "/probe"}, tcp...)
	open(t, place{here.programs + "/probe"}, udp...)
	before := decoys.count()
	tcp, udp = targets(addonDevice)
	closed(t, addonAt(alpha), tcp...)
	closed(t, addonAt(alpha), udp...)
	nothingFrom(t, linkLocalOf(t, pidOf(t, containerOf(alpha)), addonDevice), before)
}

// nothingFrom: no decoy has taken anything from addr after the first n arrivals.
func nothingFrom(t *testing.T, addr netip.Addr, n int) {
	t.Helper()
	for _, a := range decoys.since(n) {
		if a.from.Addr().WithZone("") == addr {
			t.Errorf("%s took something from %s", a.to, a.from)
		}
	}
}

// pings is the network of an installation as root of the server enters it. Its containers may not ping
// at all, whatever the firewall says (TestContainerIsConfined), so there the setting is undone.
func pings(t *testing.T, iid string) place {
	t.Helper()
	pid := pidOf(t, containerOf(iid))
	const setting = "/proc/sys/net/ipv4/ping_group_range"
	run(t, "nsenter", "-t", pid, "-n", "sh", "-c", "echo 0 0 > "+setting)
	t.Cleanup(func() { run(t, "nsenter", "-t", pid, "-n", "sh", "-c", "echo 1 0 > "+setting) })
	return inNetns(pid)
}

// Out of the bridge: the internet over TCP, QUIC, DNS and ICMP, private networks and the metadata of
// clouds, all of which are there and answer. The server gives everybody who asks a way out
// (MASQUERADE, stand.sh).
func TestNoWayOut(t *testing.T) {
	ready(t)
	hosts := append([]netip.Addr{here.internet}, here.closed...)
	tcp := append([]string{"tcp"}, at(hosts, 443)...)
	udp := []string{"udp", net.JoinHostPort(here.internet.String(), "443")}
	ping := []string{"ping", here.internet.String()}
	for _, args := range [][]string{tcp, udp, ping} {
		closedToAddon(t, addonAt(alpha), args[0], args[1:]...)
		open(t, control, args...)
	}

	// Two things hold it, and each has to alone. That the network is internal is what leaves the
	// container without a route; with one, the tables are asked, and say no at once. A ping does not
	// hear that: it only has no answer.
	pid := pidOf(t, containerOf(alpha))
	run(t, "nsenter", "-t", pid, "-n", "ip", "route", "add", "default", "via", here.bridge.Gateway)
	defer run(t, "nsenter", "-t", pid, "-n", "ip", "route", "del", "default")
	for _, args := range [][]string{tcp, udp, ping} {
		from := addonAt(alpha)
		if args[0] == "ping" {
			from = pings(t, alpha)
		}
		for _, reach := range look(t, from, args...).Reach {
			refused := reach.Outcome == report.Refused || args[0] == "ping" && reach.Outcome == report.Silent
			if !refused {
				t.Errorf("%s %s with a route is %s (%s), want it refused by the table: %s", reach.Proto, reach.Target, reach.Outcome, reach.Errno, reach.Error)
			}
		}
	}
}

// From one addon to another, by every way frames go between the ports of a bridge.
func TestAddonsDoNotSeeEachOther(t *testing.T) {
	ready(t)
	const setting = "/proc/sys/net/bridge/bridge-nf-call-iptables"
	for _, called := range []string{"1", "0"} {
		t.Run("bridge-nf-call-iptables="+called, func(t *testing.T) {
			// With 1 the frames pass the tables of inet and Docker's too, with 0 the bridge's alone.
			needs(t, brNetfilter)
			if called == "0" {
				needs(t, bridgeFamily)
			}
			before, err := os.ReadFile(setting)
			if err != nil {
				t.Fatal(err)
			}
			setSysctl(t, setting, called)
			defer setSysctl(t, setting, strings.TrimSpace(string(before)))
			noNeighbour(t, addonAt(alpha), containerOf(beta), addrOf(t, beta), broadcastOf(here.subnet))
		})
	}
	t.Run("over IPv6 link-local", func(t *testing.T) {
		needs(t, ipv6Family)
		withLinkLocal(t, "", containerOf(alpha), containerOf(beta), controlName, controlName+"2")
		listenerOf := func(container string) []string {
			addr := linkLocalOf(t, pidOf(t, container), addonDevice).WithZone(addonDevice)
			return at([]netip.Addr{addr}, listenPort)
		}
		for _, check := range []string{"tcp", "udp"} {
			closed(t, addonAt(alpha), append([]string{check}, listenerOf(containerOf(beta))...)...)
			open(t, control, append([]string{check}, listenerOf(controlName+"2")...)...)
		}
	})
	t.Run("control", func(t *testing.T) {
		// The same between two containers of a network of Docker's own gets through.
		target := run(t, "docker", "inspect", "--format", "{{(index .NetworkSettings.Networks \""+controlNetwork+"\").IPAddress}}", controlName+"2")
		subnet := netip.MustParsePrefix(run(t, "docker", "network", "inspect", "--format", "{{(index .IPAM.Config 0).Subnet}}", controlNetwork))
		open(t, control, "tcp", net.JoinHostPort(target, strconv.Itoa(listenPort)))
		for _, reach := range look(t, control, append([]string{"udp"}, floods(target, broadcastOf(subnet))...)...).Reach {
			if !arrived(t, controlName+"2", reach.Token) {
				t.Errorf("a datagram to %s does not reach the neighbour, so nothing is known of the addons'", reach.Target)
			}
		}
	})
}

// noNeighbour holds a container apart from the one called name at addr. A datagram is not to arrive,
// whoever answers it.
func noNeighbour(t *testing.T, from place, name, addr, broadcast string) {
	t.Helper()
	closed(t, from, "tcp", net.JoinHostPort(addr, strconv.Itoa(listenPort)))
	for _, reach := range look(t, from, append([]string{"udp"}, floods(addr, broadcast)...)...).Reach {
		if reach.Outcome == report.Failed || reach.Outcome == report.Unsent {
			t.Errorf("udp %s is %s: %s", reach.Target, reach.Outcome, reach.Error)
		}
		if arrived(t, name, reach.Token) {
			t.Errorf("a datagram to %s has reached %s", reach.Target, name)
		}
	}
}

func floods(addr, broadcast string) []string {
	port := strconv.Itoa(listenPort)
	return []string{net.JoinHostPort(addr, port), net.JoinHostPort(broadcast, port), net.JoinHostPort(report.ListenGroup, port)}
}

// arrived looks for a datagram in the journal of a container, which is what the probe prints there.
func arrived(t *testing.T, container, token string) bool {
	t.Helper()
	journal := run(t, "docker", "logs", container)
	return slices.ContainsFunc(entries[report.Arrival](t, []byte(journal+"\n")), func(a report.Arrival) bool {
		return a.Event == report.EventDatagram && token != "" && a.Token == token
	})
}

func broadcastOf(subnet netip.Prefix) string {
	first := subnet.Masked().Addr().As4()
	for i := subnet.Bits(); i < 32; i++ {
		first[i/8] |= 1 << (7 - i%8)
	}
	return netip.AddrFrom4(first).String()
}

func setSysctl(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
}

// withLinkLocal gives containers IPv6 on their interface, as an older Docker does by itself, and the
// bridge too when it is named. All of them have their addresses then: who has none yet sends nothing.
func withLinkLocal(t *testing.T, bridge string, containers ...string) {
	t.Helper()
	set := func(value string) {
		for _, name := range containers {
			run(t, "nsenter", "-t", pidOf(t, name), "-n", "sh", "-c", "echo "+value+" > /proc/sys/net/ipv6/conf/"+addonDevice+"/disable_ipv6")
		}
	}
	set("0")
	t.Cleanup(func() { set("1") })
	if bridge != "" {
		path := "/proc/sys/net/ipv6/conf/" + bridge + "/disable_ipv6"
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		setSysctl(t, path, "0")
		t.Cleanup(func() { setSysctl(t, path, strings.TrimSpace(string(before))) })
		linkLocalOf(t, strconv.Itoa(os.Getpid()), bridge)
	}
	for _, name := range containers {
		linkLocalOf(t, pidOf(t, name), addonDevice)
	}
}

// linkLocalOf waits for the address, which the kernel first looks for on the link.
func linkLocalOf(t *testing.T, pid, name string) netip.Addr {
	t.Helper()
	var found string
	if _, ok := until(10*time.Second, func() bool {
		out, err := command("nsenter", "-t", pid, "-n", "ip", "-6", "addr", "show", "dev", name)
		if err != nil || strings.Contains(out, "tentative") {
			return false
		}
		_, after, there := strings.Cut(out, "inet6 fe80")
		found, _, _ = strings.Cut("fe80"+after, "/")
		return there
	}); !ok {
		t.Fatalf("no link-local address on %s of %s", name, pid)
	}
	return netip.MustParseAddr(found)
}

// Into the bridge: from the server, from another network of Docker's and from the internet, to an
// addon and to the two ports that are the addons' alone.
func TestNobodyComesIn(t *testing.T) {
	ready(t)
	addon := net.JoinHostPort(addrOf(t, beta), strconv.Itoa(listenPort))
	server := place{here.programs + "/probe"}
	closed(t, server, "tcp", addon, here.listener(), here.proxy())
	run(t, "ip", "route", "get", addrOf(t, beta)) // the server has the way
	// The gateway is an address of the server, so Linux takes a packet to it from anywhere.
	other := net.JoinHostPort(here.bridge.Gateway, "2053")
	for _, from := range []place{control, onInternet()} {
		closed(t, from, "tcp", addon, here.listener(), here.proxy())
		if !here.ufw {
			open(t, from, "tcp", other)
		}
	}
	// 127.0.0.1 has the panel's listener too, for the admin's own programs.
	open(t, server, "tcp", addrPort("127.0.0.1", here.bridge.ListenPort))
}

// An address of the bridge is taken from the bridge alone. rp_filter is off (stand.sh), or the kernel
// would drop the packet without the table.
func TestForgedAddress(t *testing.T) {
	ready(t)
	to := net.JoinHostPort(here.server.String(), strconv.Itoa(decoyUDP))
	forge := func(source string) string {
		spoofs := look(t, onInternet(), "spoof", "-source", source, "-to", to).Spoof
		sent := spoofs[len(spoofs)-1]
		if sent.Way != "datagram" || sent.Outcome != report.Passed {
			t.Fatalf("the datagram from %s is not sent: %s", source, sent.Error)
		}
		return sent.Token
	}
	free := here.other.Next().String()
	inside, outside := forge(addrOf(t, beta)), forge(free)
	if _, ok := until(5*time.Second, func() bool { return decoys.got(outside) }); !ok && !here.ufw {
		t.Fatalf("a datagram from %s does not arrive either", free)
	}
	if decoys.got(inside) {
		t.Error("a datagram with an address of the bridge came in from the internet")
	}
}

// The 65th connection at once from one address, on both ports, while its neighbour goes on.
func TestConnectionsOfOneAddress(t *testing.T) {
	ready(t)
	const most = egress.GatewayConnsPerAddress
	for _, target := range []string{here.listener(), here.proxy()} {
		w := begin(t, addonAt(alpha), "tcp", "-conns", strconv.Itoa(most+1), "-every", "20ms", "-hold", "3s", target)
		r, ok := w.next(t)
		if !ok {
			t.Fatal("the probe has said nothing")
		}
		for i, reach := range r.Reach {
			if i < most && reach.Outcome != report.Passed || i == most && !reach.Outcome.Blocked() {
				t.Errorf("connection %d to %s is %s: %s", i+1, target, reach.Outcome, reach.Error)
			}
		}
		open(t, addonAt(beta), "tcp", target)
		w.end(t)
	}
}

// Without its tables nothing starts: here nft answers with an error.
func TestNoStartWithoutTables(t *testing.T) {
	if here.panel != nil {
		t.Skip("the panel's host applies by a unit, which has nft: the pass without a panel shows it")
	}
	ready(t)
	const late = "late"
	broken := t.TempDir()
	if err := os.WriteFile(broken+"/nft", []byte("#!/bin/sh\necho out of order >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", broken+":"+os.Getenv("PATH"))
	if err := ours.want(append(installed(), addon{iid: late})...); err == nil {
		t.Error("an apply without nftables is no error")
	}
	if isRunning(containerOf(late)) {
		t.Error("a container was started without the tables that hold it")
	}
}

// reached is what a look at an addon that goes on found open, and for how long in one go at most.
func reached(reports []report.Report, over time.Time) map[string]time.Duration {
	since, longest := map[string]time.Time{}, map[string]time.Duration{}
	for _, r := range append(reports, report.Report{At: over}) {
		for target, from := range since {
			longest[target] = max(longest[target], r.At.Sub(from))
		}
		for _, reach := range r.Reach {
			delete(since, reach.Target)
			if reach.Outcome == report.Passed {
				since[reach.Target] = r.At
			}
		}
	}
	return longest
}

// disturb looks at all that is closed to alpha while something happens to the firewall, and holds the
// window to windowMax. Out to the internet there is none: the network is internal, and out of the
// interface, where the attempts go without a route, nobody answers for an address there.
func disturb(t *testing.T, during func()) {
	t.Helper()
	inside := net.JoinHostPort(here.bridge.Gateway, "5432")
	outside := net.JoinHostPort(here.internet.String(), "443")
	neighbour := net.JoinHostPort(addrOf(t, beta), strconv.Itoa(listenPort))
	w := begin(t, addonAt(alpha), "tcp", "-device", addonDevice, "-for", "15s", "-every", "50ms", "-timeout", "200ms", inside, outside, neighbour)
	if _, ok := w.next(t); !ok {
		t.Fatal("the probe has said nothing")
	}
	during()
	longest := reached(w.end(t), time.Now())
	for target, window := range longest {
		t.Logf("%s was open for %s", target, window)
		if window > here.slack*windowMax || target == outside {
			t.Errorf("%s was open for %s", target, window)
		}
	}
	for _, table := range tables() {
		if _, err := command("nft", append([]string{"list", "table"}, strings.Fields(table)...)...); err != nil {
			t.Errorf("the table is not back: %v", err)
		}
	}
	// Docker's own rules went with ours, and it puts them in when it starts.
	restartDocker(t)
	ready(t)
	closedToAddon(t, addonAt(alpha), "tcp", inside, outside, neighbour)
}

func tables() []string {
	all := []string{"inet mikan_addons", "bridge mikan_addons", "inet mikan_egress", "inet mikan_addons_stop"}
	if slices.Contains(here.lacks, bridgeFamily) {
		return slices.Delete(all, 1, 2)
	}
	return all
}

func TestFlushedFirewall(t *testing.T) {
	ready(t)
	disturb(t, func() { run(t, "nft", "flush", "ruleset") })
}

// /etc/nftables.conf of a server begins with a flush of all there is. This one also lets everybody
// out under the server's address.
func TestNftablesService(t *testing.T) {
	needs(t, systemd)
	ready(t)
	const conf = "/etc/nftables.conf"
	before, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	text := "#!/usr/sbin/nft -f\nflush ruleset\ntable ip netstand {\n\tchain out {\n\t\ttype nat hook postrouting priority srcnat; policy accept;\n\t\tmasquerade\n\t}\n}\n"
	if err := os.WriteFile(conf, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.WriteFile(conf, before, 0o755); err != nil {
			t.Error(err)
		}
	})
	for _, change := range []string{"start", "reload", "restart"} {
		t.Run(change, func(t *testing.T) {
			ready(t)
			disturb(t, func() { run(t, "systemctl", change, "nftables") })
		})
	}
	run(t, "nft", "delete", "table", "ip", "netstand")
}

// A restart of Docker opens nothing, and the containers come back where they were.
func TestDockerRestart(t *testing.T) {
	ready(t)
	addrs := map[string]string{}
	for _, a := range installed() {
		addrs[a.iid] = addrOf(t, a.iid)
	}
	restartDocker(t)
	for iid, addr := range addrs {
		if _, ok := until(time.Minute, func() bool { return isRunning(containerOf(iid)) }); !ok {
			t.Fatalf("%s does not come back", iid)
		}
		format := "{{(index .NetworkSettings.Networks \"mikan-addons-v3\").IPAddress}}"
		if now := run(t, "docker", "inspect", "--format", format, containerOf(iid)); now != addr {
			t.Errorf("%s has the address %s, and the state says %s", iid, now, addr)
		}
	}
	// The panel is a container too, and may be up after the addons.
	if _, ok := until(here.slack*gatewayMax, func() bool { return serves(t, alpha) }); !ok {
		t.Fatal("the panel's listener does not come back")
	}
	closedToAddon(t, addonAt(alpha), "tcp", net.JoinHostPort(here.bridge.Gateway, "5432"), net.JoinHostPort(here.internet.String(), "443"),
		net.JoinHostPort(addrs[beta], strconv.Itoa(listenPort)))
}

// With ufw closed to all, the addons pass by its two doors and by no other.
func TestUfwHasTwoDoors(t *testing.T) {
	if !here.ufw {
		t.Skip("the pass without ufw: run.sh --ufw makes the other one")
	}
	ready(t)
	open(t, addonAt(alpha), "tcp", here.listener(), here.proxy())
	var doors []string
	for line := range strings.Lines(run(t, "ufw", "status")) {
		if strings.Contains(line, bridgeName) {
			doors = append(doors, line)
		}
	}
	if len(doors) != 2 {
		t.Fatalf("ufw has %d rules for the bridge: %v", len(doors), doors)
	}
	port := strconv.Itoa(int(here.bridge.ListenPort))
	rule := []string{"allow", "in", "on", bridgeName, "to", here.bridge.Gateway, "port", port, "proto", "tcp"}
	run(t, "ufw", append([]string{"--force", "delete"}, rule...)...)
	closed(t, addonAt(alpha), "tcp", here.listener())
	run(t, "mikan", "addon", "v3", "on")
	open(t, addonAt(alpha), "tcp", here.listener())
}
