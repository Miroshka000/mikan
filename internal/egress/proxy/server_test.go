package proxy

import (
	"io"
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
			{"an address", "CONNECT 198.41.0.4:443", egress.CodeHost, "other:0"},
			{"an IPv6 address", "CONNECT [2001:4860:4860::8888]:443", egress.CodeHost, "other:0"},
			{"an address in hexadecimal", "CONNECT 0x7f000001:443", egress.CodeHost, "other:0"},
			{"a user before the host", "CONNECT api.acme.dev@evil.example:443", egress.CodeHost, "other:0"},
			{"another port", "CONNECT api.acme.dev:8443", egress.CodePort, "api.acme.dev:8443"},
			{"443 where 465 is open", "CONNECT mail.acme.dev:443", egress.CodePort, "mail.acme.dev:443"},
			{"Telegram on the list", "CONNECT api.telegram.org:443", egress.CodeTelegram, "api.telegram.org:443"},
			{"the panel on the list", "CONNECT PANEL.example.net.:443", egress.CodePanel, "panel.example.net:443"},
			{"a node on the list", "CONNECT n1.example.net:443", egress.CodePanel, "n1.example.net:443"},
			{"a plain request", "GET http://api.acme.dev/private/path?token=s3cret", egress.CodeMethod, "other:0"},
			{"HTTP/2 from the off", "PRI *", egress.CodeMethod, "other:0"},
		} {
			version := " HTTP/1.1\r\nProxy-Authorization: Basic czNjcmV0\r\n\r\n"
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
	})
}
