package egresspolicy

import (
	"context"
	"database/sql"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

const (
	v1 = "subs api.acme.dev[443] v1.acme.dev[8443]"
	v2 = "subs api.acme.dev[443] v2.acme.dev[8443]"
)

// An installation is in the policy while it may go out, with the list of the build the host runs, and
// in no other case.
func TestWhoGoesOut(t *testing.T) {
	next := func(w *world) string {
		sum := w.manifest("subs", "2.0.0")
		w.slot("subs", "next", "2.0.0", sum)
		return sum
	}
	suspend := func(w *world, slot string) {
		w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'revoked', suspended_at = 1 WHERE slot = $1`, slot)
	}
	changed := func(w *world, change func(*v3store.HostEntry)) {
		report := w.report()
		e := report["subs"]
		change(&e)
		report["subs"] = e
		w.host.Sync(report)
	}
	unreadable := func(w *world) {
		sum := secure.SHA256Hex("{}")
		w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at) VALUES ($1, '{}', $2, 'acme/subs', '9.0.0', $3, 1)`,
			sum, make([]byte, 64), publisherFP)
		w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, sum)
		w.runs("subs", "1.0.0", sum, bridgeAddr)
	}
	for _, c := range []struct {
		name, state string
		change      func(w *world)
		want        string
	}{
		{"installing", "installing", nil, v1},
		{"running", "running", nil, v1},
		{"an update waits for consent", "pending_consent", nil, v1},
		{"suspended", "suspended", nil, ""},
		{"stopped", "stopped", nil, ""},
		{"crashloop", "crashloop", nil, ""},
		{"revoked", "revoked", nil, ""},
		{"outdated", "outdated", nil, ""},
		{"removed", "removed", nil, ""},
		{"an update is approved and not started", "running", func(w *world) { next(w) }, v1},
		{"the host runs the update", "running", func(w *world) { w.runs("subs", "2.0.0", next(w), bridgeAddr) }, v2},
		{"the update it runs is taken back", "running", func(w *world) { w.runs("subs", "2.0.0", next(w), bridgeAddr); suspend(w, "next") }, ""},
		{"the grant is suspended", "running", func(w *world) { suspend(w, "current") }, ""},
		{"the developer mode is over", "running", func(w *world) { w.exec(`UPDATE addon_grants_v3 SET dev_until = $1`, noon.Unix()) }, ""},
		{"the host runs a build nobody approved", "running", func(w *world) { w.runs("subs", "3.0.0", "", bridgeAddr) }, ""},
		{"it runs the image by another manifest", "running", func(w *world) { w.runs("subs", "1.0.0", strings.Repeat("d", 64), bridgeAddr) }, ""},
		{"the host holds it stopped", "running", func(w *world) { changed(w, func(e *v3store.HostEntry) { e.Stopped = true }) }, ""},
		{"the host refused it", "running", func(w *world) { changed(w, func(e *v3store.HostEntry) { *e = v3store.HostEntry{} }) }, ""},
		{"its manifest does not read", "running", unreadable, "subs"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.install("subs", c.state, bridgeAddr)
			if c.change != nil {
				c.change(w)
			}
			w.round()
			var want []string
			if c.want != "" {
				want = []string{c.want}
			}
			w.wantFile(want...)
			if got := lets(w.keep.Policy()); !slices.Equal(got, want) {
				t.Errorf("net/fetch lets out %q", got)
			}
		})
	}
}

// A process of the admin's does not go through the proxy: net/fetch alone knows it. Of two at one
// address nobody can tell which calls.
func TestAddressesInThePolicy(t *testing.T) {
	w := newWorld(t)
	w.install("subs", "running", bridgeAddr)
	w.install("own", "running", external)
	w.round()
	w.wantFile(v1)
	if got := lets(w.keep.Policy()); len(got) != 2 {
		t.Errorf("net/fetch lets out %q", got)
	}
	running := w.host.Snapshot()
	running["twin"] = running["subs"]
	f := faults{}
	if got := reachable(running, f); len(got) != 1 || got["own"].Epoch == 0 || len(f) != 2 {
		t.Errorf("they go out: %v, faults %v", got, f)
	}
}

