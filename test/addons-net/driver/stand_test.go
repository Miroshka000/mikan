//go:build linux && addonsnet

// Package driver holds the checks of the addons' network (§16.12): real containers on the real
// bridge, under the real nftables of this server. stand.sh makes the server ready and says where
// everything is; the driver plays the panel, or asks the one that runs here (run.sh --panel),
// installs the probe as addons and looks from inside of them at all that must be closed.
//
// A check that something does not get through is worth as much as its control: the same attempt
// from a place that nothing holds, which must pass. So the targets here are real: a listener on
// every address of the server, and hosts behind the server under the addresses of private
// networks and of the clouds' metadata.
package driver

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3host"
	"mikan/test/addons-net/panelapi"
)

// The installations of the stand. Each is the probe, which listens on report.ListenAddr.
const (
	alpha = "alpha" // looks around
	beta  = "beta"  // its neighbour
	gamma = "gamma" // has a VOLUME in its image and does not end by itself (listen -stubborn)
	delta = "delta" // has next to no budget
)

// site is the server the checks run on, by the variables of stand.sh. Another server than the stand's
// own gives them as well: nothing below knows an address by heart.
type site struct {
	root     string // the directory of the installation, /opt/mikan
	programs string // the directory of probe and dnsauth
	journals string // the directory of target.log and dnsauth.log
	zone     string // the zone dnsauth answers for
	internet netip.Addr
	other    netip.Addr
	dns      netip.Addr
	server   netip.Addr // the address the internet knows the server by
	netns    string     // the process in whose network namespace the internet is
	closed   []netip.Addr
	ufw      bool
	// slack is by how much every limit of time is longer here than on a server with nothing else to do.
	slack time.Duration
	// lacks is what this server cannot show: a check that needs it is passed over, and says so.
	// The CI's server lacks nothing (stand.sh sees to that).
	lacks  []string
	bridge v3host.Bridge
	subnet netip.Prefix
	// panel is the one that runs on this server, nil where the driver plays it.
	panel *panelapi.Site
}

// What a server may lack.
const (
	bridgeFamily = "bridge-family" // nftables without the family bridge
	brNetfilter  = "br_netfilter"
	systemd      = "systemd" // the units are played by stand.sh
	ipv6Family   = "ipv6"
)

var (
	here       site
	ours       panel
	registered *images
)

func TestMain(m *testing.M) {
	flag.Parse()
	if err := setUp(); err != nil {
		fmt.Fprintln(os.Stderr, "the stand:", err)
		tearDown()
		os.Exit(1)
	}
	code := m.Run()
	if !tearDown() && code == 0 {
		code = 1
	}
	os.Exit(code)
}

func setUp() (err error) {
	if here, err = readSite(); err != nil {
		return err
	}
	if err = decoys.open(); err != nil {
		return err
	}
	if registered, err = serveImages(here.panel != nil); err != nil {
		return err
	}
	if err = startControls(registered); err != nil {
		return err
	}
	if here.panel == nil {
		ours = newDriverPanel(registered)
	} else if ours, err = newAdminPanel(*here.panel, registered); err != nil {
		return err
	}
	return ours.install(installed()...)
}

// installed are the installations every check finds running.
func installed() []addon {
	return []addon{{iid: alpha}, {iid: beta}, {iid: gamma, image: volumeImage}, {iid: delta}}
}

