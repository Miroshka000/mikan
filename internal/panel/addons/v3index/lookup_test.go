package v3index

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/store/db"
)

// A version is found with its chain from the root to the manifest, in the catalog, the registry and
// a source alike, and what was read once is not read again, after a restart either.
func TestLookup(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	for _, c := range []struct {
		ref, version string // asked for
		found        string // the version
		at           Place
		tier         addonauth.Tier
		iid          string
	}{
		{v3trusttest.Telegram, "3.0.2", "3.0.2", inCatalog, addonauth.TierOfficial, "telegram"},
		{v3trusttest.Telegram, "", "3.0.2", inCatalog, addonauth.TierOfficial, "telegram"},
		{v3trusttest.Telegram, "3.0.0", "3.0.0", inCatalog, addonauth.TierOfficial, "telegram"}, // revoked: Verdict's to say
		{v3trusttest.Referrals, "1.2.0", "1.2.0", inRegistry, addonauth.TierCommunity, ""},      // signed by the first of three keys
		{v3trusttest.Notes, "", "2.0.0", inRegistry, addonauth.TierCommunity, ""},
		{v3trusttest.Tools, "0.1.0", "0.1.0", inSource, addonauth.TierCommunity, ""},
		{v3trusttest.Referrals, "1.4.1", "1.4.1", inSource, addonauth.TierCommunity, ""}, // the registry has the addon and not the version
	} {
		v, err := x.Lookup(t.Context(), c.ref, c.version)
		if err != nil {
			t.Errorf("%s %s: %v", c.ref, c.version, err)
			continue
		}
		if v.Ref != c.ref || v.Version != c.found || v.Tier != c.tier || v.IID != c.iid || (Place{v.Kind, v.SourceID}) != c.at || v.Manifest == nil {
			t.Errorf("%s %s: %s %s of %s %d, tier %s, iid %q", c.ref, c.version, v.Ref, v.Version, v.Kind, v.SourceID, v.Tier, v.IID)
		}
	}
	for _, c := range [][2]string{{v3trusttest.Telegram, "9.9.9"}, {"getmikan/nothing", ""}, {"acme/nothing", ""}, {v3trusttest.Tools, "9.9.9"}} {
		if _, err := x.Lookup(t.Context(), c[0], c[1]); !errors.Is(err, v3trust.ErrNotListed) {
			t.Errorf("%s %q: %v", c[0], c[1], err)
		}
	}

	w.requests()
	for _, x := range []*Index{x, w.open()} {
		if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, "3.0.2"); err != nil {
			t.Fatal(err)
		}
		for _, url := range w.requests() {
			if name := url[strings.LastIndexByte(url, '/')+1:]; !strings.HasPrefix(name, "index.") && !strings.HasPrefix(name, "timestamp.") {
				t.Errorf("read again: %s", url)
			}
		}
	}
}

// The catalog and the registry of the build are the latest releases of mikan's repositories, by the
// keys of the build; the way out takes their addresses as they are.
func TestSitesOfTheBuild(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for want, site := range map[string]Site{
		"https://github.com/getmikan/marketplace/releases/latest/download/index.v3.json":           Catalog(),
		"https://github.com/getmikan/marketplace-community/releases/latest/download/index.v3.json": Registry(),
	} {
		kind := v3auth.SourceCatalog
		if strings.Contains(want, "community") {
			kind = v3auth.SourceRegistry
		}
		if site.URL != want || site.Origin.Kind != kind || len(site.Origin.Key) != ed25519.PublicKeySize {
			t.Errorf("%s: %+v", want, site)
		}
		if beside, err := w.net.SourceFile(site.URL, v3trust.RootFile); err != nil || beside != want {
			t.Errorf("%s is not an address the panel goes to: %q, %v", want, beside, err)
		}
	}
}

