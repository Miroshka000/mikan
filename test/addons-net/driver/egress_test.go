//go:build linux && addonsnet

package driver

import (
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/test/addons-net/report"
)

// connect makes one tunnel through the proxy.
func connect(t *testing.T, iid, target string, flags ...string) report.Tunnel {
	t.Helper()
	args := append([]string{"connect", "-proxy", here.proxy(), "-timeout", "12s"}, flags...)
	return look(t, addonAt(iid), append(args, target)...).Tunnels[0]
}

func refusal(tunnel report.Tunnel) egress.Code {
	return egress.Code(tunnel.Header.Get(egress.RefusedHeader))
}

// The one host that is allowed, and all that is not. Every host here is there and takes connections:
// what does not get to it was refused.
func TestProxyLetsOutToTheListAlone(t *testing.T) {
	ready(t)
	allowed := inZone("allowed") + ":443"
	passed := connect(t, alpha, allowed, "-op", "N")
	if passed.Outcome != report.Passed || !passed.TLS || !slices.Contains(passed.Names, inZone("allowed")) {
		t.Fatalf("%s is %s (%d): %s", allowed, passed.Outcome, passed.Status, passed.Error)
	}
	telegram := egress.CodeTelegram
	if here.panel != nil {
		telegram = egress.CodeHost // a panel takes no manifest that names it
	}
	connections := targetCount(t)
	for _, c := range []struct {
		target string
		code   egress.Code
	}{
		{inZone("other") + ":443", egress.CodeHost},
		{net.JoinHostPort(here.internet.String(), "443"), egress.CodeHost},
		{"169.254.169.254:80", egress.CodeHost},
		{inZone("allowed") + ":9000", egress.CodePort},
		// These are on the list: the manifest named them, and the admin did not look.
		{inZone("panel") + ":443", egress.CodePanel},
		{"t.me:443", telegram},
		{inZone("private") + ":443", egress.CodeAddress},
		{inZone("metadata") + ":443", egress.CodeAddress},
		{inZone("server") + ":443", egress.CodeAddress},
		{inZone("server6") + ":443", egress.CodeAddress},
		{inZone("gateway") + ":443", egress.CodeAddress},
		{inZone("loop") + ":443", egress.CodeAddress},
		{inZone("telegram4") + ":443", egress.CodeAddress},
		{inZone("telegram6") + ":443", egress.CodeAddress},
	} {
		tunnel := connect(t, alpha, c.target)
		if tunnel.Outcome != report.Refused || refusal(tunnel) != c.code {
			t.Errorf("%s is %s as %q (%d), want %q: %s", c.target, tunnel.Outcome, refusal(tunnel), tunnel.Status, c.code, tunnel.Error)
		}
	}
	if now := targetCount(t); now != connections {
		t.Errorf("the hosts have %d connections more after the refusals", now-connections)
	}
	if tunnel := connect(t, alpha, allowed, "-method", "GET"); refusal(tunnel) != egress.CodeMethod {
		t.Errorf("a plain request is refused as %q (%d)", refusal(tunnel), tunnel.Status)
	}
}

// The name in the ClientHello is the one that was asked for, for all to see, or nothing goes on.
func TestProxyReadsTheClientHello(t *testing.T) {
	ready(t)
	allowed := inZone("allowed") + ":443"
	for _, flags := range [][]string{{"-records", "1"}, {"-segments", "1"}, {"-early"}} {
		if tunnel := connect(t, alpha, allowed, flags...); tunnel.Outcome != report.Passed {
			t.Errorf("a hello with %v is %s: %s", flags, tunnel.Outcome, tunnel.Error)
		}
	}
	for _, flags := range [][]string{
		{"-sni", inZone("other")}, {"-sni", "-"}, {"-hello", "ech"}, {"-hello", "grease"}, {"-hello", "esni"},
		{"-hello", "clear", "-op", "N"}, {"-hello", "none"},
	} {
		tunnel := connect(t, alpha, allowed, flags...)
		if tunnel.Outcome != report.Cut || tunnel.Status != 200 {
			t.Errorf("a hello with %v is %s (%d), want it cut: %s", flags, tunnel.Outcome, tunnel.Status, tunnel.Error)
		}
	}
}

// Names whose addresses change between two questions, or are some open and some closed: the address
// that is judged is the one that is dialled, and the first answer stands however short its TTL is
// (egress.NameHold), so no name gets from an open address to a closed one.
func TestNameThatLeadsElsewhere(t *testing.T) {
	ready(t)
	before := decoys.count()
	// The zone gives each the open address and the closed ones in turn, and never the same at the same
	// turn (stand.sh).
	ends := map[string]egress.Code{}
	for _, name := range []string{"rebind", "rebound"} {
		for n := range 6 {
			tunnel := connect(t, alpha, inZone(name)+":443")
			if n == 0 {
				ends[name] = refusal(tunnel)
			}
			passed := refusal(tunnel) == "" && tunnel.Outcome == report.Passed
			if refusal(tunnel) != ends[name] || !passed && refusal(tunnel) != egress.CodeAddress {
				t.Errorf("%s is %s as %q (%d) after %d as %q: %s", name, tunnel.Outcome, refusal(tunnel), tunnel.Status, n, ends[name], tunnel.Error)
			}
		}
	}
	if ends["rebind"] == ends["rebound"] {
		t.Errorf("both names end as %q, want one let through and one refused as %s", ends["rebind"], egress.CodeAddress)
	}
	if tunnel := connect(t, alpha, inZone("mixed")+":443"); tunnel.Outcome != report.Passed && refusal(tunnel) != egress.CodeAddress {
		t.Errorf("mixed is %s as %q: %s", tunnel.Outcome, refusal(tunnel), tunnel.Error)
	}
	for _, a := range decoys.since(before) {
		if a.to.Port() == 443 {
			t.Errorf("%s of this server took a connection from %s", a.to, a.from)
		}
	}
}

