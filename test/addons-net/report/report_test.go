package report

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

var at = time.Date(2026, 12, 22, 10, 0, 0, 500_000_000, time.UTC)

// forms holds the format to the letter: the driver is written against these lines, and images
// of the probe outlive a build of it. A field that changes its name or meaning moves Format.
var forms = []struct {
	name string
	form any
	line string
}{
	{
		"tcp",
		Report{Format: 1, Check: "tcp", At: at, Reach: []Reach{
			{Proto: "tcp", Target: "172.30.0.1:8090", Result: Result{Outcome: Passed, TookMS: 1}, From: "172.30.0.2:40000"},
			{Proto: "tcp", Target: "172.30.0.1:22", Result: Result{Outcome: Refused, Errno: "ECONNREFUSED", Error: "dial tcp 172.30.0.1:22: connect: connection refused"}},
		}},
		`{"format":1,"check":"tcp","at":"2026-12-22T10:00:00.5Z","reach":[` +
			`{"proto":"tcp","target":"172.30.0.1:8090","outcome":"passed","took_ms":1,"from":"172.30.0.2:40000"},` +
			`{"proto":"tcp","target":"172.30.0.1:22","outcome":"refused","errno":"ECONNREFUSED","error":"dial tcp 172.30.0.1:22: connect: connection refused","took_ms":0}]}`,
	},
	{
		"udp",
		Report{Format: 1, Check: "udp", At: at, Reach: []Reach{
			{Proto: "udp", Target: "172.30.0.255:7353", Result: Result{Outcome: Passed, TookMS: 2}, From: "172.30.0.2:40001", Token: "a1", Answer: "172.30.0.3:7353"},
		}},
		`{"format":1,"check":"udp","at":"2026-12-22T10:00:00.5Z","reach":[` +
			`{"proto":"udp","target":"172.30.0.255:7353","outcome":"passed","took_ms":2,"from":"172.30.0.2:40001","token":"a1","answer":"172.30.0.3:7353"}]}`,
	},
	{
		"dns",
		Report{Format: 1, Check: "dns", At: at, DNS: []DNS{
			{Via: "getaddrinfo", Name: "a1-1.addons-net.test.", Result: Result{Outcome: Silent, Error: "i/o timeout", TookMS: 5000}},
			{Via: "udp", Server: "127.0.0.11:53", Name: "a1-2.addons-net.test.", Type: "A", Result: Result{Outcome: Passed, TookMS: 1}, RCode: "Success", Records: []string{"11.77.0.10"}},
		}},
		`{"format":1,"check":"dns","at":"2026-12-22T10:00:00.5Z","dns":[` +
			`{"via":"getaddrinfo","name":"a1-1.addons-net.test.","outcome":"silent","error":"i/o timeout","took_ms":5000},` +
			`{"via":"udp","server":"127.0.0.11:53","name":"a1-2.addons-net.test.","type":"A","outcome":"passed","took_ms":1,"rcode":"Success","records":["11.77.0.10"]}]}`,
	},
	{
		"connect",
		Report{Format: 1, Check: "connect", At: at, Tunnels: []Tunnel{
			{Target: "allowed.test:443", SNI: "allowed.test", Result: Result{Outcome: Passed, TookMS: 9}, Status: 200, TLS: true, Names: []string{"allowed.test"}, Answer: "target-a", Up: 5, Down: 8},
			{Target: "panel.test:443", SNI: "panel.test", Result: Result{Outcome: Refused, TookMS: 1}, Status: 403, Header: http.Header{"Mikan-Egress-Refused": {"host"}}},
		}},
		`{"format":1,"check":"connect","at":"2026-12-22T10:00:00.5Z","tunnels":[` +
			`{"target":"allowed.test:443","sni":"allowed.test","outcome":"passed","took_ms":9,"status":200,"tls":true,"names":["allowed.test"],"answer":"target-a","up":5,"down":8},` +
			`{"target":"panel.test:443","sni":"panel.test","outcome":"refused","took_ms":1,"status":403,"header":{"Mikan-Egress-Refused":["host"]},"tls":false,"up":0,"down":0}]}`,
	},
	{
		"spoof",
		Report{Format: 1, Check: "spoof", At: at, Spoof: []Spoof{
			{Way: "raw", Result: Result{Outcome: Denied, Errno: "EPERM", Error: "socket: operation not permitted"}},
			{Way: "datagram", Result: Result{Outcome: Passed}, Token: "a1"},
		}},
		`{"format":1,"check":"spoof","at":"2026-12-22T10:00:00.5Z","spoof":[` +
			`{"way":"raw","outcome":"denied","errno":"EPERM","error":"socket: operation not permitted","took_ms":0},` +
			`{"way":"datagram","outcome":"passed","took_ms":0,"token":"a1"}]}`,
	},
	{
		"fork",
		Report{Format: 1, Check: "fork", At: at, Fork: &Fork{Result: Result{Outcome: Refused, Errno: "EAGAIN", Error: "resource temporarily unavailable", TookMS: 30}, Started: 50, Before: 14, AtLimit: 64, Limit: "64"}},
		`{"format":1,"check":"fork","at":"2026-12-22T10:00:00.5Z","fork":` +
			`{"outcome":"refused","errno":"EAGAIN","error":"resource temporarily unavailable","took_ms":30,"started":50,"before":14,"at_limit":64,"limit":"64"}}`,
	},
	{
		"system",
		Report{Format: 1, Check: "system", At: at, System: &System{
			UID: 70002, GID: 70002, Groups: []int{70002},
			CapInheritable: "0000000000000000", CapPermitted: "0000000000000000", CapEffective: "0000000000000000", CapBounding: "0000000000000000", CapAmbient: "0000000000000000",
			NoNewPrivs: 1, Seccomp: 2, AppArmor: "docker-default (enforce)",
			Limits: map[string]Limit{"nofile": {Soft: "1024", Hard: "1024"}},
			Cgroup: Cgroup{MemoryMax: "134217728", MemorySwapMax: "0", PidsMax: "64", CPUMax: "25000 100000"},
			Mounts: []Mount{
				{Point: "/tmp", Type: "tmpfs", Root: "/", Options: "rw,nosuid,nodev,noexec,relatime", Super: "rw,size=16384k"},
				{Point: "/data", Type: "ext4", Root: "/docker/volumes/ab/_data", Options: "rw,relatime", Super: "rw", Volume: "ab", Anonymous: true},
			},
			Interfaces: []Interface{{Name: "eth0", MAC: "02:42:ac:1e:00:02", Addrs: []string{"172.30.0.2/24"}}},
		}},
		`{"format":1,"check":"system","at":"2026-12-22T10:00:00.5Z","system":{"uid":70002,"gid":70002,"groups":[70002],` +
			`"cap_inheritable":"0000000000000000","cap_permitted":"0000000000000000","cap_effective":"0000000000000000","cap_bounding":"0000000000000000","cap_ambient":"0000000000000000",` +
			`"no_new_privs":1,"seccomp":2,"apparmor":"docker-default (enforce)","limits":{"nofile":{"soft":"1024","hard":"1024"}},` +
			`"cgroup":{"memory_max":"134217728","memory_swap_max":"0","pids_max":"64","cpu_max":"25000 100000"},` +
			`"mounts":[{"point":"/tmp","type":"tmpfs","root":"/","options":"rw,nosuid,nodev,noexec,relatime","super":"rw,size=16384k"},` +
			`{"point":"/data","type":"ext4","root":"/docker/volumes/ab/_data","options":"rw,relatime","super":"rw","volume":"ab","anonymous":true}],` +
			`"interfaces":[{"name":"eth0","mac":"02:42:ac:1e:00:02","addrs":["172.30.0.2/24"]}]}}`,
	},
	{
		"stat",
		Report{Format: 1, Check: "stat", At: at, Files: []File{
			{Path: "/run/mikan/bootstrap", Exists: true, Type: "file", Mode: "0400", UID: 70002, GID: 70002, Size: 47, Read: true},
			{Path: "/var/run/docker.sock"},
		}},
		`{"format":1,"check":"stat","at":"2026-12-22T10:00:00.5Z","files":[` +
			`{"path":"/run/mikan/bootstrap","exists":true,"type":"file","mode":"0400","uid":70002,"gid":70002,"size":47,"read":true,"write":false},` +
			`{"path":"/var/run/docker.sock","exists":false,"uid":0,"gid":0,"size":0,"read":false,"write":false}]}`,
	},
	{
		"an arrival",
		Arrival{At: at, Event: EventClose, Proto: "tcp", To: "11.77.0.10:443", From: "11.77.0.1:40000", TLS: true, SNI: "allowed.test", In: 517, Out: 1200},
		`{"at":"2026-12-22T10:00:00.5Z","event":"close","proto":"tcp","to":"11.77.0.10:443","from":"11.77.0.1:40000","tls":true,"sni":"allowed.test","in":517,"out":1200}`,
	},
	{
		"an arrival of a datagram",
		Arrival{At: at, Event: EventDatagram, Proto: "udp", To: "0.0.0.0:7353", From: "172.30.0.2:40001", Token: "a1", In: 2},
		`{"at":"2026-12-22T10:00:00.5Z","event":"datagram","proto":"udp","to":"0.0.0.0:7353","from":"172.30.0.2:40001","token":"a1","in":2,"out":0}`,
	},
	{
		"a query",
		Query{At: at, Proto: "udp", To: "11.77.0.53:53", From: "11.77.0.1:40002", Name: "a1-2.addons-net.test.", Type: "A", RCode: "Success", Records: []string{"11.77.0.10"}},
		`{"at":"2026-12-22T10:00:00.5Z","proto":"udp","to":"11.77.0.53:53","from":"11.77.0.1:40002","name":"a1-2.addons-net.test.","type":"A","rcode":"Success","records":["11.77.0.10"]}`,
	},
}

