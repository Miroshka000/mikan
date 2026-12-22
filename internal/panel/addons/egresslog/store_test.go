package egresslog

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"mikan/internal/egress"
)

func (w *world) record(iid string, f Fetch) {
	w.t.Helper()
	if err := w.log.RecordFetch(context.Background(), iid, f); err != nil {
		w.t.Fatal(err)
	}
}

// The requests of net/fetch stand in the journal beside the proxy's connections, a row a host, port
// and result an hour, and with_secret counts those a secret went with. One that named no host by a DNS
// name goes to other without a port. The journal has the host of a request and nothing more of it.
func TestRecordFetch(t *testing.T) {
	w := newWorld(t, "crm")
	w.proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1, Up: 1, Down: 1}, w.now)
	w.flush()
	w.ingest()
	w.record("crm", Fetch{Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, WithSecret: true, Up: 10, Down: 100})
	w.record("crm", Fetch{Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, WithSecret: true, Up: 1, Down: 2})
	w.record("crm", Fetch{Host: "api.acme.dev", Port: 443, Up: 3, Down: 4}) // the addon hung up: it had gone out all the same
	w.record("crm", Fetch{Host: "api.acme.dev", Port: 443, Result: egress.CodeTooLarge, Up: 5, Down: 6})
	w.record("crm", Fetch{Port: 8443, Result: egress.CodeHost})
	w.record("none", Fetch{Host: "api.acme.dev", Port: 443, Result: egress.CodeOK})
	w.wantJournal("crm 0 api.acme.dev:443 fetch ok 3 14 106 2", "crm 0 api.acme.dev:443 fetch too_large 1 5 6 0",
		"crm 0 api.acme.dev:443 proxy ok 1 1 1 0", "crm 0 other:0 fetch host 1 0 0 0")
}

// Both ways out share the rows of an hour: net/fetch finds it as full as the proxy left it.
func TestRecordFetchInAFullHour(t *testing.T) {
	w := newWorld(t, "crm")
	for i := range hourRows {
		w.proxy.Add(egress.Row{IID: "crm", Host: fmt.Sprintf("h%d.acme.dev", i), Port: 443, Result: egress.CodeOK, Conns: 1}, w.now)
	}
	w.flush()
	w.ingest()
	w.record("crm", Fetch{Host: "a.example.com", Mask: "*.example.com", Port: 443, Result: egress.CodeOK, WithSecret: true, Up: 1})
	w.record("crm", Fetch{Host: "b.example.com", Mask: "*.example.com", Port: 443, Result: egress.CodeOK, Up: 1})
	w.record("crm", Fetch{Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Up: 1})
	got := w.lines(`SELECT concat_ws(' ', host || ':' || port, conns, up, with_secret) FROM addon_egress_log WHERE kind = 'fetch' ORDER BY host`)
	if want := "*.example.com:443 2 2 1, other:0 1 1 0"; strings.Join(got, ", ") != want {
		t.Errorf("%q, want %s", got, want)
	}
}