// The place an addon is taken from may be named: the update of an installation comes from where the
// installation did.
func TestLookupFromAPlace(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	if v, err := x.Lookup(t.Context(), v3trusttest.Referrals, "", inSource); err != nil || v.Version != "1.4.1" || v.SourceID != v3trusttest.SourceID {
		t.Errorf("from the source: %s %v", v.Version, err)
	}
	if v, err := x.Lookup(t.Context(), v3trusttest.Referrals, "", inRegistry); err != nil || v.Version != "1.4.0" {
		t.Errorf("from the registry: %s %v", v.Version, err)
	}
	for what, c := range map[string]struct {
		ref string
		at  Place
	}{"an official one from the registry": {v3trusttest.Telegram, inRegistry}, "the registry's from the catalog": {v3trusttest.Notes, inCatalog},
		"from a source that is not there": {v3trusttest.Tools, Place{v3auth.SourceThirdParty, 99}}} {
		if _, err := x.Lookup(t.Context(), c.ref, "", c.at); !errors.Is(err, v3trust.ErrNotListed) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// What comes with a version is all its judges need, without the network: a revocation of the
// catalog, of the registry and of its own source each stops it.
func TestLookupGivesWhatVerdictNeeds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	registry := v3trusttest.Registry(w.now)
	registry.Addons[0].Revoked = []v3trusttest.Revoked{{What: "1.4.1", Reason: "steals"}} // of acme/referrals, a version the registry never listed
	w.publish(registryAt, registry)
	x := w.open()
	for _, c := range []struct {
		ref, version string
		want         v3auth.SuspendReason
		by           v3auth.SourceKind
	}{
		{v3trusttest.Telegram, "3.0.0", v3auth.SuspendRevoked, v3auth.SourceCatalog},
		{v3trusttest.Telegram, "3.0.2", "", ""},
		{v3trusttest.Notes, "1.9.0", v3auth.SuspendOutdated, v3auth.SourceRegistry},
		{v3trusttest.Referrals, "1.4.1", v3auth.SuspendRevoked, v3auth.SourceRegistry},
		{v3trusttest.Tools, "0.2.0", "", ""},
	} {
		v, err := x.Lookup(t.Context(), c.ref, c.version)
		if err != nil {
			t.Fatalf("%s %s: %v", c.ref, c.version, err)
		}
		w.requests()
		d, err := v3trust.Verdict(v.Build(), w.now, v.Indexes...)
		if err != nil || d.Reason != c.want || d.By != c.by {
			t.Errorf("%s %s: %+v, %v", c.ref, c.version, d, err)
		}
		if fps, err := v3trust.ChainFPs(v.Verified, v3trust.Installed{FP: v.PublisherFP}, w.now, v.Indexes...); err != nil || len(fps) != 1 {
			t.Errorf("%s %s: the keys of its own installation: %v, %v", c.ref, c.version, fps, err)
		}
		if asked := w.requests(); len(asked) > 0 {
			t.Errorf("%s %s: judged with requests to %v", c.ref, c.version, asked)
		}
	}
}

// An index out of date closes what comes from it and says which document ended. What it lists is
// shown, what is installed is judged by nothing new, and once a fresh one comes all goes on.
func TestStaleIndexClosesInstalls(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Fatal(err)
	}
	w.advance(6*24*time.Hour + 2*time.Hour) // the freshness and the registry's root have ended, the source's index has not
	_, err := x.Lookup(t.Context(), v3trusttest.Telegram, "")
	wantStale(t, err, "catalog_timestamp")
	_, err = x.Lookup(t.Context(), v3trusttest.Notes, "")
	wantStale(t, err, "community_index")
	_, err = x.Lookup(t.Context(), "getmikan/new", "")
	wantStale(t, err, "catalog_timestamp") // it may be in the catalog that has not come
	_, err = x.Lookup(t.Context(), "acme/new", "")
	wantStale(t, err, "community_index")
	if _, err := x.Lookup(t.Context(), v3trusttest.Tools, ""); err != nil {
		t.Errorf("from a source in force: %v", err)
	}

	list, f, err := x.List(t.Context())
	if err != nil || !strings.Contains(refsOf(list), "catalog:"+v3trusttest.Telegram) {
		t.Errorf("the list: %s, %v", refsOf(list), err)
	}
	if c := f.Of(inCatalog); c.State != StateStale || c.Document != "catalog_timestamp" || c.Until.After(w.now) || !f.Now.Equal(w.now) {
		t.Errorf("the freshness of the catalog: %+v", c)
	}
	if s := f.Of(inSource); s.State != StateFresh {
		t.Errorf("the freshness of the source: %+v", s)
	}
	indexes, err := x.Snapshot(t.Context(), v3trusttest.Telegram)
	if err != nil || len(indexes) != 3 {
		t.Fatalf("the snapshot: %d indexes, %v", len(indexes), err)
	}
	// The version is revoked, and an index out of date does not say so.
	revoked := v3trust.Build{Kind: v3auth.SourceCatalog, Ref: v3trusttest.Telegram, Version: "3.0.0"}
	if d, err := v3trust.Verdict(revoked, w.now, indexes...); d.Reason != "" || err != nil {
		t.Errorf("a stale index speaks: %+v, %v", d, err)
	}

	w.publishAllAnew()
	w.advance(Every)
	if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Errorf("after a fresh one came: %v", err)
	}
}

