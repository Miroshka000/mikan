package proxy

import (
	"bytes"
	"io"
	"maps"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/egress"
)

const connectLine = "CONNECT api.acme.dev:443 HTTP/1.1\r\n\r\n"

// A client that hangs up while its host is dialled leaves its place to another at once: an addon
// that gives up on a host nobody answers at still reaches the rest.
func TestClientGoneWhileDialling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		w.takes(egress.DialTimeout - time.Second)
		var waiting []*addon
		for i := range egress.InstallConns {
			if i == egress.ConnectsPerSecond {
				w.wait(time.Second)
			}
			a := w.from(addrA)
			go func() { _, _ = io.WriteString(a, connectLine) }()
			waiting = append(waiting, a)
		}
		w.wait(egress.ConnectTimeout) // the time for a request is over, and does not end the watch
		w.takes(0)
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeLimit {
			t.Errorf("one more than there are places: %q", code)
		}
		for _, a := range waiting {
			a.Close()
		}
		synctest.Wait()
		if n := len(w.tunnels); n != 0 {
			t.Errorf("%d tunnels are on the list, and nobody waits for one", n)
		}
		conn := w.open(addrA)
		conn.Close()
		w.wait(flushEvery)
		want := map[string]int64{"crm api.acme.dev:443 limit": 1, "crm api.acme.dev:443 ok": 1}
		if got := counts(w.spooled().Rows); !maps.Equal(got, want) {
			t.Errorf("the journal has %v, want %v", got, want)
		}
	})
}

// What a client sends while its host is dialled is the beginning of its tunnel, in its order with
// what came before and after.
func TestHelloWhileDialling(t *testing.T) {
	hello := clientHello(t, "api.acme.dev")
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		w.takes(3 * time.Second)
		got := make(chan []byte, 1)
		w.hostIs(func(conn net.Conn) {
			b := make([]byte, len(hello))
			_, _ = io.ReadFull(conn, b)
			got <- b
		})
		a := w.from(addrA)
		go func() {
			_, _ = a.Write(append([]byte(connectLine), hello[:10]...))
			time.Sleep(time.Second)
			_, _ = a.Write(hello[10:200])
			time.Sleep(time.Second)
			_, _ = a.Write(hello[200:])
		}()
		if code := codeOf(a.ask("")); code != egress.CodeOK {
			t.Fatal(code)
		}
		if b := <-got; !bytes.Equal(b, hello) {
			t.Errorf("the host got %q", b)
		}
	})
}
