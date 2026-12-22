package v3migrate

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
)

// botRights are the permissions the official bot 3.x asks: its ceiling, all of it (§16.3).
var botRights = []string{
	`"scope": "bot:holder"`, `"scope": "bot:notices"`,
	`"scope": "accounts:read"`, `"scope": "accounts:act"`, `"scope": "accounts:link"`,
	`"scope": "billing:invoice"`, `"scope": "service:read"`, `"scope": "catalog:read"`,
	`"scope": "users:read", "objects": "subject", "fields": ["pii"]`,
	`"scope": "devices:read", "objects": "subject", "fields": ["pii"]`,
}

// botAsking is the check of a manifest of the official bot with permissions, bot:holder among them,
// each the members of one without its braces.
func botAsking(t *testing.T, permissions ...string) spec.Checked {
	t.Helper()
	list := make([]string, len(permissions))
	for i, p := range permissions {
		list[i] = "{" + p + `, "why": {"en": "It is needed"}}`
	}
	bot := contract(t).Telegram.Addon
	m, err := manifest.Parse(fmt.Appendf(nil, `{"manifest": 3, "ref": %q, "version": "3.0.0", "name": {"en": "Bot"}, "description": {"en": "The official bot"},
		"publisher": {"ns": "getmikan", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
		"engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "container", "image": %q, "digest": "sha256:%s"},
		"contributes": {"bot": {"holder": true}}, "permissions": [%s]}`, bot.Ref, bot.Image, strings.Repeat("ab", 32), strings.Join(list, ", ")))
	if err != nil {
		t.Fatal(err)
	}
	checked, refused := spec.CheckManifest(m, spec.CheckEnv{Tier: spec.TierOfficial, PanelFeatures: spec.PanelFeatures(),
		HostFeatures: slices.Collect(maps.Keys(spec.HostFeatures))})
	if refused != nil {
		t.Fatal(refused)
	}
	return checked
}

// everything is a ceiling that holds nothing back: every scope over whomever it may be, with all its
// classes and the most of its numbers.
func everything() []spec.Permission {
	var out []spec.Permission
	for _, name := range spec.ScopeNames {
		out = append(out, askingAll(spec.Scopes[name])...)
	}
	return out
}

// askingAll are the permissions of a scope at their widest, one for each selector unless all of them
// are below the first.
func askingAll(s spec.Scope) []spec.Permission {
	p := spec.Permission{Scope: s.Name, Fields: s.OptionalFields}
	for _, l := range s.Limits {
		if l.Max.Set {
			if p.Limits == nil {
				p.Limits = map[string]int64{}
			}
			p.Limits[l.Name] = l.Max.N
		}
	}
	if len(s.Objects) == 0 {
		return []spec.Permission{p}
	}
	if slices.Contains(s.Objects, spec.SelectorAll) {
		p.Objects = spec.SelectorAll
		return []spec.Permission{p}
	}
	var out []spec.Permission
	for _, o := range s.Objects {
		p.Objects = o
		out = append(out, p)
	}
	return out
}

// required are permissions the addon does not work without.
func required(perms ...spec.Permission) []Need {
	out := make([]Need, 0, len(perms))
	for _, p := range perms {
		out = append(out, Need{Permission: p})
	}
	return out
}

func told(entries []spec.DiffEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.String())
	}
	return out
}

// The condition of the release (§16.3): the rights the official bot of v2 has open all that bot 3.x
// asks, so it goes over with no word of the admin. The events it had and the alerts it could send do
// not go along (§16.7).
func TestTheOfficialBotGoesOverWhole(t *testing.T) {
	got := Carry(NeedsOf(botAsking(t, botRights...)), contract(t).Telegram.V2.Grant, spec.OfficialBotCeiling, spec.TierOfficial)
	want := []string{
		"bot:holder{bot_contacts} messages_per_day=1000", "bot:notices{bot_contacts}",
		"accounts:read{subject}", "accounts:act{subject}", "accounts:link{subject}",
		"billing:invoice{subject}", "service:read", "catalog:read",
		"users:read{subject pii}", "devices:read{subject pii}",
	}
	if !slices.Equal(lines(got.Granted), want) || len(want) != len(spec.OfficialBotCeiling) {
		t.Errorf("given %q, want %q, all %d of the ceiling", lines(got.Granted), want, len(spec.OfficialBotCeiling))
	}
	if len(got.Missing)+len(got.Withheld)+len(got.Unknown) > 0 {
		t.Errorf("missing %q, withheld %q, unknown %q", got.Missing, told(got.Withheld), got.Unknown)
	}
	lost := []string{"scope alerts:send", "scope events.payments:read", "scope events.users:read", "scope events.devices:read", "scope events.nodes:read"}
	if !slices.Equal(told(got.Narrowed), lost) {
		t.Errorf("narrowed %q, want %q", told(got.Narrowed), lost)
	}
}