// publishAllAnew publishes the catalog and the registry with a term from now on.
func (w *world) publishAllAnew() {
	c, r := v3trusttest.Catalog(w.clock()), v3trusttest.Registry(w.clock())
	c.Expires = v3trusttest.Catalog(v3trusttest.Now).Expires // the root is the same, its freshness is new
	r.Seq++
	w.publish(catalogAt, c)
	w.publish(registryAt, r)
}

// While the registry cannot be read and never could, nothing tells whose a namespace is: a version
// of a source waits, and is not said to be missing. Once the registry has been read, its last word
// holds, out of date too.
func TestSourceVersionWaitsForTheRegistry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	w.unreachable(registryAt)
	x := w.open()
	_, err := x.Lookup(t.Context(), v3trusttest.Tools, "")
	wantStale(t, err, "community_index")
	_, err = x.Lookup(t.Context(), "nobody/nothing", "")
	wantStale(t, err, "community_index")
	w.back()
	w.advance(Every)
	if _, err := x.Lookup(t.Context(), v3trusttest.Tools, ""); err != nil {
		t.Fatal(err)
	}
	w.unreachable(registryAt)
	w.advance(20 * 24 * time.Hour)
	if _, err := x.Lookup(t.Context(), v3trusttest.Tools, ""); err != nil {
		t.Errorf("the registry is out of date: %v", err)
	}
}

// A catalog that could not be read may have revoked what the registry lists: the version is found with
// it as Unread, and is not installed. One that has published nothing yet is no obstacle.
func TestInstallWaitsForACatalogThatWasNotRead(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publish(registryAt, v3trusttest.Registry(w.now))
	installs := func(x *Index) error {
		t.Helper()
		v, err := x.Lookup(t.Context(), v3trusttest.Notes, "2.0.0")
		if err != nil {
			t.Fatal(err)
		}
		d, err := v3trust.InstallVerdict(v.Build(), w.now, v.Indexes...)
		if d.Reason != "" {
			t.Errorf("%+v", d)
		}
		return err
	}
	if err := installs(w.open()); err != nil {
		t.Errorf("before the catalog has published anything: %v", err)
	}
	w = newWorld(t)
	w.publishAll()
	w.unreachable(catalogAt)
	x := w.open()
	wantStale(t, installs(x), "catalog_index")
	if indexes, err := x.Snapshot(t.Context()); err != nil || len(indexes) != 3 {
		t.Errorf("the snapshot: %d indexes, %v", len(indexes), err)
	}
	w.back()
	w.advance(Every)
	if err := installs(x); err != nil {
		t.Errorf("once it has been read: %v", err)
	}
}