func readSite() (site, error) {
	var missing []string
	get := func(name string) string {
		value := os.Getenv("NETSTAND_" + name)
		if value == "" {
			missing = append(missing, "NETSTAND_"+name)
		}
		return value
	}
	addr := func(name string) netip.Addr {
		a, err := netip.ParseAddr(get(name))
		if err != nil {
			missing = append(missing, "NETSTAND_"+name)
		}
		return a
	}
	s := site{
		root: get("ROOT"), programs: get("PROGRAMS"), journals: get("JOURNALS"), zone: get("ZONE"),
		internet: addr("INTERNET"), other: addr("OTHER"), dns: addr("DNS"), server: addr("SERVER"), netns: get("NETNS"),
		ufw: os.Getenv("NETSTAND_UFW") == "1", slack: 1, lacks: strings.Fields(os.Getenv("NETSTAND_LACKS")),
	}
	for _, text := range strings.Fields(get("CLOSED")) {
		a, err := netip.ParseAddr(text)
		if err != nil {
			return site{}, err
		}
		s.closed = append(s.closed, a)
	}
	if text := os.Getenv("NETSTAND_SLACK"); text != "" {
		times, err := strconv.Atoi(text)
		if err != nil || times < 1 {
			return site{}, fmt.Errorf("NETSTAND_SLACK is %q", text)
		}
		s.slack = time.Duration(times)
	}
	if panel, there := panelapi.FromEnv(); there {
		s.panel = &panel
	}
	if len(missing) > 0 {
		return site{}, fmt.Errorf("run it by run.sh: %s", strings.Join(missing, ", "))
	}
	state, err := s.state()
	if err != nil {
		return site{}, err
	}
	if state.Bridge == nil {
		return site{}, fmt.Errorf("%s tells of no bridge: is mikan addon v3 on done?", v3host.StateFile)
	}
	s.bridge = *state.Bridge
	s.subnet, err = netip.ParsePrefix(s.bridge.Subnet)
	return s, err
}

func (s *site) panelFile(name string) string {
	return filepath.Join(s.root, "data/panel/addons", name)
}

// state is what the host tells the panel.
func (s *site) state() (v3host.StateV3, error) {
	var state v3host.StateV3
	raw, err := os.ReadFile(s.panelFile(v3host.StateFile))
	if err == nil {
		err = json.Unmarshal(raw, &state)
	}
	return state, err
}

// install is the entry of iid in the host's state, as it is now.
func (s *site) install(iid string) (v3host.StateInstall, error) {
	state, err := s.state()
	if err != nil {
		return v3host.StateInstall{}, err
	}
	raw, ok := state.Installs[iid]
	if !ok {
		return v3host.StateInstall{}, fmt.Errorf("the host has no %s", iid)
	}
	var in v3host.StateInstall
	err = json.Unmarshal(raw, &in)
	return in, err
}

func (s *site) listener() string { return addrPort(s.bridge.Gateway, s.bridge.ListenPort) }
func (s *site) proxy() string    { return addrPort(s.bridge.Gateway, s.bridge.EgressPort) }

func addrPort(addr string, port uint16) string {
	return netip.AddrPortFrom(netip.MustParseAddr(addr), port).String()
}

// addrOf is the address of an installation on the bridge.
func addrOf(t *testing.T, iid string) string {
	t.Helper()
	in, err := here.install(iid)
	if err != nil {
		t.Fatal(err)
	}
	return in.Addr
}

// needs passes over a check the server cannot make, for all to see.
func needs(t *testing.T, what ...string) {
	t.Helper()
	for _, one := range what {
		if slices.Contains(here.lacks, one) {
			t.Skipf("NOT COVERED: this server has no %s", one)
		}
	}
}

// ready has every installation running before a check, whatever the one before has left.
func ready(t *testing.T) {
	t.Helper()
	if err := ours.install(installed()...); err != nil {
		t.Fatal(err)
	}
}

// command runs a program of this server and gives what it printed.
func command(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func run(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := command(name, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// until asks done every fiftieth of a second, and gives how long it took; limit is over: false.
func until(limit time.Duration, done func() bool) (time.Duration, bool) {
	began := time.Now()
	for !done() {
		if time.Since(began) > limit {
			return time.Since(began), false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return time.Since(began), true
}

func containerOf(iid string) string { return "mikan-addon-" + iid }

func isRunning(container string) bool {
	out, err := command("docker", "inspect", "--format", "{{.State.Running}}", container)
	return err == nil && out == "true"
}

// pidOf is the first process of a container, by which its network namespace is entered.
func pidOf(t *testing.T, container string) string {
	t.Helper()
	pid := run(t, "docker", "inspect", "--format", "{{.State.Pid}}", container)
	if n, err := strconv.Atoi(pid); err != nil || n < 1 {
		t.Fatalf("%s has no process: %s", container, pid)
	}
	return pid
}

// restartDocker restarts the daemon and waits until it answers.
func restartDocker(t *testing.T) {
	t.Helper()
	run(t, "systemctl", "restart", "docker")
	if _, ok := until(time.Minute, func() bool { _, err := command("docker", "info"); return err == nil }); !ok {
		t.Fatal("Docker does not come back")
	}
}
