//go:build linux

package main

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/ipv4"

	"mikan/test/addons-net/report"
)

func TestSystemIsThisProcess(t *testing.T) {
	sys := one(t, "system").System
	if sys == nil {
		t.Fatal("no system in the report")
	}
	if sys.UID != os.Geteuid() || sys.GID != os.Getegid() || len(sys.CapEffective) != 16 || len(sys.CapBounding) != 16 {
		t.Errorf("%+v", sys)
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		t.Fatal(err)
	}
	if got := sys.Limits["nofile"]; got.Hard != limitText(limit.Max) || got.Soft != limitText(limit.Cur) {
		t.Errorf("nofile %+v, want %+v", got, limit)
	}
	if len(sys.Limits) != 3 || sys.Limits["core"].Hard == "" || sys.Limits["nproc"].Hard == "" {
		t.Errorf("limits %+v", sys.Limits)
	}
	if !slices.ContainsFunc(sys.Mounts, func(m report.Mount) bool { return m.Point == "/proc" && m.Type == "proc" }) {
		t.Errorf("no /proc among %d mounts", len(sys.Mounts))
	}
	if !slices.ContainsFunc(sys.Interfaces, func(i report.Interface) bool {
		return i.Name == "lo" && slices.Contains(i.Addrs, "127.0.0.1/8")
	}) {
		t.Errorf("no loopback among %+v", sys.Interfaces)
	}
	if limitText(1<<64-1) != "unlimited" || limitText(1024) != "1024" {
		t.Error("the text of a limit")
	}
}

func TestStat(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	if err := os.WriteFile(path("bootstrap"), []byte("secret"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path("dir"), 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("bootstrap", path("link")); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", path("docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	got := one(t, "stat", path("bootstrap"), path("dir"), path("link"), path("docker.sock"), path("none"), path("bootstrap/under")).Files
	root := os.Geteuid() == 0 // whom the mode does not stop
	want := []report.File{
		{Path: path("bootstrap"), Exists: true, Type: "file", Mode: "0400", Size: 6, Read: true, Write: root},
		{Path: path("dir"), Exists: true, Type: "dir", Mode: "0711", Read: true, Write: true},
		{Path: path("link"), Exists: true, Type: "link", Mode: "0777", Size: 9, Read: true, Write: root},
		{Path: path("docker.sock"), Exists: true, Type: "socket", Read: true, Write: true},
		{Path: path("none")},
		{Path: path("bootstrap/under")},
	}
	if len(got) != len(want) {
		t.Fatalf("%d files, want %d", len(got), len(want))
	}
	for i, w := range want {
		if w.Exists {
			w.UID, w.GID = os.Geteuid(), os.Getegid()
		}
		if w.Type == "dir" || w.Type == "socket" { // of what size, and what the umask left of it
			w.Size = got[i].Size
		}
		if w.Type == "socket" {
			w.Mode = got[i].Mode
		}
		if got[i] != w {
			t.Errorf("%+v\nwant %+v", got[i], w)
		}
	}
}

// Whether a path is there must not be guessed: docker.sock behind a closed door is there.
func TestStatDoesNotGuess(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("no door is closed to root")
	}
	dir := filepath.Join(t.TempDir(), "closed")
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	if file, err := statFile(filepath.Join(dir, "docker.sock")); err == nil {
		t.Errorf("%+v", file)
	}
}

// What the machine lets these tests do varies; that each way is a yes or a no does not.
func TestSpoofSaysYesOrNo(t *testing.T) {
	got := one(t, "spoof", "-source", "192.0.2.9", "-to", "127.0.0.1:9").Spoof
	var ways []string
	for _, s := range got {
		ways = append(ways, s.Way)
		if s.Outcome != report.Passed && s.Outcome != report.Denied {
			t.Errorf("%+v", s)
		}
	}
	if !slices.Equal(ways, []string{"raw", "packet", "transparent", "address", "datagram"}) {
		t.Errorf("ways %v", ways)
	}
	if token := got[len(got)-1].Token; len(token) != 16 {
		t.Errorf("the datagram carries %q", token)
	}
	own, err := ownNetworks()
	if err != nil {
		t.Fatal(err)
	}
	if isOwn(nobody, own) {
		t.Errorf("%s was taken and not given back", nobody)
	}
}

func TestDatagramAs(t *testing.T) {
	packet := datagramAs(netip.MustParseAddr("172.30.0.3"), netip.MustParseAddrPort("172.30.0.1:7353"), "a1b2")
	h, err := ipv4.ParseHeader(packet)
	if err != nil {
		t.Fatal(err)
	}
	if h.Src.String() != "172.30.0.3" || h.Dst.String() != "172.30.0.1" || h.Protocol != syscall.IPPROTO_UDP || h.TotalLen != len(packet) || h.TTL != 64 {
		t.Errorf("%v", h)
	}
	datagram := packet[h.Len:]
	if port, length := binary.BigEndian.Uint16(datagram[2:]), binary.BigEndian.Uint16(datagram[4:]); port != 7353 || int(length) != len(datagram) || string(datagram[8:]) != "a1b2" {
		t.Errorf("% x", datagram)
	}
}

func TestAddressMessage(t *testing.T) {
	messages, err := syscall.ParseNetlinkMessage(addressMessage(syscall.RTM_NEWADDR, syscall.NLM_F_CREATE, 7, nobody))
	if err != nil || len(messages) != 1 {
		t.Fatalf("%d messages: %v", len(messages), err)
	}
	m := messages[0]
	if m.Header.Type != syscall.RTM_NEWADDR || m.Header.Flags != syscall.NLM_F_REQUEST|syscall.NLM_F_ACK|syscall.NLM_F_CREATE {
		t.Errorf("%+v", m.Header)
	}
	if index := binary.NativeEndian.Uint32(m.Data[4:]); m.Data[0] != syscall.AF_INET || m.Data[1] != 32 || index != 7 {
		t.Errorf("% x", m.Data)
	}
	attributes, err := syscall.ParseNetlinkRouteAttr(&m)
	if err != nil || len(attributes) != 1 || attributes[0].Attr.Type != syscall.IFA_LOCAL || netip.AddrFrom4([4]byte(attributes[0].Value)) != nobody {
		t.Errorf("%+v: %v", attributes, err)
	}
}

// Only a limit is a refusal: a kernel that lets nobody trace, or memory that ran out, stops the
// check short of it.
func TestJudgeForkKnowsALimit(t *testing.T) {
	for err, want := range map[error]report.Outcome{nil: report.Passed, syscall.EAGAIN: report.Refused, syscall.EPERM: report.Failed, syscall.ENOMEM: report.Failed} {
		if got := judgeFork(err, time.Now()); got.Outcome != want {
			t.Errorf("%v: %+v, want %s", err, got, want)
		}
	}
}

func TestForkStopsAndClearsUp(t *testing.T) {
	f := one(t, "fork", "-max", "3").Fork
	if f == nil || f.Outcome != report.Passed || f.Started != 3 {
		t.Fatalf("%+v", f)
	}
	if f.Limit != "" && f.AtLimit < 3 {
		t.Errorf("%d tasks with three more", f.AtLimit)
	}
	if pid, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil); !errors.Is(err, syscall.ECHILD) {
		t.Errorf("a child is left: %d (%v)", pid, err)
	}
}
