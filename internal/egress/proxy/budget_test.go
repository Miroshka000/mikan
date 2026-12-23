package proxy

import (
	"crypto/tls"
	"io"
	"maps"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/egress"
)

// With the last byte of the budget every tunnel of the installation ends, the silent ones too, and
// a new one waits for tomorrow. What came in past the end is no more than a chunk each way of each
// tunnel, and the host and the addon did not get even that.
func TestBudgetEndsTunnels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const limit = 5 << 20
		doc := testDoc()
		doc.Installs[0].Budget = budget(limit)
		doc.Installs[1].Rules, doc.Installs[1].Budget = doc.Installs[0].Rules, budget(1<<30)
		w := newWorld(t)
		w.policyIs(doc)
		time.Sleep(23*time.Hour + 59*time.Minute) // of the day, before the proxy starts
		w.start()
		neighbour, silent := w.open(addrB), w.open(addrA)
		w.hostIs(source(t))
		first, second := w.open(addrA), w.open(addrA)
		go func() { _, _ = io.Copy(io.Discard, second) }()
		ended(t, first)
		if took := ended(t, silent); took != 0 {
			t.Errorf("the silent tunnel ended %s later", took)
		}
		resp := w.from(addrA).ask(connectLine)
		until := time.Now().Truncate(24 * time.Hour).Add(24 * time.Hour)
		if codeOf(resp) != egress.CodeBudget || resp.Header.Get("Retry-After") != seconds(time.Until(until)) {
			t.Errorf("a new CONNECT with %s of the day left: %+v", time.Until(until), resp)
		}
		alive(t, "the neighbour", neighbour)
		w.wait(flushEvery)

		batch := w.spooled()
		want := map[string]int64{"crm api.acme.dev:443 ok": 3, "crm api.acme.dev:443 budget": 4}
		if got := counts(batch.Rows); !maps.Equal(got, want) {
			t.Errorf("the journal has %v, want %v", got, want)
		}
		var carried, counted, passed int64
		for _, r := range batch.Rows {
			if r.IID == "crm" {
				carried += r.Up + r.Down
			}
		}
		for _, r := range batch.Readings {
			if r.IID == "crm" {
				counted = max(counted, r.Bytes)
			}
		}
		for _, host := range w.hosts()[1:] { // the first is the neighbour's
			passed += host.got.Load()
		}
		for _, conn := range []*tls.Conn{silent, first, second} {
			passed += conn.NetConn().(*addon).got.Load() - int64(len(established))
		}
		if counted < limit || counted > limit+3*2*chunk || carried != counted || passed >= limit {
			t.Errorf("%d bytes on the odometer, %d in the journal, %d went on, of a budget of %d", counted, carried, passed, limit)
		}

		w.wait(time.Until(until))
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeOK {
			t.Errorf("tomorrow: %q", code)
		}
	})
}

// The odometer lives in memory: after a restart the policy brings back what the panel has of it,
// and a budget that was used up stays so.
func TestBudgetAfterARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doc := testDoc()
		doc.Installs[0].Budget = budget(1 << 20)
		w := startWorld(t, doc)
		w.hostIs(source(t))
		ended(t, w.open(addrA))
		w.stop()
		readings := w.spooled().Readings
		if len(readings) != 1 || readings[0].Bytes < 1<<20 {
			t.Fatalf("%+v", readings)
		}
		doc.Installs[0].Budget.Metered = readings[0].Bytes
		doc.Seq++
		w.policyIs(doc)
		w.restart()
		synctest.Wait()
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeBudget {
			t.Errorf("after a restart: %q", code)
		}
		w.wait(flushEvery)
		if batch := w.spooled(); len(batch.Readings) != 0 {
			t.Errorf("the panel gets back what it has: %+v", batch.Readings)
		}
	})
}

// A budget of nothing lets nothing out.
func TestNoBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		doc := testDoc()
		doc.Installs[0].Budget.Limit = 0
		w := startWorld(t, doc)
		for _, host := range []string{"api.acme.dev:443", "evil.example:443"} {
			if code := w.from(addrA).connect(host); code != egress.CodeBudget {
				t.Errorf("%s: %q", host, code)
			}
		}
		for range egress.ConnectsPerSecond {
			w.from(addrA).connect("evil.example:443")
		}
		if code := w.from(addrA).connect("api.acme.dev:443"); code != egress.CodeLimit {
			t.Errorf("one too many of a second: %q", code)
		}
		if len(w.lookups()) != 0 {
			t.Errorf("DNS was asked for %q", w.lookups())
		}
	})
}