// A payment adapter goes to the API of its provider by payment.api_hosts alone: the official ones ask
// for no egress.
func TestProviderOfAPaymentAdapter(t *testing.T) {
	w := newWorld(t)
	v3paytest.Install(t, w.st, "yookassa")
	w.host.Run("yookassa", v3store.HostRuntime{Epoch: epoch, RunningDigest: v3paytest.Digest, Addr: netip.MustParseAddr(bridgeAddr)}, "", "")
	w.round()
	w.wantFile("yookassa api.yookassa.ru[443]")
	for _, c := range []struct {
		host string
		port int
		open bool
	}{
		{"api.yookassa.ru", 443, true},
		{"api.yookassa.ru", 80, false},
		{"api.acme.dev", 443, false},
	} {
		if _, code := w.keep.Policy().Allow("yookassa", c.host, c.port); (code == egress.CodeOK) != c.open {
			t.Errorf("%s:%d: %s", c.host, c.port, code)
		}
	}
}

// The host the admin entered is open with its port, and one no addon may reach is left out: the log
// says so once, however often the policy is made.
func TestHostsOfTheSettings(t *testing.T) {
	w := newWorld(t)
	w.install("subs", "running", bridgeAddr)
	w.exec(`INSERT INTO nodes (name, address, public_host, created_at, updated_at) VALUES ('nl', 'nl.vpn.net:953', '', 1, 1)`)
	if err := settings.Set(context.Background(), settings.New(w.st.Q), settings.KeyDomain, "panel.acme.dev"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ host, want string }{
		{"crm.acme.dev", v1 + " crm.acme.dev[443]"},
		{"api.telegram.org", v1},
		{"panel.acme.dev", v1},
		{"nl.vpn.net", v1},
		{"crm.internal", v1},
	} {
		w.log.Reset()
		w.save("subs", c.host)
		w.round()
		w.round()
		w.wantFile(c.want)
		if n, left := strings.Count(w.log.String(), "level=WARN msg=\"addons v3: egress\" about=\"the host "+c.host), c.want == v1; (n == 1) != left {
			t.Errorf("%s: %d warnings\n%s", c.host, n, w.log)
		}
	}
}

// The panel's names, today's and the former ones, and the nodes' are closed to all, with the addresses
// they are known by. A name DNS no longer answers for keeps its address closed.
func TestClosedToAll(t *testing.T) {
	w := newWorld(t)
	w.install("subs", "running", bridgeAddr)
	set := settings.New(w.st.Q)
	for key, v := range map[string]any{settings.KeyDomain: "Panel.acme.dev", settings.KeySubDomain: "sub.acme.dev", settings.KeySubExternal: true,
		settings.KeyAddonsDomain: "addons.acme.dev", settings.KeyPublicHost: "203.0.114.1",
		settings.KeyFormerDomains: []settings.Former{{Name: "old.acme.dev"}}} {
		if err := settings.Set(context.Background(), set, key, v); err != nil {
			t.Fatal(err)
		}
	}
	w.exec(`INSERT INTO nodes (name, address, public_host, domain, ipv6_host, enabled, created_at, updated_at) VALUES
		('a', '203.0.114.7:953', 'nl.vpn.net', '', '2a01:4f8::1', 0, 1, 1)`)
	w.names["nl.vpn.net"] = "203.0.114.9"
	want := egress.Closed{Panel: []string{"addons.acme.dev", "old.acme.dev", "panel.acme.dev", "sub.acme.dev"}, Nodes: []string{"nl.vpn.net"},
		Addrs: []string{"203.0.114.1", "203.0.114.7", "203.0.114.9", "2a01:4f8::1"}}
	closed := func() {
		t.Helper()
		w.round()
		got := w.file().Doc().Closed
		if !slices.Equal(got.Panel, want.Panel) || !slices.Equal(got.Nodes, want.Nodes) || !slices.Equal(got.Addrs, want.Addrs) {
			t.Errorf("closed: %+v, want %+v", got, want)
		}
	}
	closed()
	closed()
	if len(w.asked) != 1 {
		t.Errorf("DNS was asked for %q", w.asked)
	}
	delete(w.names, "nl.vpn.net")
	w.now = w.now.Add(nodeNamesEvery)
	closed()
	if len(w.asked) != 2 || !strings.Contains(w.log.String(), "nl.vpn.net") {
		t.Errorf("DNS was asked for %q\n%s", w.asked, w.log)
	}
}

