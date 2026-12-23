package subsrc

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/sub/apps"
	submodel "mikan/internal/sub/model"
)

// The admin's word keeps a node out at once; a node that does not answer the panel, only
// after nodeDownForAuto; one never checked, or answering, stays in.
func TestOutOfAuto(t *testing.T) {
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	down := func(d time.Duration) NodeHealth { return NodeHealth{Since: now.Add(-d)} }
	for _, c := range []struct {
		name   string
		noAuto int64
		hv     NodeHealth
		known  bool
		want   bool
	}{
		{"the admin's word", 1, NodeHealth{OK: true}, true, true},
		{"answering", 0, NodeHealth{OK: true}, true, false},
		{"not checked yet", 0, NodeHealth{}, false, false},
		{"silent for a minute", 0, down(time.Minute), true, false},
		{"silent long enough", 0, down(nodeDownForAuto), true, true},
	} {
		if got := outOfAuto(c.noAuto, c.hv, c.known, now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// fakeNodes is what the node syncers would say of the nodes, by id.
type fakeNodes struct {
	health map[int64]NodeHealth
	served map[int64]string
}

func (f fakeNodes) Health(id int64) (NodeHealth, bool) { h, ok := f.health[id]; return h, ok }
func (f fakeNodes) ServedPin(id int64) (string, bool)  { p, ok := f.served[id]; return p, ok }

// pickByName pins a node's certificate by the node's name.
type pickByName struct{}

func (pickByName) Pick(n db.Node) (string, error) { return "picked-" + n.Name, nil }

// The config carries the panel's settings, templates, rules and tariffs, and the nodes
// turned on: a remote node's addresses go direct, the pin it serves wins over the one
// picked now, and one older than the key per user gets one key.
func TestLoadConfig(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	set := settings.New(st.Q)
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyDomain: "panel.example.com", settings.KeySubDomain: "sub.example.com"} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	node := func(name, host, domain string) db.Node {
		t.Helper()
		n, err := st.Q.CreateNode(ctx, db.CreateNodeParams{Name: name, Address: name + ":1", PublicHost: host, Domain: domain, CreatedAt: 1, UpdatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	old, fresh := node("old", "198.51.100.1", "old.example.com"), node("fresh", "198.51.100.2", "")
	off := node("off", "198.51.100.3", "off.example.com")
	if _, err := st.Q.UpdateNode(ctx, db.UpdateNodeParams{Name: off.Name, Address: off.Address, PublicHost: off.PublicHost, Domain: off.Domain, Enabled: 0, UpdatedAt: 1, ID: off.ID}); err != nil {
		t.Fatal(err)
	}
	tpl, err := st.Q.CreateSubTemplate(ctx, db.CreateSubTemplateParams{Core: "mihomo", Name: "Clash", Body: "rules: [MATCH,DIRECT]\n", At: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveRules(ctx, st.Q, []apps.Rule{testRule("named", apps.Action{Template: tpl.ID})}); err != nil {
		t.Fatal(err)
	}
	tariff, err := st.Q.CreateTariff(ctx, db.CreateTariffParams{Name: "Pro", DurationDays: 30, ResetStrategy: "none", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	nodes := fakeNodes{
		health: map[int64]NodeHealth{old.ID: {OK: true, Version: "0.5.1.0"}, fresh.ID: {OK: true, Version: "0.5.2.0"}},
		served: map[int64]string{fresh.ID: "served"},
	}
	now := time.Unix(1_800_000_000, 0)
	cfg, err := LoadConfig(ctx, ConfigDeps{Settings: set, Q: st.Q, Pages: subpage.NewService(st.Q), Now: func() time.Time { return now },
		SubBase: func(context.Context) string { return "" }, Nodes: nodes, TLS: pickByName{}})
	if err != nil {
		t.Fatal(err)
	}

	byName := map[string]submodel.Node{}
	for _, n := range cfg.Nodes {
		byName[n.Name] = n
	}
	if _, ok := byName["off"]; ok {
		t.Errorf("a node turned off is served: %+v", cfg.Nodes)
	}
	o, f := byName["old"], byName["fresh"]
	if o.Endpoint.Host != "old.example.com" || o.Endpoint.SNI != "old.example.com" || f.Endpoint.Host != "198.51.100.2" {
		t.Errorf("endpoints: old %+v, fresh %+v", o.Endpoint, f.Endpoint)
	}
	if !o.SSOneKey || f.SSOneKey {
		t.Errorf("one key: old %v, fresh %v", o.SSOneKey, f.SSOneKey)
	}
	if o.Endpoint.PinSHA256 != "picked-old" || f.Endpoint.PinSHA256 != "served" {
		t.Errorf("pins: old %q, fresh %q", o.Endpoint.PinSHA256, f.Endpoint.PinSHA256)
	}
	// The panel's hosts are every profile's; a node's own go only with the node (Config.Profile).
	if want := []string{"203.0.113.10", "panel.example.com", "sub.example.com"}; !reflect.DeepEqual(cfg.Direct, want) {
		t.Errorf("direct %q, want %q", cfg.Direct, want)
	}
	if want := []string{"198.51.100.1", "old.example.com"}; !reflect.DeepEqual(o.Hosts, want) {
		t.Errorf("the old node's hosts %q, want %q", o.Hosts, want)
	}
	if want := []string{"198.51.100.2", ""}; !reflect.DeepEqual(f.Hosts, want) {
		t.Errorf("the fresh node's hosts %q, want %q", f.Hosts, want)
	}
	onFresh := cfg.Profile([]submodel.Proxy{{Node: f.ID}}).Direct
	if want := []string{"203.0.113.10", "panel.example.com", "sub.example.com", "198.51.100.2", ""}; !reflect.DeepEqual(onFresh, want) {
		t.Errorf("a client of the fresh node alone keeps %q out of the tunnel, want %q: the other node is not its to know", onFresh, want)
	}

	if len(cfg.Templates) != 1 || cfg.Templates[0].ID != tpl.ID {
		t.Errorf("templates %+v", cfg.Templates)
	}
	if d := cfg.Responses.Decide(http.Header{"User-Agent": {"named/1.0"}}); d.Rule != "named" {
		t.Errorf("the admin's rule does not decide: %+v", d)
	}
	if cfg.Tariffs[tariff.ID] != "Pro" {
		t.Errorf("tariffs %v", cfg.Tariffs)
	}
}

// A panel installed without a node of its own serves no servers of the own node its database
// has all the same (a backup of a panel with its node): nothing runs them on its server.
func TestLoadConfigWithoutLocalNode(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	remote, err := st.Q.CreateNode(ctx, db.CreateNodeParams{Name: "nl", Address: "198.51.100.1:2222", PublicHost: "198.51.100.1", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		off  bool
		want []int64
	}{{false, []int64{store.LocalNode, remote.ID}}, {true, []int64{remote.ID}}} {
		cfg, err := LoadConfig(ctx, ConfigDeps{Settings: settings.New(st.Q), Q: st.Q, Pages: subpage.NewService(st.Q), Now: time.Now,
			SubBase: func(context.Context) string { return "" }, LocalNodeOff: c.off})
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, n := range cfg.Nodes {
			got = append(got, n.ID)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("local node off %v: nodes %v, want %v", c.off, got, c.want)
		}
	}
}

// The apps take the logo uploaded for the page when the brand has no link of its own, and the
// clients of a group with a logo of its own that one (forGroup). Without the brand in the apps
// or without the subscriptions' address, the uploads are not looked at.
func TestLoadConfigLogos(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	set := settings.New(st.Q)
	for name, hash := range map[string]string{subpage.AssetLogo: "p1", subpage.GroupAsset(subpage.AssetLogo, 7): "g7", subpage.AssetBackground: "b1"} {
		if err := st.Q.PutSubAsset(ctx, db.PutSubAssetParams{Name: name, ContentType: "image/png", Data: []byte("\x89PNG"), Hash: hash, UpdatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	const base, own = "https://vpn.example.com/sub", "https://cdn.example.com/logo.png"
	groups := map[int64]string{7: base + "/brand/logo-g7?v=g7"}
	for _, c := range []struct {
		name       string
		brand      bool
		base, link string
		logo       string
		groups     map[int64]string
	}{
		{"the page's logo", true, base, "", base + "/brand/logo?v=p1", groups},
		{"a link of its own", true, base, own, own, groups},
		{"no brand in the apps", false, base, "", "", nil},
		{"no address", true, "", own, own, nil},
	} {
		for k, v := range map[string]any{settings.KeyAppBranding: c.brand, settings.KeyBrandLogo: c.link} {
			if err := settings.Set(ctx, set, k, v); err != nil {
				t.Fatal(err)
			}
		}
		cfg, err := LoadConfig(ctx, ConfigDeps{Settings: set, Q: st.Q, Pages: subpage.NewService(st.Q), Now: time.Now,
			SubBase: func(context.Context) string { return c.base }})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if cfg.App.LogoURL != c.logo || !reflect.DeepEqual(cfg.GroupLogos, c.groups) {
			t.Errorf("%s: logo %q, the groups' %#v; want %q, %#v", c.name, cfg.App.LogoURL, cfg.GroupLogos, c.logo, c.groups)
		}
	}
}

// The addresses the subscriptions moved to are the links' base there: the port of the links
// unless the address names one, and the secret path. Without an address of the links, or with a
// saved address that is no longer one, there is none.
func TestLoadConfigMoveBases(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	set := settings.New(st.Q)
	for _, c := range []struct {
		name, base, move, spare string
		wantMove, wantSpare     string
	}{
		{"both", "https://vpn.example.com:8443/sub", "new.example.net", "203.0.113.10:2053", "https://new.example.net:8443/sub", "https://203.0.113.10:2053/sub"},
		{"none", "https://vpn.example.com/sub", "", "", "", ""},
		{"no address of the links", "", "new.example.net", "spare.example.org", "", ""},
		{"no longer an address", "https://vpn.example.com/sub", "localhost", "spare.example.org:443", "", "https://spare.example.org/sub"},
	} {
		for k, v := range map[string]string{settings.KeySubMoveHost: c.move, settings.KeySubFallbackHost: c.spare} {
			if err := settings.Set(ctx, set, k, v); err != nil {
				t.Fatal(err)
			}
		}
		cfg, err := LoadConfig(ctx, ConfigDeps{Settings: set, Q: st.Q, Pages: subpage.NewService(st.Q), Now: time.Now,
			SubBase: func(context.Context) string { return c.base }})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if cfg.MoveBase != c.wantMove || cfg.FallbackBase != c.wantSpare {
			t.Errorf("%s: %q, %q; want %q, %q", c.name, cfg.MoveBase, cfg.FallbackBase, c.wantMove, c.wantSpare)
		}
	}
}

// The inbound of the payment access is served while its node lets a payment through: the
// panel's own node always, another only while its last health check finds it up and able to.
// An inbound that is gone leaves the config without one, and the config is still made.
func TestLoadConfigPaymentInbound(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	set := settings.New(st.Q)
	nl, err := st.Q.CreateNode(ctx, db.CreateNodeParams{Name: "nl", Address: "198.51.100.1:2222", PublicHost: "198.51.100.1", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	vless := func(node int64, name string) db.Inbound {
		t.Helper()
		config, err := presets.NewConfig("vless_reality_vision", "")
		if err != nil {
			t.Fatal(err)
		}
		in, err := st.Q.CreateInbound(ctx, db.CreateInboundParams{NodeID: node, Name: name, Preset: "vless_reality_vision", Port: "443", Config: config, CreatedAt: 1, UpdatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	own, remote := vless(store.LocalNode, "own"), vless(nl.ID, "nl")
	able := map[int64]NodeHealth{nl.ID: {OK: true, PaymentAccess: true}}
	for _, c := range []struct {
		name    string
		inbound int64
		health  map[int64]NodeHealth
		want    db.Inbound
	}{
		{"on the panel's own node", own.ID, nil, own},
		{"on a node able to", remote.ID, able, remote},
		{"on a node too old for it", remote.ID, map[int64]NodeHealth{nl.ID: {OK: true}}, db.Inbound{}},
		{"on a node that does not answer", remote.ID, map[int64]NodeHealth{nl.ID: {PaymentAccess: true}}, db.Inbound{}},
		{"on a node never checked", remote.ID, nil, db.Inbound{}},
		{"gone", remote.ID + 1000, able, db.Inbound{}},
		{"none", 0, able, db.Inbound{}},
	} {
		access := domain.PaymentAccess{InboundID: c.inbound, Days: 3, TrafficMiB: 150, SpeedMbps: 1, Domains: []string{}}
		if err := settings.Set(ctx, set, domain.KeyPaymentAccess, access); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(ctx, ConfigDeps{Settings: set, Q: st.Q, Pages: subpage.NewService(st.Q), Now: time.Now,
			SubBase: func(context.Context) string { return "" }, Nodes: fakeNodes{health: c.health}})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(cfg.PaymentAccess, access) || !reflect.DeepEqual(cfg.PaymentInbound, c.want) {
			t.Errorf("%s: access %+v, inbound %d; want %+v, %d", c.name, cfg.PaymentAccess, cfg.PaymentInbound.ID, access, c.want.ID)
		}
	}
}

// A read that fails stops LoadConfig: its error comes back as it is, with no config. Each read
// fails alone in its turn; with all of them failing, the version's error comes back, as the
// version is read first: a change made meanwhile moves it past the one an app holds.
func TestLoadConfigStopsAtAFailedRead(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	set := settings.New(st.Q)
	// The brand in the apps and an inbound of the payment access: the uploads and the inbound
	// are read too.
	for k, v := range map[string]any{settings.KeyAppBranding: true, domain.KeyPaymentAccess: domain.PaymentAccess{InboundID: 1, Days: 3, TrafficMiB: 150, SpeedMbps: 1}} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	d := ConfigDeps{Settings: set, Q: st.Q, Pages: subpage.NewService(st.Q), Now: time.Now, SubBase: func(context.Context) string { return "https://vpn.example.com/sub" }}
	if _, err := LoadConfig(ctx, d); err != nil {
		t.Fatal(err)
	}
	// read is one of LoadConfig's reads: fail makes it fail, undo puts back what fail changed,
	// failed tells its error as it is.
	type read struct {
		what       string
		fail, undo func() error
		failed     func(err error) bool
	}
	exec := func(query string, args ...any) func() error {
		return func() error {
			_, err := st.DB.ExecContext(ctx, query, args...)
			return err
		}
	}
	// setting stores v, a value the key's reader does not take, under key; undo puts back the
	// raw value stored before, or no row where there was none.
	setting := func(key string, v any) read {
		was, err := st.Q.GetSetting(ctx, key)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		undo := func() error { return st.Q.SetSetting(ctx, db.SetSettingParams{Key: key, Value: was}) }
		if err != nil {
			undo = exec("DELETE FROM settings WHERE key = $1", key)
		}
		return read{key, func() error { return settings.Set(ctx, set, key, v) }, undo,
			func(err error) bool { return strings.HasPrefix(err.Error(), "setting "+key+": ") }}
	}
	// table takes a table away, and undo brings it back: the database's error names it, 42P01
	// (undefined_table).
	table := func(name string) read {
		gone := name + "_gone"
		return read{name, exec("ALTER TABLE " + name + " RENAME TO " + gone), exec("ALTER TABLE " + gone + " RENAME TO " + name),
			func(err error) bool {
				var pg *pgconn.PgError
				return errors.As(err, &pg) && pg.Code == "42P01" && strings.Contains(pg.Message, `"`+name+`"`) && err.Error() == pg.Error()
			}}
	}
	reads := []read{
		table("sub_conn_version"),
		setting(settings.KeyPanelPort, "x"),
		setting(settings.KeyBrand, 1),
		setting(settings.KeySupportURL, 1),
		setting(settings.KeyDefaultLang, 1),
		// One of the texts read together, in no order among them.
		setting(settings.KeyRouting, 1),
		setting(settings.KeyRoutes, "x"),
		table("sub_templates"),
		table("server_sections"),
		setting(settings.DeviceBinding.Key, "on"),
		setting(settings.RequireHWID.Key, "on"),
		setting(settings.KeySubMoveHost, 1),
		setting(settings.KeySubFallbackHost, 1),
		setting(settings.KeyLegacySubKind, 1),
		setting(settings.KeyLegacySubSecret, 1),
		setting(settings.AppBranding.Key, "on"),
		setting(settings.HappHide.Key, "on"),
		setting(settings.InactiveServer.Key, "on"),
		setting(settings.XrayJSON.Key, "on"),
		setting(settings.KeyInactiveText, 1),
		// The response rules (LoadPolicy).
		setting(settings.KeySubBlockedText, 1),
		table("user_group_appearance"),
		table("tariffs"),
		// One of the texts read together, in no order among them.
		setting(settings.KeyAnnounce, 1),
		table("sub_assets"),
		setting(domain.KeyPaymentAccess, "x"),
		table("inbounds"),
		table("nodes"),
	}
	for i, r := range reads {
		if err := r.fail(); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(ctx, d)
		if err == nil || !r.failed(err) {
			t.Fatalf("read %d of %d failing (%s): %v", i+1, len(reads), r.what, err)
		}
		if !reflect.ValueOf(cfg).IsZero() {
			t.Errorf("read %d failing (%s): a config with the error: %+v", i+1, r.what, cfg)
		}
		if err := r.undo(); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range reads {
		if err := r.fail(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadConfig(ctx, d); err == nil || !reads[0].failed(err) {
		t.Fatalf("all %d reads failing: %v, want the version's error (%s)", len(reads), err, reads[0].what)
	}
}