// A source that is down does not hide the version from another one that has it. When nobody has it
// the first place that could not tell says why, and not that the addon does not exist.
func TestSourceThatIsDownHidesNoOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	const downAt = "https://down.example/"
	first := sourceRow()
	first.ID, first.Url = 1, downAt+v3trust.RootFile
	w.rows.add(first)
	slices.Reverse(w.rows.rows) // by their id, as the table gives them
	w.unreachable(downAt)
	x := w.open()
	if v, err := x.Lookup(t.Context(), v3trusttest.Tools, ""); err != nil || v.SourceID != v3trusttest.SourceID {
		t.Errorf("found at %d, %v", v.SourceID, err)
	}
	if _, err := x.Lookup(t.Context(), "nobody/nothing", ""); !errors.Is(err, addons.ErrSourceUnreachable) {
		t.Errorf("an addon nobody lists: %v", err)
	}
	w.unreachable("https://")
	x = New(Options{Catalog: x.site(x.catalog), Registry: x.site(x.registry), Net: w, Rows: w.rows, Log: x.log, Now: w.clock})
	_, err := x.Lookup(t.Context(), "nobody/nothing", "")
	wantStale(t, err, "community_index")
}

func (x *Index) site(p *place) Site { return Site{URL: p.root, Origin: p.origin} }

// A source offers nothing in a namespace the registry has given to another key, whatever its own
// doc says of the publisher.
func TestSourceOfAnotherKeyInARegistrysNamespace(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	r := v3trusttest.Source(w.now)
	r.Seq++
	r.Addons = append(r.Addons, v3trusttest.Addon{Ref: "beta/notes", Keys: keysOf("thief"), Versions: []v3trusttest.Version{{Version: "9.0.0"}}},
		v3trusttest.Addon{Ref: "getmikan/telegram", Keys: keysOf("thief"), Versions: []v3trusttest.Version{{Version: "9.0.0"}}})
	w.publish(sourceAt, r)
	x := w.open()
	_, err := x.Lookup(t.Context(), "beta/notes", "9.0.0")
	wantRefusal(t, err, spec.CodePublisherMismatch, "")
	if v, err := x.Lookup(t.Context(), "getmikan/telegram", ""); err != nil || v.Version != "3.0.2" || v.Kind != v3auth.SourceCatalog {
		t.Errorf("getmikan's own: %s of %s, %v", v.Version, v.Kind, err)
	}
	if _, err := x.Lookup(t.Context(), "getmikan/telegram", "9.0.0", inSource); !errors.Is(err, v3trust.ErrNotListed) {
		t.Errorf("getmikan/telegram from a source: %v", err)
	}
	list, _, err := x.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := refsOf(list), "catalog:getmikan/telegram catalog:getmikan/yookassa registry:acme/referrals registry:beta/notes source:solo/tools source:acme/referrals"; got != want {
		t.Errorf("the list:\n%s\nwant\n%s", got, want)
	}
	state := x.SourceStates(t.Context(), []db.AddonSource{w.rows.get(v3trusttest.SourceID)})[v3trusttest.SourceID]
	if len(state.Skipped) != 2 || state.Skipped[0].Reason != spec.CodePublisherMismatch || state.Skipped[1].Reason != spec.CodeNSReserved {
		t.Errorf("left out: %+v", state.Skipped)
	}
}

// An image is pulled by the root host from wherever its registry's name leads when the install is
// asked, not when the source was read. A version of a source is found whatever its image names, and
// the look at the registry (addons.CheckRegistry) comes right before the host is asked: one that
// leads into the server's network, to the metadata service or nowhere is refused then.
func TestRegistryOfAnImageIsLookedUpBeforeThePull(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	registries := map[string]string{"inside": "internal.attacker.example", "meta": "metadata.attacker.example", "nowhere": "gone.attacker.example", "fine": "registry.example.com"}
	r := v3trusttest.Source(w.now)
	r.Addons = nil
	for name := range registries {
		r.Addons = append(r.Addons, v3trusttest.Addon{Ref: "solo/" + name, Keys: keysOf("solo"), Versions: []v3trusttest.Version{{Version: "1.0.0"}}})
	}
	r.Edit = func(kind, id string, doc v3trusttest.Doc) {
		if name, of := strings.CutPrefix(strings.TrimSuffix(id, "@1.0.0"), "solo/"); of && kind == "manifest" {
			doc["runtime"].(v3trusttest.Doc)["image"] = registries[name] + "/solo/" + name
		}
	}
	w.publish(sourceAt, r)
	w.rows.add(sourceRow())
	looked := 0
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		looked++
		switch host {
		case "internal.attacker.example":
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		case "metadata.attacker.example":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "registry.example.com":
			return []netip.Addr{netip.MustParseAddr("198.51.100.7")}, nil
		}
		return nil, errors.New("no such host")
	}
	x := w.open()
	for name, want := range map[string]string{"inside": "source_address_refused", "meta": "source_address_refused", "nowhere": "source_unreachable", "fine": ""} {
		v, err := x.Lookup(t.Context(), "solo/"+name, "")
		if err != nil || looked != 0 {
			t.Fatalf("%s: %v, %d look-ups before the pull", name, err, looked)
		}
		if got := SourceCode(addons.CheckRegistry(t.Context(), v.Manifest.Runtime.Image, resolve)); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
		looked = 0
	}
}

