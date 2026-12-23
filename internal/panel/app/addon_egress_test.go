package app

import (
	"context"
	"errors"
	"io/fs"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// stopSpy is the host as a revocation asks it to stop an installation.
type stopSpy struct {
	v3auth.Host
	stop func()
}

func (s stopSpy) Stop(context.Context, string) error { s.stop(); return nil }

// The panel writes the policy the egress proxy goes by as soon as the host reports, and an installation
// that is suspended is out of it before the host is asked to stop its container.
func TestPanelKeepsThePolicyOfEgress(t *testing.T) {
	dir, subnet := t.TempDir(), netip.MustParsePrefix("172.30.0.0/24")
	h := newHarness(t, func(o *Options) { o.AddonsV3, o.EgressPolicy, o.AddonsSubnet = true, dir, subnet })
	for _, q := range []string{
		`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/crm', '1.0.0', 1)`,
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT 'crm', ref, 'local', 3, version, 'sha256:build', sha256, 'local', 'running', 1, 1 FROM addon_manifests`,
		`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at)
			SELECT iid, 'current', 1, 'active', digest, manifest_sha256, repeat('c', 64), 1 FROM addon_installs WHERE protocol = 3`,
	} {
		if _, err := h.st.DB.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	installs := func() int {
		p, err := egress.Load(filepath.Join(dir, egress.PolicyFile), subnet)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return len(p.Installs())
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var running sync.WaitGroup
	running.Go(func() { h.p.addonEgress.Run(ctx) })
	h.p.AddonHost.Sync(map[string]v3store.HostEntry{"crm": {HostRuntime: v3store.HostRuntime{Epoch: 1, RunningDigest: "sha256:build", Addr: netip.MustParseAddr("172.30.0.7")}}})
	for deadline := time.Now().Add(10 * time.Second); installs() == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	running.Wait()
	if installs() != 1 {
		t.Fatal("the installation the host runs is not in the policy")
	}
	hooks, atStop := h.p.addonHooks(), -1
	hooks.Host = stopSpy{stop: func() { atStop = installs() }}
	if err := hooks.Revoked(context.Background(), "crm"); err != nil || atStop != 0 {
		t.Errorf("%v; %d installations in the policy as the host stops the container", err, atStop)
	}
}
