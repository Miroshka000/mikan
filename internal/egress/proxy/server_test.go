package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/egress"
)

// A host of the list is reached, and what went either way is counted to the byte: by the journal,
// and by the odometer.
func TestTunnel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		conn := w.open(addrA)
		line := make([]byte, 100_000)
		go func() { _, _ = conn.Write(line) }()
		if _, err := io.ReadFull(conn, line); err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if n := len(w.tunnels); n != 0 {
			t.Errorf("%d tunnels are on the list after the end", n)
		}
		host := w.hosts()[0]
		w.stop()

		batch := w.spooled()
		if len(batch.Rows) != 1 || len(batch.Readings) != 1 {
			t.Fatalf("%+v", batch)
		}
		want := egress.Row{IID: "crm", Hour: time.Now().Truncate(time.Hour).Unix(), Host: "api.acme.dev", Port: 443, Result: egress.CodeOK,
			Conns: 1, Up: host.got.Load(), Down: host.sent.Load()}
		if row := batch.Rows[0]; row != want || row.Up < 100_000 || row.Down < 100_000 {
			t.Errorf("%+v, want %+v", row, want)
		}
		if r := batch.Readings[0]; r != (egress.Reading{IID: "crm", Day: egress.Day(time.Now()), Bytes: want.Up + want.Down}) {
			t.Errorf("the odometer: %+v", r)
		}
		if asked := w.lookups(); len(asked) != 1 || asked[0] != "api.acme.dev" {
			t.Errorf("DNS was asked for %q", asked)
		}
	})
}

// What breaks a rule is refused with the code of the first one it breaks, in the contract's order,
// and no name goes to DNS before every rule on it is kept.
func TestRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		for _, c := range []struct {
			what, sent string
			code       egress.Code
			host       string // in the journal, with the port
		}{
			{"a host off the list", "CONNECT evil.example:443", egress.CodeHost, "evil.example:443"},
			{"a name below a host of the list", "CONNECT x.api.acme.dev:443", egress.CodeHost, "x.api.acme.dev:443"},
			{"the base of a mask", "CONNECT example.com:443", egress.CodeHost, "example.com:443"},
			{"two labels under a mask", "CONNECT a.b.example.com:443", egress.CodeHost, "a.b.example.com:443"},
			{"a name of Telegram off the list", "CONNECT t.me:443", egress.CodeHost, "t.me:443"},
			{"a name of the panel's zone off the list", "CONNECT a.panel.example.net:443", egress.CodeHost, "a.panel.example.net:443"},
			{"a node off the list", "CONNECT n2.nodes.example:443", egress.CodeHost, "n2.nodes.example:443"},
			{"an address", "CONNECT 198.41.0.4:443", egress.CodeHost, "other:0"},
			{"an IPv6 address", "CONNECT [2001:4860:4860::8888]:443", egress.CodeHost, "other:0"},
			{"an address in hexadecimal", "CONNECT 0x7f000001:443", egress.CodeHost, "other:0"},
			{"a user before the host", "CONNECT api.acme.dev@evil.example:443", egress.CodeHost, "other:0"},
			{"another port", "CONNECT api.acme.dev:8443", egress.CodePort, "api.acme.dev:8443"},
			{"443 where 465 is open", "CONNECT mail.acme.dev:443", egress.CodePort, "mail.acme.dev:443"},
			{"Telegram on the list", "CONNECT api.telegram.org:443", egress.CodeTelegram, "api.telegram.org:443"},
			{"the panel on the list", "CONNECT PANEL.example.net.:443", egress.CodePanel, "panel.example.net:443"},
			{"a node on the list", "CONNECT n1.example.net:443", egress.CodePanel, "n1.example.net:443"},
			{"a plain request", "GET http://api.acme.dev/" + secret + "?token=" + secret, egress.CodeMethod, "other:0"},
			{"HTTP/2 from the off", "PRI *", egress.CodeMethod, "other:0"},
		} {
			version := " HTTP/1.1\r\nProxy-Authorization: Bearer " + secret + "\r\n\r\n"
			if c.what == "HTTP/2 from the off" {
				version = " HTTP/2.0\r\n\r\nSM\r\n\r\n"
			}
			resp := w.from(addrA).ask(c.sent + version)
			if code := codeOf(resp); code != c.code || resp.StatusCode != egress.Statuses[c.code] {
				t.Errorf("%s: %q, want %q", c.what, code, c.code)
			}
			w.wait(flushEvery) // and the bucket of CONNECTs is full again
			if rows := w.spooled().Rows; len(rows) != 1 || counts(rows)["crm "+c.host+" "+string(c.code)] != 1 {
				t.Errorf("%s: the journal has %+v", c.what, rows)
			}
		}
		if asked := w.lookups(); len(asked) != 0 || len(w.hosts()) != 0 {
			t.Errorf("DNS was asked for %q", asked)
		}
		if log := w.log.String(); strings.Contains(log, secret) || strings.Contains(log, "evil.example") {
			t.Errorf("a request is in the log:\n%s", log)
		}
	})
}

