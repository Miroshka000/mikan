package v3index

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// A source whose server says nothing costs the others none of their documents, wherever it stands among
// them: what the disk has is given even when the time is up.
func TestHostChainsPastASilentSource(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	of := []Listing{{inSource, v3trusttest.Tools}, {inSource, v3trusttest.Referrals}, {inRegistry, v3trusttest.Notes}, {inCatalog, v3trusttest.Telegram}}
	before, err := w.open().hostChainsRead(t, of)
	if err != nil {
		t.Fatal(err)
	}
	next := v3trusttest.Source(w.now)
	next.Seq++
	next.Addons[0].Versions = append(next.Addons[0].Versions, v3trusttest.Version{Version: "0.3.0"})
	w.publish(sourceAt, next)
	x := w.open()
	x.round(t.Context())
	x.net = heldNet{w, sourceAt + "addon.solo.tools.json", make(chan struct{}, 1), nil}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	for _, ctx := range []context.Context{ctx, ctx} { // the second time is up before it begins
		chains, err := x.HostChains(ctx, of)
		if err != nil {
			t.Fatal(err)
		}
		if !errors.Is(chains[0].Err, context.DeadlineExceeded) {
			t.Errorf("of the silent source: %v", chains[0].Err)
		}
		for i, h := range chains[1:] {
			if want := len(before[i+1].Documents); h.Err != nil || len(h.Documents) != want {
				t.Errorf("%s: %d documents, want %d: %v", of[i+1].Ref, len(h.Documents), want, h.Err)
			}
		}
		<-ctx.Done()
	}
}

// The registry has its say on an addon of a source whose server says nothing: its docs, which revoke versions,
// come from the disk after the time is up, when the panel has just started and holds none of them.
func TestHostChainOfASilentSourceHasTheRegistry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	of := []Listing{{inSource, v3trusttest.Referrals}}
	if _, err := w.open().hostChainsRead(t, of); err != nil {
		t.Fatal(err)
	}
	next := v3trusttest.Source(w.now)
	next.Seq++
	i := slices.IndexFunc(next.Addons, func(a v3trusttest.Addon) bool { return a.Ref == v3trusttest.Referrals })
	next.Addons[i].Versions = append(next.Addons[i].Versions, v3trusttest.Version{Version: "9.0.0"})
	w.publish(sourceAt, next)
	x := w.open()
	x.round(t.Context())
	x.net = heldNet{w, sourceAt + "addon.acme.referrals.json", make(chan struct{}, 1), nil}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	chains, err := x.HostChains(ctx, of)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range chains[0].Documents {
		names = append(names, d.Name)
	}
	want := []string{"source_index", "catalog_index", "catalog_timestamp", "community_index", "addon_doc", "publisher_doc"}
	if !errors.Is(chains[0].Err, context.DeadlineExceeded) || !slices.Equal(names, want) {
		t.Errorf("the host is given %v, want %v: %v", names, want, chains[0].Err)
	}
}

// hostChainsRead reads the indexes and gives the chains of the addons of.
func (x *Index) hostChainsRead(t *testing.T, of []Listing) ([]HostChain, error) {
	t.Helper()
	x.round(t.Context())
	return x.HostChains(t.Context(), of)
}

// The host is told of an addon that is gone from the root of its place, and of a key revoked while the doc
// of the addon cannot be read: the root alone speaks against the build.
func TestHostChainOfWhatIsRevoked(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(r *v3trusttest.Release)
		down   bool // the doc cannot be read
		reason v3auth.SuspendReason
	}{
		"gone from the root": {change: func(r *v3trusttest.Release) { r.Addons = r.Addons[:1] }, reason: v3auth.SuspendRevoked},
		"the key, and the doc is not read": {down: true, reason: v3auth.SuspendKeyRevoked, change: func(r *v3trusttest.Release) {
			r.Addons[1].MinSafe = "2.0.0"
			r.RevokedKeys = []v3trusttest.Revoked{{What: v3trusttest.Fingerprint(v3trusttest.Key("beta")), Reason: "leaked"}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.publishAll()
			next := v3trusttest.Registry(w.now)
			next.Seq++
			c.change(&next)
			w.publish(registryAt, next)
			x := w.open()
			x.round(t.Context())
			if c.down {
				w.unreachable(registryAt)
			}
			h, err := hostChain(t, x, inRegistry, v3trusttest.Notes)
			if (err != nil) != c.down {
				t.Errorf("missing: %v", err)
			}
			if len(h.Documents) != 3 || h.Documents[0].Name != "community_index" || h.Documents[1].Name != "catalog_index" {
				t.Fatalf("the documents: %+v", h.Documents)
			}
			root, err := v3trust.VerifyRoot(next.Origin(), h.Documents[0].Body, []byte(h.Documents[0].Sig), v3trust.Seen{}, w.now)
			if err != nil {
				t.Fatal(err)
			}
			build := v3trust.Build{Kind: v3auth.SourceRegistry, Ref: v3trusttest.Notes, Version: "2.0.0", SignerFP: v3trusttest.Fingerprint(v3trusttest.Key("beta"))}
			if d, err := v3trust.Verdict(build, w.now, &v3trust.Index{Root: root}); err != nil || d.Reason != c.reason {
				t.Errorf("by the documents: %+v, %v", d, err)
			}
		})
	}
}

// What came from a source that is no longer there is still under the catalog and the registry.
func TestHostChainOfARemovedSource(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	x.round(t.Context())
	h, err := hostChain(t, x, Place{v3auth.SourceThirdParty, 99}, v3trusttest.Tools)
	if !errors.Is(err, v3trust.ErrNotListed) || h.URL != "" || len(h.Documents) != 3 {
		t.Errorf("%d documents of the source %q, %v", len(h.Documents), h.URL, err)
	}
}