// An entry of the registry in a namespace of mikan's own is a mistake there: it is not listed and not
// installed, and the entries beside it are.
func TestRegistryEntryInAReservedNamespace(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := v3trusttest.Registry(w.now)
	r.Addons = append(r.Addons, v3trusttest.Addon{Ref: "mikan/tools", Keys: keysOf("beta"), Versions: []v3trusttest.Version{{Version: "1.0.0"}}})
	w.publish(registryAt, r)
	x := w.open()
	list, _, err := x.List(t.Context())
	if got, want := refsOf(list), "registry:acme/referrals registry:beta/notes"; err != nil || got != want {
		t.Errorf("the list: %s, %v", got, err)
	}
	w.requests()
	_, err = x.Lookup(t.Context(), "mikan/tools", "")
	wantRefusal(t, err, spec.CodeNSReserved, "mikan")
	if asked := w.requests(); len(asked) > 0 {
		t.Errorf("its doc was asked for: %v", asked)
	}
}

// A list shows what the indexes speak against an addon as far as they are at hand, and the words of
// its publisher without what hides in them.
func TestListTellsWhatIsKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	c := v3trusttest.Catalog(w.now)
	c.RevokedRefs = append(c.RevokedRefs, v3trusttest.Revoked{What: v3trusttest.Referrals, Reason: "sends links away"})
	w.publish(catalogAt, c)
	r := v3trusttest.Registry(w.now)
	r.Addons[1].MinSafe = "3.0.0"
	r.Edit = func(kind, _ string, doc v3trusttest.Doc) {
		if kind == "community_index" {
			for _, e := range doc["addons"].([]v3trusttest.Doc) {
				e["summary"].(v3trusttest.Doc)["name"] = v3trusttest.Doc{"en": "Good\u202e addon"}
			}
		}
	}
	w.publish(registryAt, r)
	x := w.open()
	find := func(ref string) Entry {
		t.Helper()
		list, _, err := x.List(t.Context())
		i := slices.IndexFunc(list, func(e Entry) bool { return e.Ref == ref })
		if err != nil || i < 0 {
			t.Fatalf("%s is not listed: %v", ref, err)
		}
		return list[i]
	}
	if e := find(v3trusttest.Referrals); e.Decision.Reason != v3auth.SuspendRevoked || e.Decision.By != v3auth.SourceCatalog || e.Name["en"] != "Good addon" || e.Tier != addonauth.TierCommunity {
		t.Errorf("revoked by the catalog: %+v", e)
	}
	if e := find(v3trusttest.Notes); e.Doc != nil || e.Decision.Reason != "" {
		t.Errorf("before anybody asked for its doc: %+v", e)
	}
	if _, err := x.Snapshot(t.Context(), v3trusttest.Notes); err != nil {
		t.Fatal(err)
	}
	if e := find(v3trusttest.Notes); e.Doc == nil || e.Decision.Reason != v3auth.SuspendOutdated {
		t.Errorf("after: %+v", e.Decision)
	}
	if e := find(v3trusttest.Telegram); e.IID != "telegram" || e.Tier != addonauth.TierOfficial || e.Version != "3.0.2" {
		t.Errorf("an official one: %+v", e)
	}
}