// A name of the list may lead anywhere its owner likes: the address is judged at the connection,
// whatever form it is written in, and none of the server's own, the bridge's, a node's, Telegram's or
// a private network's gets one.
func TestClosedAddresses(t *testing.T) {
	for what, addrs := range map[string][]string{
		"loopback":                   {"127.0.0.1"},
		"loopback in IPv6":           {"::1"},
		"a cloud's metadata":         {"169.254.169.254"},
		"Alibaba's metadata":         {"100.100.100.200"},
		"AWS's metadata in IPv6":     {"fd00:ec2::254"},
		"private networks":           {"10.0.0.5", "172.16.0.9", "192.168.1.1"},
		"a carrier's NAT":            {"100.64.0.1"},
		"another addon":              {addrB.String()},
		"the gateway":                {"172.30.0.1"},
		"this server":                {serverAddr.String()},
		"this server in IPv6":        {"2a01:4f8:c0c:1::1"},
		"this server, mapped":        {"::ffff:203.0.114.77"},
		"this server through NAT64":  {"64:ff9b::cb00:724d"},
		"this server through 6to4":   {"2002:cb00:724d::1"},
		"a node":                     {"203.0.114.7"},
		"Telegram":                   {"149.154.167.220"},
		"Telegram in IPv6":           {"2001:67c:4e8:f004::9"},
		"closed ones and one down":   {"10.0.0.5", "198.41.0.66"},
		"one down before closed one": {"198.41.0.66", "10.0.0.5"},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := startWorld(t, testDoc()) // each its own: an answer of DNS stands for minutes
				w.know("api.acme.dev", addrs...)
				w.breaks("198.41.0.66")
				if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeAddress {
					t.Errorf("%q", code)
				}
				w.wait(flushEvery)
				if got := counts(w.spooled().Rows); !maps.Equal(got, map[string]int64{"crm api.acme.dev:443 address": 1}) {
					t.Errorf("the journal has %v", got)
				}
				if len(w.hosts()) != 0 {
					t.Error("a closed address got a connection")
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		w.know("api.acme.dev", "10.0.0.5", hostAddr.String())
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeOK {
			t.Errorf("an open address behind a closed one: %q", code)
		}
	})
}

// Who owns a host of the list cannot go through the internet's addresses for those of the nodes: the
// answer that led to one stands for the day, and the panel hears of the name by the spool.
func TestNameThatLedToANode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		w.know("a.example.com", "203.0.114.7")
		for _, wait := range []time.Duration{0, egress.NameHold, time.Hour} {
			w.wait(wait)
			if code := w.from(addrA).connect("a.example.com:443"); code != egress.CodeAddress {
				t.Errorf("after %s: %q", wait, code)
			}
			w.know("a.example.com", hostAddr.String())
		}
		if asked := w.lookups(); len(asked) != 1 {
			t.Errorf("DNS was asked for %q", asked)
		}
		w.wait(flushEvery)
		if got := w.spooled().Closed; !slices.Equal(got, []egress.ClosedName{{IID: "crm", Host: "*.example.com"}}) {
			t.Errorf("the panel hears of %+v", got)
		}
	})
}

// A panel behind a NAT has its public address on no interface: it is known by the panel's names.
func TestClosedAddressOfThePanel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.know("panel.example.net", "198.41.9.9")
		w.know("api.acme.dev", "198.41.9.9")
		w.policyIs(testDoc())
		w.start()
		synctest.Wait()
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeAddress {
			t.Errorf("the panel's address by another name: %q", code)
		}
	})
}

