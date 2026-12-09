package addons

import (
	"log/slog"
	"net/http"
	"testing"
	"time"
)

// The panel talks to an addon on its own loopback or bridge address with the addon's Bearer
// token: a proxy from the panel's environment must not carry that request, and its token, out.
func TestAddonRequestsTakeNoProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:3128")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:3128")
	m := New("", "", "1.0.0", slog.New(slog.DiscardHandler), time.Now)
	tr, ok := m.peer.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the addons' client has the default transport, %T, which reads the proxy from the environment", m.peer.Transport)
	}
	req, err := http.NewRequest(http.MethodGet, "http://172.17.0.5:8080/v1/info", nil)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Proxy != nil {
		if u, err := tr.Proxy(req); err != nil || u != nil {
			t.Fatalf("a request to an addon goes through %v (%v)", u, err)
		}
	}
}
