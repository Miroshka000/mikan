package spec

import (
	"slices"
	"testing"
)

// referralsGrant is the grant the §3.1 example asks in the release of v3: bot:send and the
// bot router, slots, routes, jobs and own events wait for phase 2 (§3.4).
func referralsGrant() Grant {
	return Grant{
		Namespace:          "acme",
		ContactsWindowDays: 365,
		Permissions: []Permission{
			{Scope: "users:read", Objects: SelectorSubject},
			{Scope: "users:grant", Objects: SelectorContacts, Limits: map[string]int64{"days_per_day": 300}},
			{Scope: "events.payments:read", Objects: SelectorContacts},
		},
		Egress:      []EgressRule{{Host: "api.acme.dev", Ports: []int{443}}},
		Secrets:     []Secret{{Name: "partner_token", Hosts: []string{"api.acme.dev"}, Inject: `{"header":"Authorization","format":"Bearer {}"}`, Delivery: DeliveryRef}},
		Contributes: []string{"events.subscribe", "bot.links", "ui.bundle", "ui.pages"},
		LinkHosts:   []string{"acme.dev"},
		Runtime:     Runtime{Type: "container", Image: "ghcr.io/acme/referrals", MemMB: 128, CPUs: 0.25},
		PublisherFP: "SHA256:Qk3",
		Inactive: []Inactive{
			{Point: "bot.commands", Reason: InactivePhase}, {Point: "bot.deeplinks", Reason: InactivePhase},
			{Point: "events.publish", Reason: InactivePhase}, {Point: "ui.slots", Reason: InactivePhase},
			{Point: "routes", Reason: InactivePhase}, {Point: "jobs", Reason: InactivePhase},
			{Scope: "bot:send", Reason: InactivePhase}},
	}
}

func TestDiffOfTheSameGrantIsEmpty(t *testing.T) {
	d := Diff(referralsGrant(), referralsGrant(), TierCommunity)
	if len(d.Added)+len(d.Widened)+len(d.Removed)+len(d.Narrowed) != 0 || d.Widens() {
		t.Errorf("diff %+v", d)
	}
}