// A host that is allowed and does not answer is no refusal: the status says so and no header. The
// journal has the reason.
func TestFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		for _, c := range []struct {
			what string
			set  func()
			code egress.Code
		}{
			{"a name DNS does not know", func() { w.know("api.acme.dev") }, egress.CodeDNS},
			{"nobody listens", func() { w.know("api.acme.dev", "198.41.0.66"); w.breaks("198.41.0.66") }, egress.CodeConnect},
			{"no answer in time", func() { w.takes(time.Hour) }, egress.CodeTimeout},
		} {
			c.set()
			start := time.Now()
			resp := w.from(addrA).ask(connectLine)
			if resp == nil || resp.StatusCode != egress.Statuses[c.code] || len(resp.Header[egress.RefusedHeader]) != 0 {
				t.Errorf("%s: %+v", c.what, resp)
			}
			if took := time.Since(start); took > egress.DialTimeout {
				t.Errorf("%s: the answer took %s", c.what, took)
			}
			w.wait(flushEvery)
			if got := counts(w.spooled().Rows); !maps.Equal(got, map[string]int64{"crm api.acme.dev:443 " + string(c.code): 1}) {
				t.Errorf("%s: the journal has %v", c.what, got)
			}
		}
	})
}

// What is no request for a tunnel has a status of HTTP and no code of the contract, nor a row.
func TestBadRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		for sent, status := range map[string]int{
			"CONNECT api.acme.dev HTTP/1.1\r\n\r\n":     http.StatusBadRequest,
			"\x16\x03\x01\x02\x00\x01\x00\x01\xfc\n":    http.StatusBadRequest,
			"CONNECT api.acme.dev:443 HTTP/2.0\r\n\r\n": http.StatusHTTPVersionNotSupported,
			connectOf(egress.ConnectMaxBytes + 1):       http.StatusRequestHeaderFieldsTooLarge,
		} {
			resp := w.from(addrA).ask(sent)
			if resp == nil || resp.StatusCode != status || len(resp.Header[egress.RefusedHeader]) != 0 {
				t.Errorf("%.40q: %+v", sent, resp)
			}
		}
		w.wait(flushEvery)
		if rows := w.spooled().Rows; len(rows) != 0 || len(w.lookups()) != 0 {
			t.Errorf("the journal has %+v, DNS was asked for %q", rows, w.lookups())
		}
	})
}

// An address no installation has is nobody's: it is refused before a look at the host, and the
// journal has no row for it. So is every address while there is no policy.
func TestNobody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.start()
		synctest.Wait()
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeSource {
			t.Errorf("without a policy: %q", code)
		}
		w.policyIs(testDoc())
		w.wait(pollEvery)
		for _, addr := range []string{"172.30.0.9", "172.30.0.1", "127.0.0.1", "203.0.113.9", "::1", "::ffff:172.30.0.9"} {
			for sent, want := range map[string]egress.Code{
				"CONNECT api.acme.dev:443 HTTP/1.1\r\n\r\n": egress.CodeSource,
				"CONNECT evil.example:443 HTTP/1.1\r\n\r\n": egress.CodeSource,
				"GET http://api.acme.dev/ HTTP/1.1\r\n\r\n": egress.CodeMethod,
			} {
				if code := codeOf(w.from(addrOf(tcpAddr(net.JoinHostPort(addr, "1")))).ask(sent)); code != want {
					t.Errorf("%s, %.30q: %q, want %q", addr, sent, code, want)
				}
			}
		}
		addon := w.from(addrA)
		if code := addon.connect("api.acme.dev:443"); code != egress.CodeOK {
			t.Errorf("an installation's address: %q", code)
		}
		synctest.Wait()
		addon.Close() // without a word, which breaks no rule
		synctest.Wait()
		w.stop()
		if got := counts(w.spooled().Rows); !maps.Equal(got, map[string]int64{"crm api.acme.dev:443 ok": 1}) || len(w.lookups()) != 1 {
			t.Errorf("the journal has %v, DNS was asked for %q", got, w.lookups())
		}
	})
}

