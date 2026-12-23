package proxy

import (
	"cmp"
	"errors"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/egress"
)

// ended waits for the end of a connection and says how long it took.
func ended(t *testing.T, conn net.Conn) time.Duration {
	t.Helper()
	start := time.Now()
	if err := conn.SetReadDeadline(start.Add(time.Minute)); err != nil {
		return 0 // it has ended already
	}
	if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the tunnel is still there after a minute")
	}
	return time.Since(start)
}

// alive says something over a tunnel and wants to hear it back.
func alive(t *testing.T, what string, conn io.ReadWriter) {
	t.Helper()
	go func() { _, _ = conn.Write([]byte{1}) }()
	if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
		t.Errorf("%s: %v", what, err)
	}
}

// What a new policy does not let out any more ends within a second, whatever of it has changed;
// the rest goes on.
func TestPolicyEndsTunnels(t *testing.T) {
	for what, c := range map[string]struct {
		change func(*egress.Doc)
		again  egress.Code // what a new CONNECT gets
		row    egress.Code // how the journal calls the end; "": it does not
	}{
		"the installation is gone": {func(d *egress.Doc) { d.Installs = d.Installs[1:] }, egress.CodeSource, ""},
		"its list is empty":        {func(d *egress.Doc) { d.Installs[0].Rules = nil }, egress.CodeHost, egress.CodeHost},
		"the host is off the list": {func(d *egress.Doc) { d.Installs[0].Rules = d.Installs[0].Rules[1:] }, egress.CodeHost, egress.CodeHost},
		"another port alone":       {func(d *egress.Doc) { d.Installs[0].Rules[0].Ports = []int{8443} }, egress.CodePort, egress.CodePort},
		"the host is the panel's":  {func(d *egress.Doc) { d.Closed.Panel = append(d.Closed.Panel, "api.acme.dev") }, egress.CodePanel, egress.CodePanel},
		"its address is a node's":  {func(d *egress.Doc) { d.Closed.Addrs = append(d.Closed.Addrs, hostAddr.String()) }, egress.CodeAddress, egress.CodeAddress},
		"the budget is gone":       {func(d *egress.Doc) { d.Installs[0].Budget.Limit = 1 }, egress.CodeBudget, egress.CodeBudget},
		"net/fetch took the rest":  {func(d *egress.Doc) { d.Installs[0].Budget.Fetched = 1 << 30 }, egress.CodeBudget, egress.CodeBudget},
		"its address is another's": {func(d *egress.Doc) { d.Installs[0].IID, d.Installs[1].IID = "idle", "crm" }, egress.CodeOK, ""},
	} {
		synctest.Test(t, func(t *testing.T) {
			doc := testDoc()
			doc.Installs[1].Rules, doc.Installs[1].Budget = slices.Clone(doc.Installs[0].Rules), budget(1<<30)
			doc.Installs = append(doc.Installs, egress.Installation{IID: "shop", Addr: "172.30.0.9", Budget: budget(1 << 30), Rules: []egress.Rule{{Host: "a.example.com"}}})
			w := startWorld(t, doc)
			w.know("a.example.com", "198.41.0.5")
			conn := w.open(addrA)
			hello := w.from(addrA) // its ClientHello is still to come
			if code := hello.connect("api.acme.dev:443"); code != egress.CodeOK {
				t.Fatal(code)
			}
			w.takes(pollEvery * 3 / 2) // past the new policy
			dialling := w.from(addrA)
			go func() { _, _ = io.WriteString(dialling, connectLine) }()
			synctest.Wait()
			w.takes(0)
			neighbour := w.from(netip.MustParseAddr("172.30.0.9"))
			if code := neighbour.connect("a.example.com:443"); code != egress.CodeOK {
				t.Fatal(code)
			}
			other, err := neighbour.tls("a.example.com")
			if err != nil {
				t.Fatal(err)
			}

			c.change(&doc)
			doc.Seq++
			w.policyIs(doc)
			start := time.Now()
			ended(t, conn)
			ended(t, hello)
			refused := codeOf(dialling.ask("")) // it still waits for its answer, and hears why
			if took, want := time.Since(start), cmp.Or(c.row, egress.CodeSource); took > time.Second || refused != want {
				t.Errorf("%s: all ended after %s, the connection being made with %q, want %q", what, took, refused, want)
			}
			alive(t, what+": the neighbour", other)
			w.wait(time.Second)
			if code := w.from(addrA).connect("api.acme.dev:443"); code != c.again {
				t.Errorf("%s: a new CONNECT: %q, want %q", what, code, c.again)
			}
			w.stop()
			want := map[string]int64{"crm api.acme.dev:443 ok": 1, "shop a.example.com:443 ok": 1}
			if c.row != "" {
				// The tunnel that was open, the two that were not yet, and the new CONNECT.
				want["crm api.acme.dev:443 "+string(c.row)] = 4
			}
			if got := counts(w.spooled().Rows); !maps.Equal(got, want) {
				t.Errorf("%s: the journal has %v, want %v", what, got, want)
			}
		})
	}
}