// What each right does not open, under a ceiling that holds nothing back.
func TestCarryOpensNoMoreThanTheRight(t *testing.T) {
	const subject, contacts, all = spec.SelectorSubject, spec.SelectorContacts, spec.SelectorAll
	pii := []spec.FieldClass{spec.FieldPii}
	cases := []struct {
		name     string
		v2       string // rights apart by spaces
		asks     spec.Permission
		want     string // what is given, "" for nothing
		withheld string
	}{
		{"the subscriber the addon talks to is not every one", "users:read", spec.Permission{Scope: "users:read", Objects: all, Fields: pii},
			"users:read{subject pii}", "objects users:read all -> subject"},
		{"nor is he a contact", "users:read", spec.Permission{Scope: "users:read", Objects: contacts}, "", "scope users:read"},
		{"every subscriber comes without his name", "users:all", spec.Permission{Scope: "users:read", Objects: all, Fields: pii},
			"users:read{all}", "fields users:read pii -> "},
		{"the two rights do not make the names of all", "users:read users:all", spec.Permission{Scope: "users:read", Objects: all, Fields: pii},
			"users:read{subject pii}", "objects users:read all -> subject"},
		{"events come without personal data", "events", spec.Permission{Scope: "events.payments:read", Objects: all, Fields: pii},
			"events.payments:read{all}", "fields events.payments:read pii -> "},
		{"v2 had no events of promo codes", "events", spec.Permission{Scope: "events.promo:read", Objects: all}, "", "scope events.promo:read"},
		{"the right users:write is not the scope", "users:write", spec.Permission{Scope: "users:write"}, "", "scope users:write"},
		{"a right to read links nobody had", "bot users:read users:all", spec.Permission{Scope: "users.link:read"}, "", "scope users.link:read"},
		{"days by the default budget", "users:grant", spec.Permission{Scope: "users:grant", Objects: all, Limits: map[string]int64{"days_per_day": 300}},
			"users:grant{all} bytes_per_day=0 days_per_day=30 switches_per_day=0", "limit users:grant days_per_day 300 -> 30"},
		{"changes by the default budget", "inbounds:write", spec.Permission{Scope: "inbounds:write", Limits: map[string]int64{"changes_per_day": 10}},
			"inbounds:write changes_per_day=0", "limit inbounds:write changes_per_day 10 -> 0"},
		{"reading inbounds changes none", "inbounds:read", spec.Permission{Scope: "inbounds:write"}, "", "scope inbounds:write"},
		{"storage and pages are no scopes", "kv ui", spec.Permission{Scope: "storage:series"}, "", "scope storage:series"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Carry(required(tc.asks), strings.Fields(tc.v2), everything(), spec.TierOfficial)
			if given := strings.Join(lines(got.Granted), ", "); given != tc.want {
				t.Errorf("given %q, want %q", given, tc.want)
			}
			if !slices.Equal(got.Missing, []string{tc.asks.Scope}) {
				t.Errorf("missing %q, want the scope: it is not given as asked", got.Missing)
			}
			if !slices.Equal(told(got.Withheld), []string{tc.withheld}) {
				t.Errorf("withheld %q, want %q", told(got.Withheld), tc.withheld)
			}
		})
	}
}