// A connection counts from its accept on: 32 that have not said a word are as many as an
// installation has, and its neighbour does not notice.
func TestConnectionLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		var silent []*addon
		for range egress.InstallConns {
			silent = append(silent, w.from(addrA))
		}
		resp := w.from(addrA).ask(connectLine)
		if codeOf(resp) != egress.CodeLimit || resp.Header.Get("Retry-After") != "1" {
			t.Errorf("connection %d: %+v", egress.InstallConns+1, resp)
		}
		if code := w.from(addrB).connect("api.acme.dev:443"); code != egress.CodeHost {
			t.Errorf("another installation: %q", code)
		}
		silent[0].Close()
		synctest.Wait()
		next := w.from(addrA)
		if code := next.connect("api.acme.dev:443"); code != egress.CodeOK {
			t.Errorf("once one has ended: %q", code)
		}
		synctest.Wait()
		next.Close()
		w.wait(flushEvery)
		want := map[string]int64{"crm api.acme.dev:443 limit": 1, "crm api.acme.dev:443 ok": 1, "idle api.acme.dev:443 host": 1}
		if got := counts(w.spooled().Rows); !maps.Equal(got, want) {
			t.Errorf("the journal has %v, want %v", got, want)
		}
	})
}

// Those over the limit have an end as well: the kernel lets 64 of an address by, and so does the
// proxy, which hangs up on the next one without a word.
func TestConnectionsOfAnAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		for range egress.GatewayConnsPerAddress {
			w.from(addrA)
		}
		if code := w.from(addrA).connect("api.acme.dev:443"); code != "" {
			t.Errorf("connection %d: %q", egress.GatewayConnsPerAddress+1, code)
		}
		if code := w.from(addrB).connect("api.acme.dev:443"); code != egress.CodeHost {
			t.Errorf("another installation: %q", code)
		}
	})
}

// An installation asks for so many tunnels in a second and no more, those it is refused among them.
func TestConnectRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		for i := range egress.ConnectsPerSecond {
			if code := w.from(addrA).connect("evil.example:443"); code != egress.CodeHost {
				t.Fatalf("CONNECT %d: %q", i+1, code)
			}
		}
		for _, target := range []string{"api.acme.dev:443", "evil.example:443"} { // the limit comes before the list
			if code := w.from(addrA).connect(target); code != egress.CodeLimit {
				t.Errorf("one more, to %s: %q", target, code)
			}
		}
		if code := w.from(addrB).connect("api.acme.dev:443"); code != egress.CodeHost {
			t.Errorf("another installation: %q", code)
		}
		w.wait(time.Second / egress.ConnectsPerSecond)
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeOK {
			t.Errorf("a moment later: %q", code)
		}
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeLimit {
			t.Errorf("and another: %q", code)
		}
	})
}

// A CONNECT has five seconds from the accept on, however busy the client looks.
func TestSlowConnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		start := time.Now()
		slow := w.from(addrA)
		var closed time.Time
		for _, b := range []byte(connectLine) {
			if _, err := slow.Write([]byte{b}); err != nil {
				closed = time.Now()
				break
			}
			time.Sleep(time.Second / 4)
		}
		if took := closed.Sub(start); closed.IsZero() || took < egress.ConnectTimeout || took > egress.ConnectTimeout+time.Second/4 {
			t.Errorf("closed after %s", took)
		}
		w.wait(flushEvery)
		if rows := w.spooled().Rows; len(rows) != 0 {
			t.Errorf("the journal has %+v", rows)
		}
	})
}

// The bridge may come after the proxy, and the proxy waits for its address: it says so once, and
// serves as soon as it has it.
func TestBindAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.policyIs(testDoc())
		start, tries := time.Now(), 0
		w.bind = func(context.Context) (net.Listener, error) {
			if tries++; time.Since(start) < 12*time.Second {
				return nil, &net.OpError{Op: "listen", Err: syscall.EADDRNOTAVAIL}
			}
			return w.ln, nil
		}
		w.start()
		w.wait(11 * time.Second)
		if st := mustReadStatus(t, w.o.SpoolDir); st.Listening || st.Seq != 1 || st.Check(time.Now()) == nil {
			t.Errorf("without a bridge: %+v", st)
		}
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeOK {
			t.Errorf("with one: %q", code)
		}
		if took := time.Since(start); took != 15*time.Second || tries != 4 {
			t.Errorf("%d tries in %s", tries, took)
		}
		if err := mustReadStatus(t, w.o.SpoolDir).Check(time.Now()); err != nil {
			t.Errorf("with one: %v", err)
		}
		if n := strings.Count(w.log.String(), "part=listener"); n != 2 {
			t.Errorf("%d lines of the log, want one for the start and one for the end:\n%s", n, w.log)
		}
	})
}