// A new policy that lets everything stay changes nothing for what is open.
func TestPolicyKeepsTunnels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doc := testDoc()
		w := startWorld(t, doc)
		conn := w.open(addrA)
		first := w.policy.Load()
		w.wait(10 * time.Second)
		if w.policy.Load() != first {
			t.Error("a file nobody touched was read again")
		}
		for range 5 {
			doc.Seq++
			w.policyIs(doc)
			w.wait(pollEvery)
			alive(t, "after a new policy", conn)
		}
		if got := mustReadStatus(t, w.o.SpoolDir); got.Seq != doc.Seq {
			t.Errorf("the status has seq %d, want %d", got.Seq, doc.Seq)
		}
	})
}

// Without a policy that is wholly right nothing goes out: what is open ends, and the log and the
// status say why. A good one opens the way again.
func TestBadPolicy(t *testing.T) {
	for what, c := range map[string]struct {
		spoil func(path string) error
		words string
	}{
		"no file":    {os.Remove, "policy.json"},
		"not JSON":   {func(path string) error { return os.WriteFile(path, []byte("{"), 0o600) }, "the policy"},
		"empty":      {func(path string) error { return os.WriteFile(path, nil, 0o600) }, "the policy"},
		"half of it": {truncate, "the policy"},
	} {
		synctest.Test(t, func(t *testing.T) {
			doc := testDoc()
			w := startWorld(t, doc)
			conn := w.open(addrA)
			if err := c.spoil(w.policyPath()); err != nil {
				t.Fatal(err)
			}
			if took := ended(t, conn); took > time.Second {
				t.Errorf("%s: the tunnel ended after %s", what, took)
			}
			w.wait(time.Minute)
			if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeSource {
				t.Errorf("%s: %q", what, code)
			}
			st := mustReadStatus(t, w.o.SpoolDir)
			if st.Seq != 0 || !strings.Contains(st.Problems[partPolicy], c.words) || st.Check(time.Now()) == nil {
				t.Errorf("%s: %+v", what, st)
			}
			doc.Seq++
			w.policyIs(doc)
			w.wait(pollEvery)
			if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeOK {
				t.Errorf("%s, then a good one: %q", what, code)
			}
			if st := mustReadStatus(t, w.o.SpoolDir); st.Seq != doc.Seq || len(st.Problems) != 0 {
				t.Errorf("%s, then a good one: %+v", what, st)
			}
			if n := strings.Count(w.log.String(), "part=policy"); n != 2 {
				t.Errorf("%s: %d lines of the log:\n%s", what, n, w.log)
			}
		})
	}
}

// A file the proxy may not read is looked at again and again: once it may, nothing else about the
// file has changed.
func TestUnreadablePolicy(t *testing.T) {
	if os.Geteuid() <= 0 {
		t.Skip("root reads every file, and Windows has no such modes")
	}
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.policyIs(testDoc())
		if err := os.Chmod(w.policyPath(), 0); err != nil {
			t.Fatal(err)
		}
		w.start()
		w.wait(time.Minute)
		if st := mustReadStatus(t, w.o.SpoolDir); st.Seq != 0 || st.Problems[partPolicy] == "" {
			t.Errorf("unreadable: %+v", st)
		}
		if err := os.Chmod(w.policyPath(), 0o600); err != nil {
			t.Fatal(err)
		}
		w.wait(pollEvery)
		if st := mustReadStatus(t, w.o.SpoolDir); st.Seq != 1 {
			t.Errorf("readable: %+v", st)
		}
		if n := strings.Count(w.log.String(), "part=policy"); n != 2 {
			t.Errorf("%d lines of the log:\n%s", n, w.log)
		}
	})
}

func truncate(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw[:len(raw)/2], 0o600)
}