// What the ceiling keeps from the bot stays kept, though the rights of v2 open it: a catalogue whose
// manifest asks for more gets no more.
func TestCarryHoldsToTheCeiling(t *testing.T) {
	asks := append(slices.Clone(botRights), `"scope": "alerts:send", "optional": true`, `"scope": "events.payments:read", "objects": "all"`,
		`"scope": "users:write", "objects": "all", "optional": true`)
	got := Carry(NeedsOf(botAsking(t, asks...)), contract(t).Telegram.V2.Grant, spec.OfficialBotCeiling, spec.TierOfficial)
	if len(got.Granted) != len(botRights) {
		t.Errorf("given %q", lines(got.Granted))
	}
	if want := []string{"events.payments:read"}; !slices.Equal(got.Missing, want) {
		t.Errorf("missing %q, want %q", got.Missing, want)
	}
	if want := []string{"scope alerts:send", "scope events.payments:read", "scope users:write"}; !slices.Equal(told(got.Withheld), want) {
		t.Errorf("withheld %q, want %q", told(got.Withheld), want)
	}
	if got := Carry(required(spec.Permission{Scope: "service:read"}), []string{"bot"}, nil, spec.TierOfficial); len(got.Granted) > 0 {
		t.Errorf("without a ceiling: given %q", lines(got.Granted))
	}
}

// A ceiling that allows a scope one way or the other allows either under a right that opens both, and
// not the two at once.
func TestCarryTakesEitherWayOfTheCeiling(t *testing.T) {
	ceiling := []spec.Permission{{Scope: "users:read", Objects: spec.SelectorSubject, Fields: personal}, {Scope: "users:read", Objects: spec.SelectorContacts}}
	for want, asks := range map[string]spec.Permission{
		"users:read{subject}":  {Scope: "users:read", Objects: spec.SelectorSubject},
		"users:read{contacts}": {Scope: "users:read", Objects: spec.SelectorContacts},
	} {
		if got := Carry(required(asks), []string{"users:all"}, ceiling, spec.TierOfficial); !slices.Equal(lines(got.Granted), []string{want}) || len(got.Missing) > 0 {
			t.Errorf("given %q, missing %q; want %s", lines(got.Granted), got.Missing, want)
		}
	}
	got := Carry(required(spec.Permission{Scope: "users:read", Objects: spec.SelectorContacts, Fields: personal}), []string{"users:read", "users:all"}, ceiling, spec.TierOfficial)
	if want := []string{"users:read{contacts}"}; !slices.Equal(lines(got.Granted), want) || len(got.Missing) == 0 {
		t.Errorf("given %q, missing %q; want %q without the names", lines(got.Granted), got.Missing, want)
	}
}

// Only a scope the addon does not work without holds it back; one it may go without is withheld and no
// more.
func TestCarryMissesTheRequiredAlone(t *testing.T) {
	checked := botAsking(t, `"scope": "bot:holder"`, `"scope": "accounts:act"`, `"scope": "accounts:link", "optional": true`,
		`"scope": "users:read", "objects": "all", "optional": true`, `"scope": "bot:send", "objects": "contacts"`)
	got := Carry(NeedsOf(checked), []string{"bot", "users:read"}, everything(), spec.TierOfficial)
	if want := []string{"bot:holder{bot_contacts} messages_per_day=1000", "users:read{subject}"}; !slices.Equal(lines(got.Granted), want) {
		t.Errorf("given %q, want %q", lines(got.Granted), want)
	}
	if want := []string{"accounts:act"}; !slices.Equal(got.Missing, want) {
		t.Errorf("missing %q, want %q", got.Missing, want)
	}
	if want := []string{"scope accounts:act", "scope accounts:link", "objects users:read all -> subject"}; !slices.Equal(told(got.Withheld), want) {
		t.Errorf("withheld %q, want %q", told(got.Withheld), want)
	}
}

// What an addon could do in v2 and cannot in v3 is told for the audit, each once, in the order of the
// table: a scope it has no more, whom a scope is over, a class, a number it asks lower.
func TestCarryTellsWhatIsLost(t *testing.T) {
	needs := required(spec.Permission{Scope: "bot:holder", Limits: map[string]int64{"messages_per_day": 10}},
		spec.Permission{Scope: "service:read"}, spec.Permission{Scope: "users:read"}, spec.Permission{Scope: "accounts:act"})
	got := Carry(needs, []string{"users:all", "users:write", "users:read", "bot"}, everything(), spec.TierOfficial)
	want := []string{
		"limit bot:holder messages_per_day 1000 -> 10", "scope bot:notices", "scope catalog:read", "scope accounts:read", "scope alerts:send",
		"fields users:read pii -> ", "scope devices:read", "scope accounts:link", "objects users:read all -> subject",
	}
	if !slices.Equal(told(got.Narrowed), want) {
		t.Errorf("narrowed %q, want %q", told(got.Narrowed), want)
	}
	if len(got.Missing)+len(got.Withheld) > 0 {
		t.Errorf("missing %q, withheld %q", got.Missing, told(got.Withheld))
	}
}