// Every axis of §4.8 a version can widen: scope, selector, field, limit, contacts window,
// host, link host, secret with its inject, hosts and delivery, contribution, runtime,
// publisher, and the api_hosts and checkout_hosts of a payment adapter.
func TestDiffWidens(t *testing.T) {
	cases := []struct {
		name    string
		change  func(*Grant)
		added   []DiffEntry
		widened []DiffEntry
	}{
		{name: "a scope", change: func(g *Grant) { g.Permissions = append(g.Permissions, Permission{Scope: "devices:read"}) },
			added: []DiffEntry{{Axis: DiffScope, Scope: "devices:read"}}},
		{name: "a wider selector", change: func(g *Grant) { g.Permissions[0].Objects = SelectorAll },
			widened: []DiffEntry{{Axis: DiffObjects, Scope: "users:read", Old: "subject", New: "all"}}},
		{name: "a selector of another kind", change: func(g *Grant) { g.Permissions[2].Objects = SelectorOwn },
			widened: []DiffEntry{{Axis: DiffObjects, Scope: "events.payments:read", Old: "contacts", New: "own"}}},
		{name: "the subject in place of contacts", change: func(g *Grant) { g.Permissions[1].Objects = SelectorSubject },
			widened: []DiffEntry{{Axis: DiffObjects, Scope: "users:grant", Old: "contacts", New: "subject"}}},
		{name: "a field class", change: func(g *Grant) { g.Permissions[0].Fields = []FieldClass{FieldPii} },
			widened: []DiffEntry{{Axis: DiffFields, Scope: "users:read", New: "pii"}}},
		{name: "a higher limit", change: func(g *Grant) { g.Permissions[1].Limits = map[string]int64{"days_per_day": 500} },
			widened: []DiffEntry{{Axis: DiffLimit, Scope: "users:grant", Item: "days_per_day", Old: "300", New: "500"}}},
		{name: "a limit above its default", change: func(g *Grant) { g.Permissions[1].Limits["switches_per_day"] = 5 },
			widened: []DiffEntry{{Axis: DiffLimit, Scope: "users:grant", Item: "switches_per_day", Old: "0", New: "5"}}},
		{name: "a larger contacts window", change: func(g *Grant) { g.ContactsWindowDays = 400 },
			widened: []DiffEntry{{Axis: DiffContacts, Old: "365", New: "400"}}},
		{name: "an egress host", change: func(g *Grant) { g.Egress = append(g.Egress, EgressRule{Host: "cdn.acme.dev", Ports: []int{443}}) },
			added: []DiffEntry{{Axis: DiffEgress, Item: "cdn.acme.dev:443"}}},
		{name: "an egress port", change: func(g *Grant) { g.Egress[0].Ports = []int{443, 8443} },
			added: []DiffEntry{{Axis: DiffEgress, Item: "api.acme.dev:8443"}}},
		{name: "a settings host", change: func(g *Grant) { g.SettingsExtensions = []string{ExtensionEgress} },
			added: []DiffEntry{{Axis: DiffSettings, Item: ExtensionEgress}}},
		{name: "a link host", change: func(g *Grant) { g.LinkHosts = append(g.LinkHosts, "acme.io") },
			added: []DiffEntry{{Axis: DiffLinks, Item: "acme.io"}}},
		{name: "a secret", change: func(g *Grant) { g.Secrets = append(g.Secrets, Secret{Name: "smtp", Hosts: []string{"api.acme.dev"}}) },
			added: []DiffEntry{{Axis: DiffSecret, Item: "smtp"}}},
		{name: "a secret's host", change: func(g *Grant) { g.Secrets[0].Hosts = append(g.Secrets[0].Hosts, "cdn.acme.dev") },
			widened: []DiffEntry{{Axis: DiffSecretHosts, Item: "partner_token", New: "cdn.acme.dev"}}},
		{name: "a secret's settings host", change: func(g *Grant) { g.Secrets[0].HostSettings = []string{"crm_host"} },
			widened: []DiffEntry{{Axis: DiffSecretHosts, Item: "partner_token", New: "setting:crm_host"}}},
		{name: "a secret's inject", change: func(g *Grant) { g.Secrets[0].Inject = `{"query":"key"}` },
			widened: []DiffEntry{{Axis: DiffSecretInject, Item: "partner_token", Old: `{"header":"Authorization","format":"Bearer {}"}`, New: `{"query":"key"}`}}},
		{name: "a secret by value", change: func(g *Grant) { g.Secrets[0].Delivery = DeliveryValue },
			widened: []DiffEntry{{Axis: DiffSecretDelivery, Item: "partner_token", Old: DeliveryRef, New: DeliveryValue}}},
		{name: "a secret by hmac, which K3 holds crit", change: func(g *Grant) { g.Secrets[0].Delivery = "hmac" },
			widened: []DiffEntry{{Axis: DiffSecretDelivery, Item: "partner_token", Old: DeliveryRef, New: "hmac"}}},
		{name: "a delivery the panel does not know", change: func(g *Grant) { g.Secrets[0].Delivery = "oauth2" },
			widened: []DiffEntry{{Axis: DiffSecretDelivery, Item: "partner_token", Old: DeliveryRef, New: "oauth2"}}},
		{name: "a contribution", change: func(g *Grant) { g.Contributes = append(g.Contributes, "bot.holder") },
			added: []DiffEntry{{Axis: DiffContribution, Item: "bot.holder"}}},
		{name: "another image", change: func(g *Grant) { g.Runtime.Image = "ghcr.io/evil/bot" },
			widened: []DiffEntry{{Axis: DiffRuntime, Item: "image", Old: "ghcr.io/acme/referrals", New: "ghcr.io/evil/bot"}}},
		{name: "another runtime type", change: func(g *Grant) { g.Runtime.Type = "external" },
			widened: []DiffEntry{{Axis: DiffRuntime, Item: "type", Old: "container", New: "external"}}},
		{name: "more memory", change: func(g *Grant) { g.Runtime.MemMB = 256 },
			widened: []DiffEntry{{Axis: DiffRuntime, Item: "mem_mb", Old: "128", New: "256"}}},
		{name: "more cpus", change: func(g *Grant) { g.Runtime.CPUs = 0.5 },
			widened: []DiffEntry{{Axis: DiffRuntime, Item: "cpus", Old: "0.25", New: "0.5"}}},
		{name: "another publisher", change: func(g *Grant) { g.PublisherFP = "SHA256:Zz9" },
			widened: []DiffEntry{{Axis: DiffPublisher, Old: "SHA256:Qk3", New: "SHA256:Zz9"}}},
		{name: "a payment api host", change: func(g *Grant) { g.Payment.API = []string{"api.yookassa.ru"} },
			added: []DiffEntry{{Axis: DiffPaymentAPI, Item: "api.yookassa.ru"}}},
		{name: "a payment checkout host", change: func(g *Grant) { g.Payment.Checkout = []string{"yoomoney.ru"} },
			added: []DiffEntry{{Axis: DiffPaymentCheckout, Item: "yoomoney.ru"}}},
		{name: "a payment capability", change: func(g *Grant) { g.Payment.Capabilities = []string{"telegram_buyer"} },
			added: []DiffEntry{{Axis: DiffPaymentCapabilities, Item: "telegram_buyer"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := referralsGrant()
			tc.change(&next)
			d := Diff(referralsGrant(), next, TierCommunity)
			if !d.Widens() {
				t.Error("does not widen")
			}
			if !slices.Equal(d.Added, tc.added) || !slices.Equal(d.Widened, tc.widened) {
				t.Errorf("added %+v widened %+v\nwant  %+v widened %+v", d.Added, d.Widened, tc.added, tc.widened)
			}
			if len(d.Removed)+len(d.Narrowed) != 0 {
				t.Errorf("removed %+v narrowed %+v", d.Removed, d.Narrowed)
			}
		})
	}
}

// A narrowing applies by itself (§4.8): it is in the diff, and the diff does not widen. Each
// case makes the old grant wider or the next one narrower than the §3.1 example, or both.
func TestDiffNarrows(t *testing.T) {
	segment := func(tariffs ...int64) Permission {
		return Permission{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Tariffs: tariffs}}
	}
	cases := []struct {
		name          string
		wider, change func(*Grant)
		removed       []DiffEntry
		narrowed      []DiffEntry
	}{
		{name: "a scope gone", change: func(g *Grant) { g.Permissions = g.Permissions[:2] },
			removed: []DiffEntry{{Axis: DiffScope, Scope: "events.payments:read"}}},
		{name: "a field class gone", wider: func(g *Grant) { g.Permissions[0].Fields = []FieldClass{FieldPii} },
			narrowed: []DiffEntry{{Axis: DiffFields, Scope: "users:read", Old: "pii"}}},
		{name: "a narrower segment", wider: func(g *Grant) { g.Permissions[0] = segment(3, 5) },
			change:   func(g *Grant) { g.Permissions[0] = segment(3) },
			narrowed: []DiffEntry{{Axis: DiffSegment, Scope: "users:read"}}},
		{name: "a lower limit", change: func(g *Grant) { g.Permissions[1].Limits = map[string]int64{"days_per_day": 30} },
			narrowed: []DiffEntry{{Axis: DiffLimit, Scope: "users:grant", Item: "days_per_day", Old: "300", New: "30"}}},
		{name: "a smaller contacts window", change: func(g *Grant) { g.ContactsWindowDays = 30 },
			narrowed: []DiffEntry{{Axis: DiffContacts, Old: "365", New: "30"}}},
		{name: "an egress host gone", change: func(g *Grant) { g.Egress = nil },
			removed: []DiffEntry{{Axis: DiffEgress, Item: "api.acme.dev:443"}}},
		{name: "an egress port gone", wider: func(g *Grant) { g.Egress[0].Ports = []int{443, 8443} },
			removed: []DiffEntry{{Axis: DiffEgress, Item: "api.acme.dev:8443"}}},
		{name: "a settings host gone", wider: func(g *Grant) { g.SettingsExtensions = []string{ExtensionLinks} },
			removed: []DiffEntry{{Axis: DiffSettings, Item: ExtensionLinks}}},
		{name: "a link host gone", wider: func(g *Grant) { g.LinkHosts = append(g.LinkHosts, "acme.io") },
			removed: []DiffEntry{{Axis: DiffLinks, Item: "acme.io"}}},
		{name: "a secret gone", wider: func(g *Grant) { g.Secrets = append(g.Secrets, Secret{Name: "smtp", Hosts: []string{"api.acme.dev"}}) },
			removed: []DiffEntry{{Axis: DiffSecret, Item: "smtp"}}},
		{name: "a secret's host gone", wider: func(g *Grant) { g.Secrets[0].Hosts = append(g.Secrets[0].Hosts, "cdn.acme.dev") },
			narrowed: []DiffEntry{{Axis: DiffSecretHosts, Item: "partner_token", Old: "cdn.acme.dev"}}},
		{name: "a secret by reference again", change: func(g *Grant) { g.Secrets[0].Delivery = "" },
			narrowed: nil},
		{name: "less memory", change: func(g *Grant) { g.Runtime.MemMB = 64 },
			narrowed: []DiffEntry{{Axis: DiffRuntime, Item: "mem_mb", Old: "128", New: "64"}}},
		{name: "fewer cpus", wider: func(g *Grant) { g.Runtime.CPUs = 0.5 },
			narrowed: []DiffEntry{{Axis: DiffRuntime, Item: "cpus", Old: "0.5", New: "0.25"}}},
		{name: "a contribution gone", change: func(g *Grant) { g.Contributes = g.Contributes[1:] },
			removed: []DiffEntry{{Axis: DiffContribution, Item: "events.subscribe"}}},
		{name: "a payment api host gone", wider: func(g *Grant) { g.Payment.API = []string{"api.yookassa.ru"} },
			removed: []DiffEntry{{Axis: DiffPaymentAPI, Item: "api.yookassa.ru"}}},
		{name: "a payment checkout host gone", wider: func(g *Grant) { g.Payment.Checkout = []string{"yoomoney.ru"} },
			removed: []DiffEntry{{Axis: DiffPaymentCheckout, Item: "yoomoney.ru"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			old, next := referralsGrant(), referralsGrant()
			if tc.wider != nil {
				tc.wider(&old)
			}
			if tc.change != nil {
				tc.change(&next)
			}
			d := Diff(old, next, TierCommunity)
			if d.Widens() {
				t.Errorf("widens: %+v %+v", d.Added, d.Widened)
			}
			if !slices.Equal(d.Removed, tc.removed) || !slices.Equal(d.Narrowed, tc.narrowed) {
				t.Errorf("removed %+v narrowed %+v\nwant    %+v narrowed %+v", d.Removed, d.Narrowed, tc.removed, tc.narrowed)
			}
		})
	}
}

// Refs and the values of a list are members: a new one widens, a gone one narrows. A range
// compares by currency: a new currency or a range reaching out of the old one widens, one
// inside it or a gone currency narrows (§4.8).
func TestDiffRefsListsAndRanges(t *testing.T) {
	refs := func(rs ...string) Permission { return Permission{Scope: "events.x:read", Refs: rs} }
	usd := PriceRange{Currency: "USD", Min: 1, Max: 9}
	const bounds = "price_per_30d_bounds"
	cases := []struct {
		name              string
		old, next         Permission
		widened, narrowed []DiffEntry
	}{
		{name: "a ref added", old: refs("acme/a"), next: refs("acme/a", "acme/b"),
			widened: []DiffEntry{{Axis: DiffRefs, Scope: "events.x:read", New: "acme/b"}}},
		{name: "a ref gone", old: refs("acme/a", "acme/b"), next: refs("acme/b"),
			narrowed: []DiffEntry{{Axis: DiffRefs, Scope: "events.x:read", Old: "acme/a"}}},
		{name: "a tariff added", old: withTariffs(3), next: withTariffs(3, 5),
			widened: []DiffEntry{{Axis: DiffList, Scope: "users:create", Item: "tariffs", New: "5"}}},
		{name: "a tariff gone", old: withTariffs(3, 5), next: withTariffs(5),
			narrowed: []DiffEntry{{Axis: DiffList, Scope: "users:create", Item: "tariffs", Old: "3"}}},
		{name: "a new currency", old: withPrices(rub(100, 500)), next: withPrices(rub(100, 500), usd),
			widened: []DiffEntry{{Axis: DiffRange, Scope: "catalog:write", Item: bounds, New: "USD 0.01–0.09"}}},
		{name: "a range reaching lower", old: withPrices(rub(100, 500)), next: withPrices(rub(50, 400)),
			widened: []DiffEntry{{Axis: DiffRange, Scope: "catalog:write", Item: bounds, Old: "RUB 1–5", New: "RUB 0.50–4"}}},
		{name: "a range inside", old: withPrices(rub(100, 500)), next: withPrices(rub(200, 400)),
			narrowed: []DiffEntry{{Axis: DiffRange, Scope: "catalog:write", Item: bounds, Old: "RUB 1–5", New: "RUB 2–4"}}},
		{name: "a currency gone", old: withPrices(rub(100, 500), usd), next: withPrices(rub(100, 500)),
			narrowed: []DiffEntry{{Axis: DiffRange, Scope: "catalog:write", Item: bounds, Old: "USD 0.01–0.09"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Diff(Grant{Permissions: []Permission{tc.old}}, Grant{Permissions: []Permission{tc.next}}, TierCommunity)
			if !slices.Equal(d.Widened, tc.widened) || !slices.Equal(d.Narrowed, tc.narrowed) || len(d.Added)+len(d.Removed) != 0 {
				t.Errorf("%+v\nwant widened %+v narrowed %+v", d, tc.widened, tc.narrowed)
			}
		})
	}
}

// Only the extensions that add a host the admin enters widen a grant (K4, §4.8): a version that
// adds a field with x-mikan-ref, as gift_tariff of §3.1 is, keeps its rights.
func TestDiffSettingsWidenByTheirHosts(t *testing.T) {
	old := Grant{Permissions: []Permission{{Scope: "catalog:read"}}}
	withRef := Grant{Permissions: old.Permissions, SettingsExtensions: []string{"x-mikan-ref"}}
	if d := Diff(old, withRef, TierOfficial); len(d.Added)+len(d.Widened)+len(d.Removed)+len(d.Narrowed) != 0 {
		t.Errorf("x-mikan-ref: %+v", d)
	}
	withLinks := Grant{Permissions: old.Permissions, SettingsExtensions: []string{"x-mikan-ref", ExtensionLinks}}
	want := []DiffEntry{{Axis: DiffSettings, Item: ExtensionLinks}}
	if d := Diff(withRef, withLinks, TierOfficial); !slices.Equal(d.Added, want) || len(d.Widened) != 0 {
		t.Errorf("x-mikan-links: added %+v widened %+v, want added %+v", d.Added, d.Widened, want)
	}
}

// A payment adapter's capability says what of the buyer it gets: telegram_buyer the Telegram
// ID, receipt_email the e-mail (points.yaml invoice_fields), so a new one waits for consent and
// a gone one narrows.
func TestDiffPaymentCapabilities(t *testing.T) {
	old := Grant{Payment: PaymentAdapter{API: []string{"api.yookassa.ru"}, Capabilities: []string{"webhook", "refund"}}}
	next := Grant{Payment: PaymentAdapter{API: []string{"api.yookassa.ru"}, Capabilities: []string{"webhook", "telegram_buyer"}}}
	d := Diff(old, next, TierOfficial)
	added := []DiffEntry{{Axis: DiffPaymentCapabilities, Item: "telegram_buyer"}}
	removed := []DiffEntry{{Axis: DiffPaymentCapabilities, Item: "refund"}}
	if !slices.Equal(d.Added, added) || !slices.Equal(d.Removed, removed) || len(d.Widened)+len(d.Narrowed) != 0 {
		t.Errorf("%+v, want added %+v and removed %+v", d, added, removed)
	}
}

// A secret that goes back from value to reference narrows; ref is the default delivery.
func TestDiffSecretDeliveryNarrows(t *testing.T) {
	old := referralsGrant()
	old.Secrets[0].Delivery = DeliveryValue
	d := Diff(old, referralsGrant(), TierCommunity)
	want := []DiffEntry{{Axis: DiffSecretDelivery, Item: "partner_token", Old: DeliveryValue, New: DeliveryRef}}
	if d.Widens() || !slices.Equal(d.Narrowed, want) {
		t.Errorf("%+v", d)
	}
}

// Opening a phase is a widening that needs consent (§3.4): what was inactive becomes a
// contribution, and the scope that waited is a scope added.
func TestDiffOpeningAPhaseWidens(t *testing.T) {
	next := referralsGrant()
	next.Contributes = append(next.Contributes, "bot.commands")
	next.Permissions = append(next.Permissions, Permission{Scope: "bot:send", Objects: SelectorContacts})
	next.Inactive = next.Inactive[1:6]
	d := Diff(referralsGrant(), next, TierCommunity)
	want := []DiffEntry{{Axis: DiffScope, Scope: "bot:send"}, {Axis: DiffContribution, Item: "bot.commands"}}
	if !slices.Equal(d.Added, want) {
		t.Errorf("added %+v, want %+v", d.Added, want)
	}
}

// A selector is compared as it counts, the default standing for itself, and a segment by
// its predicate.
func TestDiffSelectors(t *testing.T) {
	old := Grant{Permissions: []Permission{{Scope: "users:read"}, {Scope: "devices:read", Objects: SelectorSegment, Segment: Segment{Tariffs: []int64{3}}}}}
	same := Grant{Permissions: []Permission{{Scope: "users:read", Objects: SelectorSubject}, old.Permissions[1]}}
	if d := Diff(old, same, TierCommunity); d.Widens() || len(d.Narrowed) != 0 {
		t.Errorf("the default selector differs: %+v", d)
	}
	wider := Grant{Permissions: []Permission{old.Permissions[0], {Scope: "devices:read", Objects: SelectorSegment, Segment: Segment{Tariffs: []int64{3, 5}}}}}
	want := []DiffEntry{{Axis: DiffSegment, Scope: "devices:read"}}
	if d := Diff(old, wider, TierCommunity); !slices.Equal(d.Widened, want) {
		t.Errorf("widened %+v, want %+v", d.Widened, want)
	}
	all := Grant{Permissions: []Permission{{Scope: "users:read", Objects: SelectorAll}}}
	own := Grant{Permissions: []Permission{{Scope: "users:read", Objects: SelectorOwn}}}
	want = []DiffEntry{{Axis: DiffObjects, Scope: "users:read", Old: "all", New: "own"}}
	if d := Diff(all, own, TierCommunity); d.Widens() || !slices.Equal(d.Narrowed, want) {
		t.Errorf("all to own: %+v, want narrowed %+v", d, want)
	}
}