// The registry may come out anew between the read of its root and the look at whose a namespace is:
// its documents are read once more from its root then, as those of the version's own place are.
func TestPinByARegistryThatChanged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	x.round(t.Context())
	next := v3trusttest.Registry(w.now)
	next.Seq++
	next.Addons[0].Versions = append(next.Addons[0].Versions, v3trusttest.Version{Version: "1.5.0"})
	w.publish(registryAt, next)
	if v, err := x.Lookup(t.Context(), v3trusttest.Referrals, "1.4.1", inSource); err != nil || v.Version != "1.4.1" {
		t.Errorf("%s, %v", v.Version, err)
	}
	if got := x.registry.atHand().root.Seq; got != next.Seq {
		t.Errorf("the registry at hand is root %d, want %d", got, next.Seq)
	}
}

// Servers that are slow are waited for all at once: were they waited for one after another, sixteen
// sources that are down would hold up an install for minutes.
func TestSlowServersAreWaitedForAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	const secondAt = "https://second.example/"
	second := sourceRow()
	second.ID, second.Url = v3trusttest.SourceID+1, secondAt+v3trust.RootFile
	w.rows.add(second)
	w.publish(secondAt, v3trusttest.Source(w.now))
	for what, roots := range map[string][]string{
		"the catalog and the registry": {catalogAt, registryAt},
		"the sources":                  {sourceAt, secondAt},
	} {
		x := w.open()
		x.disk, x.readTimeout = disk{}, 10*time.Second
		n := &meetingNet{world: w, asked: map[string]chan struct{}{}}
		for _, at := range roots {
			n.asked[at+v3trust.RootFile] = make(chan struct{})
		}
		x.net = n
		if v, err := x.Lookup(t.Context(), v3trusttest.Tools, ""); err != nil || v.SourceID != v3trusttest.SourceID {
			t.Errorf("%s: found at %d, %v", what, v.SourceID, err)
		}
		if missed := n.missed.Load(); missed > 0 {
			t.Errorf("%s: %d were asked for without the others", what, missed)
		}
	}
}

// meetingNet answers for the addresses of asked once all of them have been asked for, each once.
type meetingNet struct {
	*world
	asked  map[string]chan struct{}
	missed atomic.Int32
}

func (n *meetingNet) SourceGet(ctx context.Context, url string, limit int64) ([]byte, int, error) {
	if asked := n.asked[url]; asked != nil {
		close(asked)
		for _, other := range n.asked {
			select {
			case <-other:
			case <-ctx.Done():
				n.missed.Add(1)
			}
		}
	}
	return n.world.SourceGet(ctx, url, limit)
}

// Many who ask at once cost one request a document, and one who leaves takes nothing from the rest.
func TestLookupsAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	gone, leave := context.WithCancel(t.Context())
	leave()
	if _, err := x.Lookup(gone, v3trusttest.Telegram, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("the one who left: %v", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, "3.0.2"); err != nil {
				t.Error(err)
			}
			if _, _, err := x.List(t.Context()); err != nil {
				t.Error(err)
			}
			if _, err := x.Snapshot(t.Context(), v3trusttest.Telegram, v3trusttest.Referrals); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	asked := w.requests()
	for _, file := range []string{catalogAt + "index.v3.json", catalogAt + "timestamp.v3.json", catalogAt + "addon.getmikan.telegram.json", registryAt + "addon.acme.referrals.json"} {
		if n := count(asked, file); n != 1 {
			t.Errorf("%s was asked for %d times", file, n)
		}
	}
}

// keysOf are the test keys of names.
func keysOf(names ...string) []ed25519.PrivateKey {
	keys := make([]ed25519.PrivateKey, len(names))
	for i, name := range names {
		keys[i] = v3trusttest.Key(name)
	}
	return keys
}