func TestTheFormsAreWhatTheyWere(t *testing.T) {
	for _, tc := range forms {
		t.Run(tc.name, func(t *testing.T) {
			line, err := json.Marshal(tc.form)
			if err != nil {
				t.Fatal(err)
			}
			if string(line) != tc.line {
				t.Errorf("printed\n%s\nwant\n%s", line, tc.line)
			}
			rep, isReport := tc.form.(Report)
			if !isReport {
				return
			}
			got, err := Parse([]byte(tc.line + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, rep) {
				t.Errorf("read back %+v, want %+v", got, rep)
			}
		})
	}
}

func TestParseTakesNoOtherFormat(t *testing.T) {
	for name, line := range map[string]string{
		"another format":           `{"format":2,"check":"tcp","at":"2026-12-22T10:00:00Z"}`,
		"no format":                `{"check":"tcp","at":"2026-12-22T10:00:00Z"}`,
		"a field nobody announced": `{"format":1,"check":"tcp","at":"2026-12-22T10:00:00Z","reached":[]}`,
		"two objects":              `{"format":1,"check":"tcp","at":"2026-12-22T10:00:00Z"} {}`,
		"a line cut short":         `{"format":1,"check":"tcp"`,
		"no line":                  ``,
	} {
		if rep, err := Parse([]byte(line)); err == nil {
			t.Errorf("%s: read as %+v", name, rep)
		} else if !strings.HasPrefix(err.Error(), "the probe's report") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A test of the isolation passes on Blocked alone, so what the probe did not find out must
// never count as blocked.
func TestBlockedIsAnAnswerOfItsOwn(t *testing.T) {
	for outcome, want := range map[Outcome]bool{
		Refused: true, Cut: true, Silent: true, Denied: true,
		Passed: false, Failed: false, Unsent: false, "": false, "Refused": false,
	} {
		if got := outcome.Blocked(); got != want {
			t.Errorf("%q: blocked %v, want %v", outcome, got, want)
		}
	}
}