// A right that is none of v2's gives nothing and is told; a right given twice counts once.
func TestCarryTellsUnknownRights(t *testing.T) {
	needs := NeedsOf(botAsking(t, botRights...))
	odd := []string{"admin", "users:read", "Bot", "users:read", "", "admin", "accounts:act", "bot ", "*"}
	got := Carry(needs, odd, everything(), spec.TierOfficial)
	if want := []string{"admin", "Bot", "", "accounts:act", "bot ", "*"}; !slices.Equal(got.Unknown, want) {
		t.Errorf("unknown %q, want %q", got.Unknown, want)
	}
	plain := Carry(needs, []string{"users:read"}, everything(), spec.TierOfficial)
	if !slices.Equal(lines(got.Granted), lines(plain.Granted)) || !slices.Equal(got.Missing, plain.Missing) {
		t.Errorf("given %q, without the unknown %q", lines(got.Granted), lines(plain.Granted))
	}
}

// The numbers are those of the tier: a budget the official bot goes without holds everyone else.
func TestCarryGivesTheNumbersOfTheTier(t *testing.T) {
	needs := required(spec.Permission{Scope: "accounts:link"})
	for tier, want := range map[spec.Tier]string{
		spec.TierOfficial: "accounts:link{subject}", spec.TierCommunity: "accounts:link{subject} transfers_per_day=0",
	} {
		if got := Carry(needs, []string{"users:write"}, everything(), tier); !slices.Equal(lines(got.Granted), []string{want}) || len(got.Missing) > 0 {
			t.Errorf("%s: given %q, missing %q", tier, lines(got.Granted), got.Missing)
		}
	}
}

// Every set of the twelve rights, on the manifest of the bot and on one that asks for every scope at
// its widest: what is given is below the table, the ceiling and the manifest, and whatever the three
// have in common in full is given in full.
func TestNoSetOfRightsGivesMore(t *testing.T) {
	bot := NeedsOf(botAsking(t, botRights...))
	var greedy []Need
	for _, name := range spec.ScopeNames {
		greedy = append(greedy, required(askingAll(spec.Scopes[name])[0])...)
	}
	names := make([]string, 0, len(rights))
	var open []spec.Permission // all the scopes of the table at their widest: no other can be given
	for _, r := range rights {
		names = append(names, r.name)
		for _, p := range r.opens {
			open = append(open, askingAll(spec.Scopes[p.Scope])...)
		}
	}
	if len(names) != 12 {
		t.Fatalf("%d rights of v2", len(names))
	}
	for _, run := range []struct {
		name    string
		asks    []Need
		ceiling []spec.Permission
	}{
		{"the bot", bot, spec.OfficialBotCeiling},
		{"every scope, the ceiling of the bot", greedy, spec.OfficialBotCeiling},
		{"every scope, a ceiling that holds nothing back", greedy, open},
	} {
		t.Run(run.name, func(t *testing.T) {
			o := newOracle(run.asks, run.ceiling, spec.TierOfficial)
			given := map[string]int{}
			for set := range 1 << len(names) {
				var v2 []string
				for i, name := range names {
					if set>>i&1 == 1 {
						v2 = append(v2, name)
					}
				}
				got := Carry(run.asks, v2, run.ceiling, spec.TierOfficial)
				o.check(t, v2, got)
				for _, p := range got.Granted {
					given[p.Scope]++
				}
				if t.Failed() {
					return
				}
			}
			if len(given) < 10 {
				t.Errorf("only %d scopes were ever given: the run proves nothing", len(given))
			}
		})
	}
}

// Each selector a scope may be asked with, on each right alone and on every two of them.
func TestNoSelectorGivesMore(t *testing.T) {
	var sets [][]string
	for i, a := range rights {
		sets = append(sets, []string{a.name})
		for _, b := range rights[i+1:] {
			sets = append(sets, []string{a.name, b.name})
		}
	}
	for _, name := range spec.ScopeNames {
		s := spec.Scopes[name]
		for _, objects := range s.Objects {
			if objects == spec.SelectorSegment || objects == spec.SelectorRefs {
				continue // the admin sets the one, and v2 had nothing of the other
			}
			for _, fields := range [][]spec.FieldClass{nil, s.OptionalFields} {
				asks, ceiling := required(spec.Permission{Scope: name, Objects: objects, Fields: fields}), askingAll(s)
				o := newOracle(asks, ceiling, spec.TierOfficial)
				for _, v2 := range sets {
					o.check(t, v2, Carry(asks, v2, ceiling, spec.TierOfficial))
				}
			}
		}
	}
}