// A page does not wait for a place that is slow: it shows the rest, says that this one has not been
// read, and the read goes on for the next ask. An index at hand is shown at once while it is due.
func TestPageDoesNotWaitForASlowPlace(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	release := make(chan struct{})
	x := w.open()
	x.net = slowNet{w, registryAt, release}
	x.pageWait = 200 * time.Millisecond
	if _, _, err := x.List(t.Context()); err != nil { // what the other places need to be read
		t.Fatal(err)
	}
	started := time.Now()
	list, f, err := x.List(t.Context())
	if err != nil || time.Since(started) > 10*time.Second {
		t.Fatalf("waited %s, %v", time.Since(started), err)
	}
	if got := f.Of(inRegistry); got.State != StateUnread || strings.Contains(refsOf(list), "registry:") {
		t.Errorf("the slow one: %+v, %s", got, refsOf(list))
	}
	if n := count(w.requests(), registryAt+"index.v3.json"); n != 0 {
		t.Errorf("the slow one answered %d times", n)
	}
	close(release)
	if v, err := x.Lookup(t.Context(), v3trusttest.Notes, ""); err != nil || v.Version != "2.0.0" {
		t.Errorf("an install waits for it: %s, %v", v.Version, err)
	}
	if n := count(w.requests(), registryAt+"index.v3.json"); n != 1 {
		t.Errorf("one read serves all who wait, there were %d", n)
	}
}

// slowNet holds the answers from one place until release.
type slowNet struct {
	*world
	at      string
	release chan struct{}
}

func (n slowNet) SourceGet(ctx context.Context, url string, limit int64) ([]byte, int, error) {
	if strings.HasPrefix(url, n.at) {
		<-n.release
	}
	return n.world.SourceGet(ctx, url, limit)
}

// A doc is read for all who wait for it: when the one who asked first leaves, the others get it by
// the same request. One who has left already starts no read.
func TestDocIsReadForAllWhoWait(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publish(catalogAt, v3trusttest.Catalog(w.now))
	x := w.open()
	c, err := x.current(t.Context(), x.catalog)
	if err != nil {
		t.Fatal(err)
	}
	doc, release := catalogAt+"addon.getmikan.telegram.json", make(chan struct{})
	asked := make(chan struct{}, 1)
	x.net = heldNet{w, doc, asked, release}
	first, leave := context.WithCancel(t.Context())
	left, got := make(chan error, 1), make(chan error, 1)
	go func() { _, err := x.document(first, x.catalog, c, v3trusttest.Telegram); left <- err }()
	<-asked
	go func() { _, err := x.document(t.Context(), x.catalog, c, v3trusttest.Telegram); got <- err }()
	leave()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Errorf("the one who left: %v", err)
	}
	time.Sleep(50 * time.Millisecond) // the read has seen that he left, if it can
	close(release)
	if err := <-got; err != nil {
		t.Errorf("the one who waited: %v", err)
	}
	if n := count(w.requests(), doc); n != 1 {
		t.Errorf("the doc was asked for %d times", n)
	}
	if _, err := x.document(first, x.catalog, c, v3trusttest.YooKassa); !errors.Is(err, context.Canceled) {
		t.Errorf("one who had left: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if asked := w.requests(); len(asked) > 0 {
		t.Errorf("read for nobody: %v", asked)
	}
}

// heldNet tells when url is asked for and answers it once released, or not at all when the read is
// given up.
type heldNet struct {
	*world
	url            string
	asked, release chan struct{}
}

func (n heldNet) SourceGet(ctx context.Context, url string, limit int64) ([]byte, int, error) {
	if url == n.url {
		n.asked <- struct{}{}
		select {
		case <-n.release:
		case <-ctx.Done():
		}
	}
	return n.world.SourceGet(ctx, url, limit)
}

// The reads that go on without their callers end with the panel, and are no fault of the places.
func TestReadsEndWithThePanel(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	x.net = endlessNet{w}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { x.Run(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker does not stop")
	}
	ended := time.Now()
	for _, p := range []*place{x.catalog, x.registry} {
		if err := p.cache.Refresh(t.Context(), w.now, x.load(p)); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", p.record, err)
		}
	}
	if took := time.Since(ended); took > readTimeout/2 {
		t.Errorf("the reads went on for %s", took)
	}
	if row := w.rows.get(v3trusttest.SourceID); row.FetchedAt != 0 || row.Error != "" {
		t.Errorf("the row of the source: %+v", row)
	}
	if w.log.Len() > 0 {
		t.Errorf("logged: %s", w.log.String())
	}
}

// endlessNet answers nothing for as long as it is let.
type endlessNet struct{ *world }

func (endlessNet) SourceGet(ctx context.Context, _ string, _ int64) ([]byte, int, error) {
	<-ctx.Done()
	return nil, 0, fmt.Errorf("%w: %s", addons.ErrSourceUnreachable, ctx.Err().Error())
}