// No descriptors for one more connection is no reason to give up the address.
func TestAcceptAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld(t)
		w.policyIs(testDoc())
		failing := &failingListener{pipes: w.ln, left: 30}
		w.bind = func(context.Context) (net.Listener, error) { return failing, nil }
		w.start()
		w.wait(time.Second)
		if st := mustReadStatus(t, w.o.SpoolDir); st.Listening || !strings.Contains(st.Problems[partListener], errNoFiles.Error()) {
			t.Errorf("%+v", st)
		}
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeOK {
			t.Errorf("%q", code)
		}
		if st := mustReadStatus(t, w.o.SpoolDir); !st.Listening {
			t.Errorf("%+v", st)
		}
		if n := strings.Count(w.log.String(), "part=listener"); n != 2 {
			t.Errorf("%d lines of the log:\n%s", n, w.log)
		}
	})
}

var errNoFiles = errors.New("too many open files")

type failingListener struct {
	*pipes
	left int
}

func (l *failingListener) Accept() (net.Conn, error) {
	if l.left--; l.left >= 0 {
		return nil, &net.OpError{Op: "accept", Err: errNoFiles}
	}
	return l.pipes.Accept()
}

// A proxy that is told to stop ends its tunnels at once and leaves nothing behind that the panel
// does not have.
func TestStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		conn := w.open(addrA)
		w.from(addrA) // says nothing
		w.takes(time.Hour)
		waiting := w.from(addrA)
		go func() { _, _ = io.WriteString(waiting, connectLine) }()
		synctest.Wait()
		start := time.Now()
		w.stop()
		if took := time.Since(start); took != 0 {
			t.Errorf("it took %s", took)
		}
		if _, err := conn.Read(make([]byte, 1)); err == nil {
			t.Error("the tunnel is still there")
		}
		host := w.hosts()[0]
		batch := w.spooled()
		if len(batch.Rows) == 0 || len(batch.Readings) != 1 || batch.Readings[0].Bytes != host.got.Load()+host.sent.Load() {
			t.Errorf("%+v, want %d bytes up and %d down", batch, host.got.Load(), host.sent.Load())
		}
	})
}

// lateEnd is a context that ends as the proxy's may: what waits for its end hears of it one after
// another, in the order it asked.
type lateEnd struct {
	context.Context
	done chan struct{}
	hear []func()
}

func (l *lateEnd) Done() <-chan struct{} { return l.done }

func (l *lateEnd) Err() error {
	select {
	case <-l.done:
		return context.Canceled
	default:
		return nil
	}
}

// AfterFunc has package context ask here for the end.
func (l *lateEnd) AfterFunc(f func()) func() bool {
	l.hear = append(l.hear, f)
	return func() bool { return false }
}

// A proxy that stops resets a connection before the tunnel has heard of the end. That is no fault of
// the client's, and the journal has no row of it.
func TestStopIsNoFaultOfTheClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		synctest.Wait() // the policy is read
		near, far := net.Pipe()
		p, ok := w.gate.enter(addrA)
		if !ok {
			t.Fatal("the gate is closed")
		}
		life, served := &lateEnd{Context: context.Background(), done: make(chan struct{})}, make(chan struct{})
		go func() {
			defer close(served)
			w.serve(life, &client{conn: far, addr: addrA, pass: p})
		}()
		a := &addon{tapped: &tapped{Conn: near}, r: bufio.NewReader(near), w: w}
		if code := a.connect("api.acme.dev:443"); code != egress.CodeOK {
			t.Fatal(code)
		}
		synctest.Wait()
		close(life.done)
		for _, f := range life.hear {
			f()
			synctest.Wait()
		}
		<-served
		w.gate.leave(p)
		w.stop()
		if got := counts(w.spooled().Rows); len(got) > 0 {
			t.Errorf("the journal has %v", got)
		}
	})
}