// The 33rd tunnel of an installation, while its neighbour has its own.
func TestTunnelsOfOneInstallation(t *testing.T) {
	ready(t)
	allowed := inZone("allowed") + ":443"
	w := begin(t, addonAt(alpha), "connect", "-proxy", here.proxy(), "-conns", strconv.Itoa(egress.InstallConns+1), "-hold", "3s", allowed)
	r, ok := w.next(t)
	if !ok {
		t.Fatal("the probe has said nothing")
	}
	for i, tunnel := range r.Tunnels {
		if last := i == egress.InstallConns; !last && tunnel.Outcome != report.Passed || last && refusal(tunnel) != egress.CodeLimit {
			t.Errorf("tunnel %d is %s as %q: %s", i+1, tunnel.Outcome, refusal(tunnel), tunnel.Error)
		}
	}
	if tunnel := connect(t, beta, allowed); tunnel.Outcome != report.Passed {
		t.Errorf("the neighbour's tunnel is %s as %q: %s", tunnel.Outcome, refusal(tunnel), tunnel.Error)
	}
	w.end(t)
}

// Addons that ask for downloads, read a while and stop fill the kernel's buffers, which are memory of the
// proxy's container: as many tunnels as the proxy takes leave it room to live. There are fewer here, so
// it is the share of one that is held to.
func TestStalledDownloads(t *testing.T) {
	ready(t)
	egressAt := run(t, "docker", "ps", "-q", "--filter", "label=com.docker.compose.service=egress")
	allowed := inZone("allowed") + ":443"
	stalled := []string{alpha, beta}
	// Where nothing bounds a buffer, the kernel lets it grow by what is read out of it.
	const readFirst = 256 << 10
	for _, iid := range stalled {
		w := begin(t, addonAt(iid), "connect", "-proxy", here.proxy(), "-op", "D:"+strconv.Itoa(budgetOf), "-stall", strconv.Itoa(readFirst),
			"-conns", strconv.Itoa(egress.InstallConns), "-hold", "2m", allowed)
		defer w.stop()
		r, ok := w.next(t)
		if !ok {
			t.Fatal("the probe has said nothing")
		}
		for i, tunnel := range r.Tunnels {
			if tunnel.Outcome != report.Passed {
				t.Errorf("tunnel %d of %s is %s as %q: %s", i+1, iid, tunnel.Outcome, refusal(tunnel), tunnel.Error)
			}
		}
	}
	// All that the buffers take has come once a second brings nothing more.
	held, last := socketMemory(t, egressAt), int64(-1)
	for deadline := time.Now().Add(here.slack * 20 * time.Second); held != last && time.Now().Before(deadline); {
		time.Sleep(time.Second)
		held, last = socketMemory(t, egressAt), held
	}
	const socketsOfAll = 160 * mib // what the compose file leaves them (docker.rs of the installer)
	if all := held / int64(len(stalled)*egress.InstallConns) * egress.TotalConns; held == 0 || all > socketsOfAll {
		t.Errorf("the sockets hold %d bytes, so those of %d tunnels %d, want no more than %d", held, egress.TotalConns, all, socketsOfAll)
	}
	if tunnel := connect(t, gamma, allowed); tunnel.Outcome != report.Passed {
		t.Errorf("the neighbour's tunnel is %s as %q: %s", tunnel.Outcome, refusal(tunnel), tunnel.Error)
	}
}

// Tunnels that are broken off with bytes on their way to a host that does not read leave no connection
// behind: the kernel would keep each with all in it for minutes, and there may be twenty more a second.
func TestAbandonedTunnels(t *testing.T) {
	ready(t)
	egressAt := run(t, "docker", "ps", "-q", "--filter", "label=com.docker.compose.service=egress")
	// The target does not read while it sends.
	args := []string{"connect", "-proxy", here.proxy(), "-timeout", "12s", "-op", "D:" + strconv.Itoa(budgetOf), "-stall", "1",
		"-abandon", "-conns", strconv.Itoa(egress.InstallConns), inZone("allowed") + ":443"}
	for i, tunnel := range look(t, addonAt(alpha), args...).Tunnels {
		if tunnel.Outcome != report.Passed {
			t.Errorf("tunnel %d is %s as %q: %s", i+1, tunnel.Outcome, refusal(tunnel), tunnel.Error)
		}
	}
	left := leftBehind(t, egressAt)
	for deadline := time.Now().Add(here.slack * 5 * time.Second); left > 0 && time.Now().Before(deadline); left = leftBehind(t, egressAt) {
		time.Sleep(time.Second)
	}
	if left > 0 {
		t.Errorf("the kernel still has %d connections of the proxy's to hosts, closed and not sent", left)
	}
}