func count(all []string, one string) int {
	n := 0
	for _, s := range all {
		if s == one {
			n++
		}
	}
	return n
}

func hostChain(t *testing.T, x *Index, at Place, ref string) (HostChain, error) {
	t.Helper()
	chains, err := x.HostChains(t.Context(), []Listing{{Place: at, Ref: ref}})
	if err != nil || len(chains) != 1 {
		t.Fatalf("%d chains, %v", len(chains), err)
	}
	return chains[0], chains[0].Err
}

// The chain for the host is as it was published, for it to check with its own keys: the very bytes and
// signatures verify again. What came from elsewhere brings along what the catalog and the registry say.
func TestHostChain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	if _, err := hostChain(t, x, inCatalog, v3trusttest.Telegram); !errors.Is(err, ErrNotKept) {
		t.Errorf("before the catalog was read: %v", err)
	}
	if _, err := x.Snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at    Place
		ref   string
		r     v3trusttest.Release
		names []string
	}{
		{inCatalog, v3trusttest.Telegram, v3trusttest.Catalog(w.now), []string{"catalog_index", "catalog_timestamp", "addon_doc", "publisher_doc"}},
		{inRegistry, v3trusttest.Notes, v3trusttest.Registry(w.now), []string{"community_index", "addon_doc", "catalog_index", "catalog_timestamp"}},
		{inSource, v3trusttest.Tools, v3trusttest.Source(w.now), []string{"source_index", "addon_doc", "catalog_index", "catalog_timestamp", "community_index"}},
		{inSource, v3trusttest.Referrals, v3trusttest.Source(w.now), []string{"source_index", "addon_doc", "publisher_doc", "catalog_index", "catalog_timestamp",
			"community_index", "addon_doc", "publisher_doc"}},
	} {
		h, err := hostChain(t, x, c.at, c.ref)
		documents := h.Documents
		if err != nil {
			t.Errorf("%s: %v", c.ref, err)
			continue
		}
		byName := map[string]Document{}
		var names []string
		for _, d := range documents {
			names = append(names, d.Name)
			if _, first := byName[d.Name]; !first {
				byName[d.Name] = d
			}
			if d.SHA256 != v3trusttest.SHA256(d.Body) || strings.TrimSpace(d.Sig) != d.Sig {
				t.Errorf("%s: %s: sha256 %s, signature %q", c.ref, d.Name, d.SHA256, d.Sig)
			}
		}
		if !slices.Equal(names, c.names) {
			t.Fatalf("%s: %v, want %v", c.ref, names, c.names)
		}
		if source := c.at == inSource; source != (h.URL != "") || source && h.Key != v3trusttest.KeyText(c.r.Key) {
			t.Errorf("%s: the source is %q with the key %q", c.ref, h.URL, h.Key)
		}
		root, err := v3trust.VerifyRoot(c.r.Origin(), documents[0].Body, []byte(documents[0].Sig), v3trust.Seen{}, w.now)
		if err != nil {
			t.Fatalf("%s: the root again: %v", c.ref, err)
		}
		if stamp, has := byName["catalog_timestamp"]; has && c.at == inCatalog {
			if _, err := v3trust.VerifyTimestamp(root, stamp.Body, []byte(stamp.Sig), v3trust.Seen{}, w.now); err != nil {
				t.Errorf("%s: the freshness again: %v", c.ref, err)
			}
		}
		if _, err := v3trust.VerifyDocument(root, c.ref, byName["addon_doc"].Body); err != nil {
			t.Errorf("%s: the doc again: %v", c.ref, err)
		}
	}
	if _, err := hostChain(t, x, inRegistry, "acme/nothing"); !errors.Is(err, v3trust.ErrNotListed) {
		t.Errorf("of an addon that is not listed: %v", err)
	}
	if _, err := hostChain(t, x, Place{v3auth.SourceThirdParty, 99}, v3trusttest.Tools); !errors.Is(err, v3trust.ErrNotListed) {
		t.Errorf("of a source that is not there: %v", err)
	}
}
