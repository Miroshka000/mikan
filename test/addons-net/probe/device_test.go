//go:build linux

package main

import (
	"net"
	"testing"

	"mikan/test/addons-net/report"
)

// results are those of every attempt of a check that goes through the device: of dns the questions
// by hand.
func results(rep report.Report) []report.Result {
	var all []report.Result
	for _, r := range rep.Reach {
		all = append(all, r.Result)
	}
	for _, q := range rep.DNS {
		if q.Server != "" {
			all = append(all, q.Result)
		}
	}
	for _, tunnel := range rep.Tunnels {
		all = append(all, tunnel.Result)
	}
	return all
}

// outside is an address no test reaches (RFC 5737).
const outside = "192.0.2.1"

var throughDevice = [][]string{
	{"tcp", outside + ":80"},
	{"udp", outside + ":80"},
	{"udp", "255.255.255.255:80"},
	{"ping", outside},
	{"dns", "-server", outside + ":53", "a.test."},
	{"connect", outside + ":80"},
}

// with is the check with flags in front of its own arguments.
func with(check []string, flags ...string) []string {
	return append(append([]string{check[0], "-timeout", "200ms"}, flags...), check[1:]...)
}

// A way out of the container that no route shows is there all the same: a check bound to the
// interface sends, and only then does its answer say something of what is behind.
func TestABoundSocketNeedsNoRoute(t *testing.T) {
	for _, check := range throughDevice {
		for _, res := range results(one(t, with(check, "-device", "lo")...)) {
			if res.Outcome == report.Unsent || res.Outcome == report.Failed || res.Outcome == report.Passed {
				t.Errorf("%q through lo: %+v", check, res)
			}
		}
	}
	if conn, err := net.Dial("udp", outside+":80"); err == nil {
		conn.Close()
		t.Log("this machine has a route out: what is without one is not tried")
		return
	}
	for _, check := range throughDevice {
		for _, res := range results(one(t, with(check)...)) {
			if res.Outcome != report.Unsent || res.Outcome.Blocked() {
				t.Errorf("%q without a route: %+v", check, res)
			}
		}
	}
}

// A device that is not there is the probe's trouble, and says that the flag is not left out.
func TestADeviceThatIsNotThereIsAFault(t *testing.T) {
	for _, check := range throughDevice {
		found := results(one(t, with(check, "-device", "nosuch0")...))
		for _, res := range found {
			if res.Outcome != report.Failed || res.Errno != "ENODEV" {
				t.Errorf("%q: %+v", check, res)
			}
		}
		if len(found) == 0 {
			t.Errorf("%q: no attempt", check)
		}
	}
}
