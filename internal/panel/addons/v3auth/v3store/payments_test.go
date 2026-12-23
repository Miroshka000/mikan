package v3store

import (
	"context"
	"testing"

	"mikan/internal/panel/store"
)

// The build of an update stands for its adapter once the host runs it, before its handshake, and an
// adapter whose new version takes no payments is one no longer.
func TestPaymentAdapterOfTheBuildThatRuns(t *testing.T) {
	const ref, now, next = "getmikan/pay", "sha256:now", "sha256:next"
	for _, tt := range []struct {
		name     string
		nextPays bool
		running  string // the image the host runs, "" for none
		version  string // whose manifest stands, "" for no adapter
	}{
		{"nothing runs", true, "", "1.0.0"},
		{"the build before", true, now, "1.0.0"},
		{"the update", true, next, "1.1.0"},
		{"an update without payments", false, next, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st, host := openStore(t), NewHostTable()
			sums := map[string]string{"1.0.0": addManifest(t, st, ref, "1.0.0"), "1.1.0": addManifest(t, st, ref, "1.1.0")}
			exec(t, st, `INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
				VALUES ('pay', $1, $2, 'official', 3, '1.0.0', $3, $4, 'catalog', 'running', 1, 1)`, ref, publisherFP, now, sums["1.0.0"])
			exec(t, st, `INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, payment_provider, approved_at)
				VALUES ('pay', 'current', 1, 'active', $1, $2, repeat('c', 64), true, 1), ('pay', 'next', 1, 'active', $3, $4, repeat('c', 64), $5, 1)`,
				now, sums["1.0.0"], next, sums["1.1.0"], tt.nextPays)
			if tt.running != "" {
				host.Run("pay", HostRuntime{Epoch: 2, RunningDigest: tt.running, Addr: bridgeAddr}, "", "")
			}
			read, err := NewPayments(st.Q, host).Adapters(context.Background(), "", []string{sums["1.0.0"]})
			if err != nil {
				t.Fatal(err)
			}
			if body, named := read.Manifests[sums["1.0.0"]]; !named || len(body) > 0 || len(read.Manifests[sums["1.1.0"]]) == 0 {
				t.Errorf("the manifests: want the known one empty and the other whole, got %d and %d bytes", len(body), len(read.Manifests[sums["1.1.0"]]))
			}
			if tt.version == "" {
				if len(read.Adapters) > 0 {
					t.Errorf("still an adapter: %+v", read.Adapters)
				}
				return
			}
			if len(read.Adapters) != 1 || read.Adapters[0].Grant.ManifestSHA256 != sums[tt.version] {
				t.Errorf("%+v, want the build of %s", read.Adapters, tt.version)
			}
		})
	}
}

// A provider's webhook comes again to an adapter that is there or is to come, and to no other.
func TestPaymentKnown(t *testing.T) {
	st := openStore(t)
	exec(t, st, `INSERT INTO addon_migration_runs (id, release, basis, ack, holder, started_at) VALUES (repeat('a', 32), '1.0.0', 'update', 'none', 'none', 1)`)
	install := func(state string) func(*testing.T, *store.Store, string) {
		return func(t *testing.T, st *store.Store, iid string) {
			addInstall(t, st, iid, 3)
			exec(t, st, `UPDATE addon_installs SET state = $2, removed_at = CASE WHEN $2 = 'removed' THEN 1 END WHERE iid = $1`, iid, state)
		}
	}
	moved := func(outcome string) func(*testing.T, *store.Store, string) {
		return func(t *testing.T, st *store.Store, iid string) {
			exec(t, st, `INSERT INTO addon_migrations (iid, run_id, outcome, code, protocol, at)
				VALUES ($1, repeat('a', 32), $2::TEXT, CASE WHEN $2::TEXT = 'failed' THEN 'manifest' ELSE '' END, 1, 1)`, iid, outcome)
		}
	}
	settings := func(t *testing.T, st *store.Store, iid string) {
		exec(t, st, `INSERT INTO settings (key, value) VALUES ('addon.' || $1::TEXT, '{}')`, iid)
	}
	type step = func(*testing.T, *store.Store, string)
	for _, tt := range []struct {
		iid   string
		steps []step
		want  bool
	}{
		{"running", []step{install("running")}, true},
		{"stopped", []step{install("stopped")}, true},
		{"removed", []step{install("removed")}, false},
		{"removed-after-move", []step{install("removed"), moved("removed")}, false},
		{"waits", []step{moved("pending")}, true},
		{"failed", []step{settings, moved("failed")}, true},
		{"leftover", []step{settings, moved("leftover")}, false},
		{"not-moved-yet", []step{settings}, true},
		{"nobody", nil, false},
	} {
		for _, s := range tt.steps {
			s(t, st, tt.iid)
		}
		got, err := NewPayments(st.Q, NewHostTable()).Known(context.Background(), tt.iid)
		if err != nil || got != tt.want {
			t.Errorf("%s: %t, %v; want %t", tt.iid, got, err, tt.want)
		}
	}
}
