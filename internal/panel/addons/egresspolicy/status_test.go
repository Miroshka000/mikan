package egresspolicy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"mikan/internal/egress/proxy"
)

// The proxy is given time to start and to take a policy; past it the panel says what is wrong with it.
func TestProxyWatch(t *testing.T) {
	now, spool := noon, t.TempDir()
	w := proxyWatch{spool: spool}
	says := func(seq int64) {
		raw, err := json.Marshal(proxy.Status{Format: proxy.StatusFormat, At: now.UnixMilli(), Listening: true, Seq: seq})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(spool, proxy.StatusFile), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	look := func(name string, seq int64, wrong bool) {
		t.Helper()
		if err := w.look(seq, now); (err != nil) != wrong {
			t.Errorf("%s: %v", name, err)
		}
		now = now.Add(proxyGrace)
	}
	look("it has not started", 7, false)
	look("it does not start", 7, true)
	says(7)
	look("it works", 7, false)
	says(7)
	look("a new policy is written", 8, false)
	says(7)
	look("it has not taken it yet", 8, false)
	says(7)
	look("it does not take it", 8, true)
	says(8)
	look("it has taken it", 8, false)
	if err := (&proxyWatch{}).look(7, now); err != nil {
		t.Errorf("without a spool: %v", err)
	}
}
