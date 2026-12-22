package app

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"mikan/internal/egress"
)

// The panel takes in what the egress proxy left in its spool before the panel was up, while addons v3
// are on: into the journal and the budget of the day, and out of the spool.
func TestPanelTakesInWhatAddonsSentOut(t *testing.T) {
	spool := t.TempDir()
	h := newHarness(t, func(o *Options) { o.AddonsV3, o.EgressSpool = true, spool })
	for _, q := range []string{
		`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/crm', '1.0.0', 1)`,
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT 'crm', ref, 'local', 3, version, 'sha256:build', sha256, 'local', 'running', 1, 1 FROM addon_manifests`,
	} {
		if _, err := h.st.DB.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	proxy, err := egress.NewJournal(spool)
	if err != nil {
		t.Fatal(err)
	}
	proxy.Add(egress.Row{IID: "crm", Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Conns: 1, Up: 20, Down: 22}, h.now)
	if err := proxy.Flush([]egress.Reading{{IID: "crm", Day: egress.Day(h.now), Bytes: 42}}, h.now); err != nil {
		t.Fatal(err)
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var running sync.WaitGroup
	running.Go(func() { runAll(ctx, h.p.addonV3Workers...) })
	left := func() int {
		files, err := os.ReadDir(spool)
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}
	for deadline := time.Now().Add(10 * time.Second); left() > 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	running.Wait()

	var journal, budget int64
	if err := h.st.DB.QueryRowContext(context.Background(), `SELECT (SELECT up + down FROM addon_egress_log WHERE iid = 'crm' AND host = 'api.acme.dev'),
		(SELECT used FROM addon_budget_use WHERE iid = 'crm' AND budget = 'egress_mib_per_day')`).Scan(&journal, &budget); err != nil {
		t.Fatal(err)
	}
	if journal != 42 || budget != 42 || left() != 0 {
		t.Errorf("%d bytes in the journal, %d of the budget, %d files left", journal, budget, left())
	}
}

// Where addons v3 are off, or have no egress proxy, the panel looks into no spool.
func TestPanelWithoutAnEgressProxy(t *testing.T) {
	workers := func(on bool, spool string) int {
		return len(newHarness(t, func(o *Options) { o.AddonsV3, o.EgressSpool = on, spool }).p.addonV3Workers)
	}
	if n := workers(false, t.TempDir()); n != 0 {
		t.Errorf("%d workers of addons v3 while they are off", n)
	}
	if with, without := workers(true, t.TempDir()), workers(true, ""); with != without+1 {
		t.Errorf("%d workers with an egress proxy, %d without", with, without)
	}
}