// A panel that starts while DNS is out has no answer of its own to keep: what the panel before it had
// stays closed until the name answers again. The policy's file is of no help: it is on tmpfs, and gone
// after a boot.
func TestClosedWithoutDNSAfterARestart(t *testing.T) {
	w := newWorld(t)
	w.install("subs", "running", bridgeAddr)
	w.exec(`INSERT INTO nodes (name, address, public_host, created_at, updated_at) VALUES ('nl', 'nl.vpn.net:953', '', 1, 1)`)
	closed := func(when string, want ...string) {
		t.Helper()
		w.round()
		if got := w.file().Doc().Closed.Addrs; !slices.Equal(got, want) {
			t.Errorf("%s: %q are closed, want %q", when, got, want)
		}
	}
	w.names["nl.vpn.net"] = "198.41.0.9"
	closed("with DNS", "198.41.0.9")
	delete(w.names, "nl.vpn.net")
	if err := os.Remove(filepath.Join(w.dir, egress.PolicyFile)); err != nil {
		t.Fatal(err)
	}
	w.restart()
	closed("without DNS", "198.41.0.9")
	w.now = w.now.Add(nodeNamesAgain)
	closed("a minute later", "198.41.0.9")
	w.names["nl.vpn.net"] = "198.41.0.10"
	w.now = w.now.Add(nodeNamesAgain)
	closed("the name leads elsewhere", "198.41.0.10")
	delete(w.names, "nl.vpn.net")
	w.restart()
	closed("without DNS again", "198.41.0.10")
	// What another version stored, or nobody, is no reason to be without a policy.
	w.exec(`UPDATE settings SET value = '"x"' WHERE key = $1`, nodeAddrsSetting)
	w.names["nl.vpn.net"] = "198.41.0.11"
	w.restart()
	closed("what was kept does not read", "198.41.0.11")
}

// The budget of the policy has what both ways out spent of the day, and a new day is another policy.
func TestBudgetsInThePolicy(t *testing.T) {
	w := newWorld(t)
	w.install("subs", "running", bridgeAddr)
	w.exec(`INSERT INTO addon_budget_use (iid, scope, budget, window_start, used) VALUES
		('subs', 'egress', 'egress_mib_per_day', $1, 30), ('subs', 'net/fetch', 'egress_mib_per_day', $1, 12)`, egress.Day(noon))
	w.round()
	got := w.file().Installs()[0].Budget
	if got.Limit <= 0 || got.Metered != 30 || got.Fetched != 12 || got.Day != egress.Day(noon) {
		t.Errorf("the budget is %+v", got)
	}
	w.now = w.now.Add(24 * time.Hour)
	w.round()
	if got := w.file().Installs()[0].Budget; got.Metered != 0 || got.Day != egress.Day(w.now) {
		t.Errorf("a day later the budget is %+v", got)
	}
}

// The limit the admin lowers is in the next policy, for the proxy and for net/fetch alike, and at 0
// nothing is left of the day; without his word it is the tier's again.
func TestLoweredBudgetInThePolicy(t *testing.T) {
	w := newWorld(t)
	w.install("subs", "running", bridgeAddr)
	w.round()
	tier := w.file().Installs()[0].Budget.Limit
	for _, c := range []struct {
		left any
		want int64
	}{{10, 10 << 20}, {0, 0}, {nil, tier}} {
		w.exec(`UPDATE addon_installs SET egress_mib_per_day = $1`, c.left)
		w.round()
		for way, policy := range map[string]*egress.Policy{"the proxy": w.file(), "net/fetch": w.keep.Policy()} {
			if got := policy.Installs()[0].Budget; got.Limit != c.want || got.Left(0, noon) != c.want {
				t.Errorf("left %v: %s has %+v, want %d", c.left, way, got, c.want)
			}
		}
	}
}

// counted counts the queries.
type counted struct {
	db.DBTX
	queries []string
}

func (c *counted) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.queries = append(c.queries, query)
	return c.DBTX.QueryContext(ctx, query, args...)
}

// However many installations there are, their grants are one query.
func TestPolicyIsOneQuery(t *testing.T) {
	w := newWorld(t)
	for i, iid := range []string{"a", "b", "c"} {
		w.install(iid, "running", netip.AddrFrom4([4]byte{172, 30, 0, byte(10 + i)}).String())
	}
	c := &counted{DBTX: w.st.DB}
	w.keep.build.q = db.New(c)
	w.round()
	if len(w.file().Installs()) != 3 || len(c.queries) != 1 {
		t.Errorf("%d queries for %q", len(c.queries), lets(w.file()))
	}
}