// oracle tells what may be given and what has to be, apart from the code of Carry: it compares every
// permission asked with every one of the table and of the ceiling.
type oracle struct {
	asks    []spec.Permission
	table   map[string][]spec.Permission
	ceiling []spec.Permission
}

func newOracle(asks []Need, ceiling []spec.Permission, tier spec.Tier) oracle {
	o := oracle{table: map[string][]spec.Permission{}}
	for _, n := range asks {
		o.asks = append(o.asks, spec.Settled(n.Permission, tier))
	}
	for _, p := range ceiling {
		o.ceiling = append(o.ceiling, spec.Settled(p, tier))
	}
	for _, r := range rights {
		for _, p := range r.opens {
			o.table[r.name] = append(o.table[r.name], spec.Settled(p, tier))
		}
	}
	return o
}

func (o oracle) check(t *testing.T, v2 []string, got Carried) {
	t.Helper()
	var opened []spec.Permission
	for _, name := range v2 {
		opened = append(opened, o.table[name]...)
	}
	var missing []string
	for _, ask := range o.asks {
		i := slices.IndexFunc(got.Granted, func(p spec.Permission) bool { return p.Scope == ask.Scope })
		whole := underAny(ask, opened) && underAny(ask, o.ceiling)
		if !whole {
			missing = append(missing, ask.Scope)
		}
		switch {
		case i < 0 && whole:
			t.Errorf("%q: %s is open in full, nothing is given", v2, written(ask))
		case i >= 0 && whole && !under(ask, got.Granted[i]):
			t.Errorf("%q: %s is open in full, given %s", v2, written(ask), written(got.Granted[i]))
		case i >= 0 && !under(got.Granted[i], ask):
			t.Errorf("%q: %s asked, given %s", v2, written(ask), written(got.Granted[i]))
		}
	}
	for i, p := range got.Granted {
		if !underAny(p, opened) {
			t.Errorf("%q: %s is above the table", v2, written(p))
		}
		if !underAny(p, o.ceiling) {
			t.Errorf("%q: %s is above the ceiling", v2, written(p))
		}
		if slices.ContainsFunc(got.Granted[:i], func(q spec.Permission) bool { return q.Scope == p.Scope }) ||
			!slices.ContainsFunc(o.asks, func(ask spec.Permission) bool { return ask.Scope == p.Scope }) {
			t.Errorf("%q: %s is given twice or unasked", v2, written(p))
		}
		if len(p.Lists)+len(p.Ranges) > 0 {
			t.Errorf("%q: %s picks for the admin", v2, p.Scope)
		}
	}
	if !slices.Equal(got.Missing, missing) {
		t.Errorf("%q: missing %q, want %q", v2, got.Missing, missing)
	}
	if (len(got.Withheld) > 0) != (len(missing) > 0) || len(got.Unknown) > 0 {
		t.Errorf("%q: withheld %q with %q missing, unknown %q", v2, told(got.Withheld), missing, got.Unknown)
	}
	kept := !slices.ContainsFunc(opened, func(p spec.Permission) bool { return !underAny(p, got.Granted) })
	if kept != (len(got.Narrowed) == 0) {
		t.Errorf("%q: all of it goes over: %t; narrowed %q", v2, kept, told(got.Narrowed))
	}
}

func underAny(p spec.Permission, of []spec.Permission) bool {
	return slices.ContainsFunc(of, func(q spec.Permission) bool { return under(p, q) })
}

// under says whether p is q or narrower, both with their selector and numbers written out.
func under(p, q spec.Permission) bool {
	if p.Scope != q.Scope || p.Objects != q.Objects && q.Objects != spec.SelectorAll {
		return false
	}
	for _, f := range p.Fields {
		if !slices.Contains(q.Fields, f) {
			return false
		}
	}
	for name, n := range p.Limits {
		if most, ok := q.Limits[name]; !ok || n > most {
			return false
		}
	}
	return true
}