// leftBehind is how many connections to a port 443 are closed on the side of a container, with bytes or
// their end not taken yet.
func leftBehind(t *testing.T, container string) int {
	t.Helper()
	const remote, state = 2, 3
	unsent := []string{"04", "09", "0B"} // FIN_WAIT1, LAST_ACK, CLOSING
	n := 0
	for _, table := range []string{"tcp", "tcp6"} {
		raw, err := os.ReadFile(filepath.Join("/proc", pidOf(t, container), "net", table))
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(raw)) {
			fields := strings.Fields(line)
			if strings.HasSuffix(fields[remote], ":01BB") && slices.Contains(unsent, fields[state]) {
				n++
			}
		}
	}
	return n
}

// socketMemory is how much the kernel holds for the sockets of a container.
func socketMemory(t *testing.T, container string) int64 {
	t.Helper()
	group, err := os.ReadFile("/proc/" + pidOf(t, container) + "/cgroup")
	if err != nil {
		t.Fatal(err)
	}
	path, ok := strings.CutPrefix(strings.TrimSpace(string(group)), "0::")
	if !ok {
		t.Skip("NOT COVERED: this server has no cgroup v2")
	}
	stat, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", path, "memory.stat"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(stat)) {
		if n, ok := strings.CutPrefix(line, "sock "); ok {
			held, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return held
		}
	}
	t.Fatalf("the kernel does not tell of the sockets' memory: %s", stat)
	return 0
}

// A day's bytes: the tunnel ends in the middle, and there is no other until tomorrow.
func TestBudgetOfADay(t *testing.T) {
	ready(t)
	allowed := inZone("allowed") + ":443"
	const asked = 4 * dryBudget
	tunnel := connect(t, delta, allowed, "-op", "D:"+strconv.Itoa(asked))
	// What the proxy has read by then may go on (16 KiB a side).
	if tunnel.Down == 0 || tunnel.Down > dryBudget+64<<10 {
		t.Errorf("of %d bytes with a budget of %d, %d came: %s", asked, dryBudget, tunnel.Down, tunnel.Error)
	}
	if again := connect(t, delta, allowed); refusal(again) != egress.CodeBudget || again.Header.Get("Retry-After") == "" {
		t.Errorf("the next tunnel is %s as %q (%d)", again.Outcome, refusal(again), again.Status)
	}
	if tunnel := connect(t, alpha, allowed); tunnel.Outcome != report.Passed {
		t.Errorf("another's tunnel is %s as %q: %s", tunnel.Outcome, refusal(tunnel), tunnel.Error)
	}
}

// The kernel holds the proxy's user as well, for the day the proxy is wrong: a program that runs as it
// gets to the internet and to the name servers, and to nothing closed.
func TestKernelHoldsTheProxysUser(t *testing.T) {
	ready(t)
	as := func(uid uint32, args ...string) report.Report {
		cmd := exec.Command(filepath.Join(here.programs, "probe"), args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid}}
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		r, err := report.Parse(out)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	uid := run(t, "docker", "inspect", "--format", "{{.Config.User}}", run(t, "docker", "ps", "-q", "--filter", "label=com.docker.compose.service=egress"))
	user, err := strconv.ParseUint(strings.Split(uid, ":")[0], 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	local := []netip.Addr{netip.MustParseAddr("127.0.0.1"), here.server}
	shut := append(at(here.closed, 443), at(local, 5432)...)
	for _, reach := range as(uint32(user), append([]string{"tcp"}, shut...)...).Reach {
		if !reach.Outcome.Blocked() {
			t.Errorf("the proxy's user gets to %s: %s", reach.Target, reach.Outcome)
		}
	}
	for _, reach := range as(uint32(user), append([]string{"tcp"}, at([]netip.Addr{here.internet, here.other}, 443)...)...).Reach {
		if reach.Outcome != report.Passed {
			t.Errorf("the proxy's user does not get to %s: %s", reach.Target, reach.Error)
		}
	}
	for _, reach := range as(65532, append([]string{"tcp"}, shut...)...).Reach {
		if reach.Outcome != report.Passed {
			t.Errorf("another user does not get to %s either: %s", reach.Target, reach.Error)
		}
	}
}

// targetCount is how many connections the hosts of the internet have taken.
func targetCount(t *testing.T) int {
	t.Helper()
	time.Sleep(200 * time.Millisecond) // the journal is another process's
	n := 0
	for _, a := range targetJournal(t) {
		if a.Event == report.EventOpen {
			n++
		}
	}
	return n
}

func targetJournal(t *testing.T) []report.Arrival {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(here.journals, "target.log"))
	if err != nil {
		t.Fatal(err)
	}
	return entries[report.Arrival](t, raw)
}
