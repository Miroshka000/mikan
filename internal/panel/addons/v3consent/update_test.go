package v3consent

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
)

func written(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func texts(changes []ConsentChange) []string {
	out := make([]string, len(changes))
	for i, c := range changes {
		out[i] = c.Text
	}
	return out
}

// An update to a version that asks the same changes nothing: the window offers what the admin
// chose, and the grant comes out as it was.
func TestUpdateKeepsTheChoices(t *testing.T) {
	const choices = `{"denied": ["users:moderate"], "contacts_window_days": 7, "scopes": {
		"users:read": {"objects": "segment", "fields": [], "segment": {"tariffs": [1], "tags": ["vip"]}},
		"users:grant": {"limits": {"days_per_day": 5, "bytes_per_day": 0}},
		"users:create": {"lists": {"tariffs": [2]}},
		"catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": 100, "max": 500}}}}}}`
	was := installed(t, v3auth.SourceRegistry, wide(t), choices)
	in := update(t, v3auth.SourceRegistry, was, wide(t).with(t, `"version": "1.1.0"`))
	w := build(t, in)
	if d := w.Diff; d.Widens || d.BaseUnknown || len(d.Added)+len(d.Widened)+len(d.Removed)+len(d.Narrowed)+len(d.Withheld) != 0 {
		t.Errorf("diff %+v", d)
	}
	if w.InstalledVersion != "1.0.0" || w.Version != "1.1.0" {
		t.Errorf("version %s over %s", w.Version, w.InstalledVersion)
	}
	got, _ := approve(t, in)
	want := was.Grant
	for name, pair := range map[string][2]any{
		"permissions": {got.Permissions, want.Permissions}, "allowlists": {got.Allowlists, want.Allowlists}, "ranges": {got.Ranges, want.Ranges},
		"segments": {got.Segments, want.Segments}, "contacts": {got.ContactsWindowDays, want.ContactsWindowDays}, "denied": {got.DeniedOptional, want.DeniedOptional},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("%s: %+v, want %+v", name, pair[0], pair[1])
		}
	}
}

// What the admin narrowed stays his when the version asks more; what he gave in full follows what
// is asked, and the window tells both (§4.8).
func TestUpdateCarriesTheChoices(t *testing.T) {
	const reads, grants = `"scope": "users:read", "objects": "all", "fields": ["pii"]`, `"scope": "users:grant", "objects": "contacts", "limits": {"days_per_day": 300}`
	cases := []struct {
		name          string
		was, now      []string
		choices       string
		scope         string
		want          func(p addonauth.Permission, g v3auth.GrantRecord) bool
		widened, held []string
		narrowed      []string
	}{
		{name: "a lower number stays", was: []string{grants}, now: []string{strings.Replace(grants, "300", "500", 1)}, choices: `{"scopes": {"users:grant": {"limits": {"days_per_day": 100}}}}`,
			scope: "users:grant", want: func(p addonauth.Permission, _ v3auth.GrantRecord) bool { return p.Limits["days_per_day"] == 100 },
			held: []string{"Subscriptions: grant. Days a day: 300 → 500"}},
		{name: "a number given in full follows", was: []string{grants}, now: []string{strings.Replace(grants, "300", "500", 1)},
			scope: "users:grant", want: func(p addonauth.Permission, _ v3auth.GrantRecord) bool { return p.Limits["days_per_day"] == 500 },
			widened: []string{"Subscriptions: grant. Days a day: 300 → 500"}},
		{name: "a number above the new one falls", was: []string{grants}, now: []string{strings.Replace(grants, "300", "50", 1)}, choices: `{"scopes": {"users:grant": {"limits": {"days_per_day": 100}}}}`,
			scope: "users:grant", want: func(p addonauth.Permission, _ v3auth.GrantRecord) bool { return p.Limits["days_per_day"] == 50 },
			narrowed: []string{"Subscriptions: grant. Days a day: 100 → 50"}},
		{name: "a zero stays", was: []string{"users:moderate"}, now: []string{`"scope": "users:moderate", "limits": {"actions_per_day": 90}`}, choices: `{"scopes": {"users:moderate": {"limits": {"actions_per_day": 0}}}}`,
			scope: "users:moderate", want: func(p addonauth.Permission, _ v3auth.GrantRecord) bool { return p.Limits["actions_per_day"] == 0 },
			held: []string{"Subscriptions: moderate. Actions a day: 50 → 90"}},
		{name: "a field class dropped stays dropped", was: []string{reads}, now: []string{reads}, choices: `{"scopes": {"users:read": {"fields": []}}}`,
			scope: "users:read", want: func(p addonauth.Permission, _ v3auth.GrantRecord) bool { return len(p.Fields) == 0 }},
		{name: "a new field class is asked", was: []string{`"scope": "users:read"`}, now: []string{`"scope": "users:read", "fields": ["pii"]`},
			scope: "users:read", want: func(p addonauth.Permission, _ v3auth.GrantRecord) bool { return len(p.Fields) == 1 },
			widened: []string{"Subscriptions: read: personal data"}},
		{name: "a narrower selector stays", was: []string{reads}, now: []string{reads}, choices: `{"scopes": {"users:read": {"objects": "contacts"}}}`,
			scope: "users:read", want: func(p addonauth.Permission, _ v3auth.GrantRecord) bool { return p.Objects[0] == "contacts" }},
		{name: "a segment stays under all", was: []string{`"scope": "users:read", "objects": "segment"`}, now: []string{`"scope": "users:read", "objects": "all"`}, choices: `{"scopes": {"users:read": {"segment": {"tariffs": [1]}}}}`,
			scope: "users:read", want: func(p addonauth.Permission, g v3auth.GrantRecord) bool {
				return p.Objects[0] == "segment" && slices.Equal(g.Segments["users:read"].Tariffs, []int64{1})
			},
			held: []string{"Subscriptions: read: segment → all"}},
		{name: "a selector given in full follows", was: []string{`"scope": "users:read", "objects": "subject"`}, now: []string{`"scope": "users:read", "objects": "all"`},
			scope: "users:read", want: func(p addonauth.Permission, _ v3auth.GrantRecord) bool { return p.Objects[0] == "all" },
			widened: []string{"Subscriptions: read: interacting subscriber → all"}},
		// The manifests alone show a narrowing, all to contacts; the installation goes from own
		// subscriptions to those of contacts.
		{name: "a choice the version does not cover is told as a widening", was: []string{reads}, now: []string{`"scope": "users:read", "objects": "contacts", "fields": ["pii"]`}, choices: `{"scopes": {"users:read": {"objects": "own"}}}`,
			scope: "users:read", want: func(p addonauth.Permission, _ v3auth.GrantRecord) bool { return p.Objects[0] == "contacts" },
			widened: []string{"Subscriptions: read: created by the add-on → add-on's contacts"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := update(t, v3auth.SourceRegistry, installed(t, v3auth.SourceRegistry, asking(t, tc.was...), tc.choices), asking(t, tc.now...))
			d := build(t, in).Diff
			if g, _ := approve(t, in); !tc.want(g.Permissions[tc.scope], g) {
				t.Errorf("the grant %+v, segments %+v", g.Permissions[tc.scope], g.Segments)
			}
			if !slices.Equal(texts(d.Widened), tc.widened) || !slices.Equal(texts(d.Withheld), tc.held) || !slices.Equal(texts(d.Narrowed), tc.narrowed) || len(d.Added)+len(d.Removed) != 0 {
				t.Errorf("widened %q, withheld %q, narrowed %q, added %q, removed %q", texts(d.Widened), texts(d.Withheld), texts(d.Narrowed), texts(d.Added), texts(d.Removed))
			}
			if d.Widens != (len(tc.widened)+len(tc.held) > 0) {
				t.Errorf("widens %t", d.Widens)
			}
		})
	}
}

// The window of contacts goes as any other number of the admin's does.
func TestUpdateCarriesTheWindowOfContacts(t *testing.T) {
	asks := func(days string) doc {
		return asking(t, `"scope": "users:read", "objects": "contacts"`).with(t, `"contacts": {"window_days": `+days+`}`)
	}
	cases := []struct {
		name, was, choices, now string
		want                    int
	}{
		{"shortened, it stays", "90", `{"contacts_window_days": 60}`, "365", 60},
		{"given in full, it follows", "90", "", "365", 365},
		{"shortened, and the version asks less yet", "90", `{"contacts_window_days": 60}`, "30", 30},
	}
	for _, tc := range cases {
		in := update(t, v3auth.SourceRegistry, installed(t, v3auth.SourceRegistry, asks(tc.was), tc.choices), asks(tc.now))
		if g, _ := approve(t, in); g.ContactsWindowDays != tc.want {
			t.Errorf("%s: %d days, want %d", tc.name, g.ContactsWindowDays, tc.want)
		}
	}
}

// The manifest of a build that runs in the developer mode is read as one: the mode is not asked
// of it anew.
func TestUpdateInTheDeveloperMode(t *testing.T) {
	d := tool(v3auth.SourceLocal)
	d["permissions"] = []doc{{"scope": "users.link:read", "why": doc{"en": "To send links"}}}
	d["egress"] = []doc{{"host": "api.acme.dev"}}
	in := lookAt(t, v3auth.SourceLocal, d)
	in.DevUntil = time.Unix(1_800_000_000, 0)
	grant, _ := approve(t, in)
	in.Installed = &Installed{Version: in.Version.Version, Grant: grant, Manifest: in.Version.Body}
	if diff := build(t, in).Diff; diff.Widens || len(diff.Added)+len(diff.Widened) != 0 {
		t.Errorf("the same version again: %+v", diff)
	}
}

// A field inside an object is told with the one that holds it.
func TestUpdateNamesANestedSetting(t *testing.T) {
	form := func(ports string) doc {
		return asking(t, "catalog:read").with(t, `"settings": {"type": "object", "properties": {"mail": {"type": "object", "title": {"en": "Mail"}, "properties": {
			"imap": {"type": "string", "format": "host", "title": {"en": "IMAP server"}, "x-mikan-egress": true, "x-mikan-egress-ports": `+ports+`}}}}}`)
	}
	w := build(t, update(t, v3auth.SourceRegistry, installed(t, v3auth.SourceRegistry, form("[993]"), ""), form("[993, 8993]")))
	if raw := string(doc{"diff": w.Diff}.bytes(t)); !strings.Contains(raw, "Mail: IMAP server") {
		t.Errorf("the diff %s", raw)
	}
}

// The chats of the installation stay granted under the version it is updated to: with a public one
// among them, a version that begins to read personal data takes the password (K7, §8.9).
func TestUpdateBesideAPublicChat(t *testing.T) {
	asks := func(fields ...string) doc {
		d := tool(v3auth.SourceRegistry)
		d["permissions"] = []doc{{"scope": "bot:holder", "optional": true, "why": doc{"en": "Hold"}}, {"scope": "bot:chats", "optional": true, "why": doc{"en": "Post"}},
			{"scope": "users:read", "fields": append([]string{}, fields...), "why": doc{"en": "Count"}}}
		return d
	}
	// Beside bot:holder, without which bot:chats does nothing, the whole grant is critical anyway.
	for public, want := range map[bool]spec.Danger{false: spec.DangerSens, true: spec.DangerCrit} {
		was := installed(t, v3auth.SourceRegistry, asks(), "")
		was.PublicChats = public
		w := build(t, update(t, v3auth.SourceRegistry, was, asks("pii")))
		if danger := scopeOf(t, w, "bot:chats").Danger; danger != want.String() {
			t.Errorf("a public chat %t: %s, want %s", public, danger, want)
		}
	}
}

// A class of fields the admin gives says nothing of another one he does not.
func TestAMemberOfASetIsToldByItself(t *testing.T) {
	c := changes{GrantDiff: spec.GrantDiff{Widened: []spec.DiffEntry{{Axis: spec.DiffFields, Scope: "users:read", New: "pii"},
		{Axis: spec.DiffLimit, Scope: "users:grant", Item: "days_per_day", Old: "30", New: "60"}}}}
	if c.tells(spec.DiffEntry{Axis: spec.DiffFields, Scope: "users:read", New: "credential"}) {
		t.Error("pii tells of credential")
	}
	if !c.tells(spec.DiffEntry{Axis: spec.DiffLimit, Scope: "users:grant", Item: "days_per_day", Old: "30", New: "90"}) {
		t.Error("a number raised by a part of what is asked is not told")
	}
}

// A budget the grant leaves out allows nothing, and so it stays: the default of the contract would
// open it again without the admin (§4.6).
func TestUpdateLeavesAClosedBudgetClosed(t *testing.T) {
	d := asking(t, "users:moderate")
	was := installed(t, v3auth.SourceRegistry, d, "")
	delete(was.Grant.Permissions["users:moderate"].Limits, "actions_per_day")
	in := update(t, v3auth.SourceRegistry, was, d)
	w := build(t, in)
	if l := scopeOf(t, w, "users:moderate").Limits; len(l) != 1 || l[0].Value != 0 || l[0].Max != 50 || w.Diff.Widens {
		t.Errorf("limits %+v, widens %t", l, w.Diff.Widens)
	}
	w = build(t, choosing(t, in, `{"scopes": {"users:moderate": {"limits": {"actions_per_day": 50}}}}`))
	if got := texts(w.Diff.Widened); !slices.Equal(got, []string{"Subscriptions: moderate. Actions a day: 0 → 50"}) {
		t.Errorf("opened: widened %q", got)
	}
}

// A scope the admin did not give stays so while the addon works without it. A version that no
// longer does takes it, and the window tells that as a new right: to the manifests it is an old one.
func TestUpdateKeepsAScopeDenied(t *testing.T) {
	const optional = `"scope": "users:moderate", "optional": true`
	was := installed(t, v3auth.SourceRegistry, asking(t, "catalog:read", optional), `{"denied": ["users:moderate"]}`)
	in := update(t, v3auth.SourceRegistry, was, asking(t, "catalog:read", optional))
	w := build(t, in)
	if s := scopeOf(t, w, "users:moderate"); s.Given || w.Diff.Widens || w.RequiresReauth {
		t.Errorf("given %t, widens %t, requires_reauth %t", s.Given, w.Diff.Widens, w.RequiresReauth)
	}
	w = build(t, choosing(t, in, `{"denied": []}`))
	if s := scopeOf(t, w, "users:moderate"); !s.Given || !slices.Equal(texts(w.Diff.Added), []string{"Subscriptions: moderate"}) {
		t.Errorf("given back: given %t, added %q", s.Given, texts(w.Diff.Added))
	}
	w = build(t, update(t, v3auth.SourceRegistry, was, asking(t, "catalog:read", "users:moderate")))
	if s := scopeOf(t, w, "users:moderate"); !s.Given || !w.Diff.Widens || !w.RequiresReauth || !slices.Equal(texts(w.Diff.Added), []string{"Subscriptions: moderate"}) {
		t.Errorf("required now: given %t, widens %t, requires_reauth %t, added %q", s.Given, w.Diff.Widens, w.RequiresReauth, texts(w.Diff.Added))
	}
}

// A new optional scope of the version the admin does not give is told as one he withholds.
func TestUpdateTellsAScopeWithheld(t *testing.T) {
	in := update(t, v3auth.SourceRegistry, installed(t, v3auth.SourceRegistry, asking(t, "catalog:read"), ""),
		asking(t, "catalog:read", `"scope": "users:moderate", "optional": true`))
	if d := build(t, in).Diff; !slices.Equal(texts(d.Added), []string{"Subscriptions: moderate"}) || len(d.Withheld) != 0 {
		t.Errorf("offered: %+v", d)
	}
	if d := build(t, choosing(t, in, `{"denied": ["users:moderate"]}`)).Diff; len(d.Added) != 0 || !slices.Equal(texts(d.Withheld), []string{"Subscriptions: moderate"}) || !d.Widens {
		t.Errorf("denied: %+v", d)
	}
}

// Lists and prices have no asked form, so the admin's stay whatever the manifest says, less what
// the panel no longer has (§4.8).
func TestUpdateKeepsListsLessWhatIsGone(t *testing.T) {
	d := asking(t, `"scope": "users:create", "limits": {"users_per_day": 10}`)
	in := update(t, v3auth.SourceRegistry, installed(t, v3auth.SourceRegistry, d, `{"scopes": {"users:create": {"lists": {"tariffs": [1, 5]}}}}`), d)
	in.Tariffs = in.Tariffs[:2]
	w := build(t, in)
	g, _ := approve(t, in)
	if got := g.Allowlists["users:create"]["tariffs"]; !slices.Equal(got, []int64{1}) || !slices.Equal(texts(w.Diff.Narrowed), []string{"Subscriptions: create. Tariff 5"}) {
		t.Errorf("tariffs %v, narrowed %q", got, texts(w.Diff.Narrowed))
	}

	d = asking(t, `"scope": "catalog:write", "limits": {"changes_per_day": 10}`)
	was := installed(t, v3auth.SourceRegistry, d, `{"scopes": {"catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": 1, "max": 2}}}}}}`)
	was.Grant.Ranges["catalog:write"]["price_per_30d_bounds"]["USD"] = v3auth.PriceBounds{Min: 3, Max: 4}
	in = update(t, v3auth.SourceRegistry, was, d)
	w = build(t, in)
	g, _ = approve(t, in)
	if got := g.Ranges["catalog:write"]["price_per_30d_bounds"]; len(got) != 1 || got["RUB"] != (v3auth.PriceBounds{Min: 1, Max: 2}) ||
		!slices.Equal(texts(w.Diff.Narrowed), []string{"Catalog: write. Price per 30 days: USD 0.03–0.04"}) {
		t.Errorf("prices %v, narrowed %q", got, texts(w.Diff.Narrowed))
	}
}

// What waited for its phase is new once the panel opens it, though both manifests ask it (§3.4).
func TestUpdateTellsAnOpenedPhase(t *testing.T) {
	d := asking(t, "catalog:read", "users:moderate").with(t, `"egress": [{"host": "api.acme.dev"}],
		"secrets": {"token": {"title": {"en": "Token"}, "hosts": ["api.acme.dev"], "inject": {"query": "key"}}},
		"contributes": {"ui": {"bundle": "sha256:`+strings.Repeat("9a", 32)+`", "pages": [{"id": "stats", "title": {"en": "Stats"}}]}}`)
	was := installed(t, v3auth.SourceRegistry, d, "")
	delete(was.Grant.Permissions, "users:moderate")
	was.Grant.Inactive = []v3auth.Inactive{{Scope: "users:moderate", Reason: "phase"}, {Point: "ui.pages", Reason: "phase"}, {Point: "secrets.token", Reason: "phase"}}
	w := build(t, update(t, v3auth.SourceRegistry, was, d))
	if got := texts(w.Diff.Added); !slices.Equal(got, []string{"Subscriptions: moderate", "Secret token", "Admin pages"}) || !w.Diff.Widens {
		t.Errorf("added %q", got)
	}
}

// Every axis of §4.8 reads in both languages, and one that widens says the update takes the window.
func TestDiffTellsEveryAxis(t *testing.T) {
	base := asking(t, "catalog:read", `"scope": "users:read", "objects": "contacts"`).with(t, `
		"contacts": {"window_days": 30}, "egress": [{"host": "api.acme.dev"}],
		"secrets": {"token": {"title": {"en": "Partner token"}, "hosts": ["api.acme.dev"], "inject": {"query": "key"}}},
		"settings": {"type": "object", "properties": {"crm": {"type": "string", "format": "host", "x-mikan-egress": true, "title": {"ru": "Адрес CRM", "en": "CRM"}}, "site": {"type": "string", "format": "host", "title": {"en": "Site"}}}},
		"contributes": {"bot": {"links": ["acme.dev"]}}`)
	was := installed(t, v3auth.SourceRegistry, base, "")
	secret := func(text string) string {
		return `"secrets": {"token": {"title": {"en": "Partner token"}, ` + text + `}}`
	}
	settings := func(crm, site string) string {
		return `"settings": {"type": "object", "properties": {"crm": {"type": "string", "format": "host", "x-mikan-egress": true` + crm + `, "title": {"ru": "Адрес CRM", "en": "CRM"}}, "site": {"type": "string", "format": "host"` + site + `, "title": {"en": "Site"}}}}`
	}
	cases := []struct {
		name, members, list string
		ru, en              string
	}{
		{"contacts", `"contacts": {"window_days": 90}`, "widened", "Окно контактов, дней: 30 → 90", "Window of contacts, days: 30 → 90"},
		{"a host", `"egress": [{"host": "api.acme.dev"}, {"host": "cdn.acme.dev", "ports": [8443]}]`, "added", "Подключаться к cdn.acme.dev:8443", "Connect to cdn.acme.dev:8443"},
		{"a port of a settings field", settings(`, "x-mikan-egress-ports": [443, 8443]`, ""), "added", "Настройка «Адрес CRM»: порт 8443", "Setting “CRM”: port 8443"},
		{"links of a settings field", settings("", `, "x-mikan-links": true`), "added", "Ссылки на хосты из настроек в сообщениях бота|Настройка «Site»: ссылки в сообщениях бота", "Links to hosts from the settings in bot messages|Setting “Site”: links in bot messages"},
		{"a link host", `"contributes": {"bot": {"links": ["acme.dev", "acme.io"]}}`, "added", "Ссылки на acme.io в сообщениях бота", "Links to acme.io in bot messages"},
		{"a secret", `"secrets": {"token": {"title": {"en": "Partner token"}, "hosts": ["api.acme.dev"], "inject": {"query": "key"}}, "spare": {"title": {"en": "Spare"}}}`, "added", "Секрет spare", "Secret spare"},
		{"a secret's host", `"egress": [{"host": "api.acme.dev"}, {"host": "cdn.acme.dev"}], ` + secret(`"hosts": ["api.acme.dev", "cdn.acme.dev", {"setting": "crm"}], "inject": {"query": "key"}`), "widened", "Секрет token: хост cdn.acme.dev|Секрет token: хост из настройки crm", "Secret token: the host cdn.acme.dev|Secret token: the host of the setting crm"},
		{"a secret's place", secret(`"hosts": ["api.acme.dev"], "inject": {"query": "token"}`), "widened", "Секрет token: другое место в запросе", "Secret token: another place in the request"},
		{"a secret by value", secret(`"hosts": ["api.acme.dev"], "inject": {"query": "key"}, "delivery": "value"`), "widened", "Секрет token: аддон видит его значение", "Secret token: the add-on sees its value"},
		{"a contribution", `"contributes": {"bot": {"links": ["acme.dev"]}, "ui": {"bundle": "sha256:` + strings.Repeat("9a", 32) + `", "pages": [{"id": "stats", "title": {"en": "Stats"}}]}}`, "added", "Страницы админки (ui.bundle)|Страницы админки", "Admin pages (ui.bundle)|Admin pages"},
		{"the runtime", `"runtime": {"type": "container", "image": "ghcr.io/acme/other", "digest": "sha256:` + strings.Repeat("ab", 32) + `", "mem_mb": 256, "cpus": 0.5}`, "widened",
			"Образ: ghcr.io/acme/tool → ghcr.io/acme/other|Память, МиБ: 128 → 256|CPU: 0.25 → 0.5", "Image: ghcr.io/acme/tool → ghcr.io/acme/other|Memory, MiB: 128 → 256|CPU: 0.25 → 0.5"},
		{"no longer asked", `"permissions": [{"scope": "users:read", "objects": "contacts", "why": {"en": "It needs it"}}]`, "removed", "Каталог: чтение", "Catalog: read"},
		{"a field gone", `"settings": {"type": "object", "properties": {"site": {"type": "string", "title": {"en": "Site"}}}}`, "removed",
			"Подключаться к хостам из настроек|Настройка «Адрес CRM»: порт 443", "Connect to hosts from the settings|Setting “CRM”: port 443"},
	}
	for _, tc := range cases {
		for lang, want := range map[spec.Lang]string{spec.LangRu: tc.ru, spec.LangEn: tc.en} {
			w, err := Build(update(t, v3auth.SourceRegistry, was, base.with(t, tc.members)), lang)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			lists := map[string][]ConsentChange{"added": w.Diff.Added, "widened": w.Diff.Widened, "removed": w.Diff.Removed}
			if got := strings.Join(texts(lists[tc.list]), "|"); got != want || w.Diff.Widens != (tc.list != "removed") {
				t.Errorf("%s, %s: %q, want %q; widens %t", tc.name, lang, got, want, w.Diff.Widens)
			}
		}
	}
}

// Every axis of the diff has its words: one without them is an error, not an empty line.
func TestEveryAxisReads(t *testing.T) {
	entries := map[spec.DiffAxis]spec.DiffEntry{
		spec.DiffScope: {Scope: "users:read"}, spec.DiffObjects: {Scope: "users:read", Old: "own", New: "all"}, spec.DiffSegment: {Scope: "users:read"},
		spec.DiffFields: {Scope: "users:read", New: "pii"}, spec.DiffRefs: {Scope: "events.x:read", New: "acme/a"},
		spec.DiffLimit: {Scope: "users:grant", Item: "bytes_per_day", Old: "0", New: "1610612736"}, spec.DiffList: {Scope: "users:create", Item: "tariffs", New: "1"},
		spec.DiffRange: {Scope: "catalog:write", Item: "price_per_30d_bounds", Old: "RUB 1–2", New: "RUB 1–3"}, spec.DiffContacts: {Old: "1", New: "2"},
		spec.DiffEgress: {Item: "a.dev:443"}, spec.DiffSettings: {Item: spec.ExtensionEgress}, spec.DiffSettingsHosts: {Item: "crm:443"}, spec.DiffLinks: {Item: "a.dev"},
		spec.DiffSecret: {Item: "k"}, spec.DiffSecretHosts: {Item: "k", New: "a.dev"}, spec.DiffSecretInject: {Item: "k"}, spec.DiffSecretDelivery: {Item: "k", New: "ref"},
		spec.DiffContribution: {Item: "ui.pages"}, spec.DiffRuntime: {Item: "type", Old: "container", New: "external"}, spec.DiffPublisher: {Old: "SHA256:a", New: "SHA256:b"},
		spec.DiffPaymentAPI: {Item: "a.dev"}, spec.DiffPaymentCheckout: {Item: "a.dev"}, spec.DiffPaymentCapabilities: {Item: "telegram_buyer"},
	}
	want := map[spec.DiffAxis]string{
		spec.DiffLimit: "Подписки: начисление. Трафика в сутки: 0 Б → 1536 МиБ", spec.DiffList: "Подписки: создание. Тариф «Месяц»",
		spec.DiffRange: "Каталог: изменение. Цена за 30 дней: RUB 1–2 → RUB 1–3", spec.DiffPublisher: "Ключ издателя: SHA256:a → SHA256:b",
		spec.DiffPaymentCheckout: "Вести покупателя на a.dev", spec.DiffPaymentCapabilities: "Видит Telegram ID покупателя",
	}
	o, err := newOffer(lookAt(t, v3auth.SourceRegistry, tool(v3auth.SourceRegistry)))
	if err != nil {
		t.Fatal(err)
	}
	axes := diffAxes(t)
	if len(axes) != len(entries) {
		t.Errorf("addons/spec has %d axes, %d are here", len(axes), len(entries))
	}
	for _, axis := range axes {
		e, ok := entries[axis]
		if !ok {
			t.Errorf("no change of %s to read", axis)
			continue
		}
		e.Axis = axis
		for _, lang := range []spec.Lang{spec.LangRu, spec.LangEn} {
			text, err := o.changeText(e, lang)
			if err != nil || text == "" || strings.Contains(text, "%!") {
				t.Errorf("%s, %s: %q %v", axis, lang, text, err)
			}
			if w := want[axis]; lang == spec.LangRu && w != "" && text != w {
				t.Errorf("%s: %q, want %q", axis, text, w)
			}
		}
	}
	if _, err := o.changeText(spec.DiffEntry{Axis: "mood"}, spec.LangRu); err == nil {
		t.Error("an axis without words reads")
	}
}

// A payment adapter's new version that asks for a field or a secret hides the method from buyers
// until it is filled in, and the window says so before the admin approves (§8.14).
func TestUpdateOfAPaymentAdapterNamesWhatToFillIn(t *testing.T) {
	was := installed(t, v3auth.SourceCatalog, payment(t), "")
	was.Settings = map[string]any{"shop_id": "123"}
	next := payment(t).with(t, `
		"secrets": {"secret_key": {"title": {"en": "Secret key"}, "hosts": ["api.yookassa.ru"], "inject": {"basic": {"user": {"setting": "shop_id"}}}},
			"webhook_key": {"title": {"ru": "Ключ уведомлений", "en": "Webhook key"}}},
		"settings": {"type": "object", "properties": {"shop_id": {"type": "string", "title": {"en": "Shop ID"}}, "agent_id": {"type": "string", "title": {"ru": "ID \u202eагента", "en": "Agent ID"}},
			"note": {"type": "string", "title": {"en": "Note"}}}, "required": ["shop_id", "agent_id"]}`)
	in := update(t, v3auth.SourceCatalog, was, next)
	w, err := Build(in, spec.LangRu)
	if err != nil {
		t.Fatal(err)
	}
	want := []ConsentUnfilledItem{{Kind: "setting", Name: "agent_id", Title: "ID агента"}, {Kind: "secret", Name: "webhook_key", Title: "Ключ уведомлений"}}
	if w.Unfilled == nil || !slices.Equal(w.Unfilled.Items, want) || w.Unfilled.Note != "До заполнения способ оплаты скрыт от покупателей" {
		t.Errorf("unfilled %+v", w.Unfilled)
	}
	// A value that no longer fits is no empty field: the method stays where it is.
	was.Settings = map[string]any{"shop_id": 123.0, "agent_id": "7"}
	fits := next.with(t, `"settings": {"type": "object", "properties": {"shop_id": {"type": "string", "title": {"en": "Shop ID"}}, "agent_id": {"type": "integer", "title": {"en": "Agent ID"}}}, "required": ["shop_id", "agent_id"]}`)
	if w := build(t, update(t, v3auth.SourceCatalog, was, fits)); len(w.Unfilled.Items) != 1 || w.Unfilled.Items[0].Kind != "secret" {
		t.Errorf("a value of another type: %+v", w.Unfilled)
	}
	was.Settings = map[string]any{"shop_id": "123", "agent_id": "7"}
	if w := build(t, update(t, v3auth.SourceCatalog, was, next.with(t, `"secrets": {"secret_key": {"title": {"en": "Secret key"}, "hosts": ["api.yookassa.ru"], "inject": {"query": "key"}}}`))); w.Unfilled != nil {
		t.Errorf("nothing new to fill in: %+v", w.Unfilled)
	}
	was.Settings = nil
	if w := build(t, update(t, v3auth.SourceCatalog, was, payment(t))); w.Unfilled != nil {
		t.Errorf("an adapter nobody has set up asks nothing new: %+v", w.Unfilled)
	}
	other := asking(t, "catalog:read").with(t, `"settings": {"type": "object", "properties": {"a": {"type": "string", "title": {"en": "A"}}}, "required": ["a"]}`)
	if w := build(t, update(t, v3auth.SourceRegistry, installed(t, v3auth.SourceRegistry, asking(t, "catalog:read"), ""), other)); w.Unfilled != nil {
		t.Errorf("another addon: %+v", w.Unfilled)
	}
}

// This panel may no longer take the manifest the installation was approved with. Then nothing of
// what the admin gave counts as given in full, and the rest of the version counts as new.
func TestUpdateOverAManifestThePanelNoLongerTakes(t *testing.T) {
	d := asking(t, `"scope": "users:grant", "objects": "contacts", "limits": {"days_per_day": 30}`, `"scope": "users:read", "objects": "all", "fields": ["pii"]`).
		with(t, `"egress": [{"host": "api.acme.dev"}]`)
	was := installed(t, v3auth.SourceRegistry, d, `{"scopes": {"users:read": {"objects": "own", "fields": []}}}`)
	for name, body := range map[string][]byte{"unreadable": []byte("{"), "of a scope it refuses": asking(t, "users.link:read").bytes(t)} {
		was.Manifest, was.Grant.ManifestSHA256 = body, secure.SHA256Hex(string(body))
		next := asking(t, `"scope": "users:grant", "objects": "contacts", "limits": {"days_per_day": 300}`, `"scope": "users:read", "objects": "all", "fields": ["pii"]`).
			with(t, `"egress": [{"host": "api.acme.dev"}], "contacts": {"window_days": 90}`)
		in := update(t, v3auth.SourceRegistry, was, next)
		w := build(t, in)
		g, _ := approve(t, in)
		read := g.Permissions["users:read"]
		if g.Permissions["users:grant"].Limits["days_per_day"] != 30 || read.Objects[0] != "own" || len(read.Fields) != 0 {
			t.Errorf("%s: %+v", name, g.Permissions)
		}
		if g.ContactsWindowDays != 30 {
			t.Errorf("%s: %d days of contacts, he gave 30", name, g.ContactsWindowDays)
		}
		if !slices.Contains(texts(w.Diff.Widened), "Image: ghcr.io/acme/tool") {
			t.Errorf("%s: widened %q", name, texts(w.Diff.Widened))
		}
		if !slices.Contains(texts(w.Diff.Added), "Connect to api.acme.dev:443") || !w.Diff.Widens || !w.Diff.BaseUnknown || w.InstalledVersion != "1.0.0" {
			t.Errorf("%s: added %q, widens %t, version %q", name, texts(w.Diff.Added), w.Diff.Widens, w.InstalledVersion)
		}
	}
}

// The grant of another addon, or a manifest the grant was not approved with, is a mistake of the
// caller: held against it, a choice of the admin would pass for what he gave in full.
func TestUpdateIsOfTheGrantInForce(t *testing.T) {
	was := installed(t, v3auth.SourceRegistry, tool(v3auth.SourceRegistry), "")
	in := update(t, v3auth.SourceRegistry, was, tool(v3auth.SourceRegistry).with(t, `"ref": "acme/other"`))
	if _, err := Build(in, spec.LangEn); err == nil {
		t.Error("acme/other updates acme/tool")
	}
	was.Manifest = asking(t, "catalog:read").bytes(t)
	if _, err := Build(update(t, v3auth.SourceRegistry, was, tool(v3auth.SourceRegistry)), spec.LangEn); err == nil {
		t.Error("the grant goes with another manifest")
	}
}

// A choice carried from the build in force and the same one made anew approve one thing, so they
// have one hash.
func TestACarriedChoiceHasTheHashOfTheSameMade(t *testing.T) {
	const choices = `{"denied": ["users:moderate"], "contacts_window_days": 7, "scopes": {
		"users:read": {"objects": "segment", "fields": [], "segment": {"tariffs": [2, 1], "tags": ["vip"]}},
		"users:grant": {"limits": {"days_per_day": 5}}, "users:create": {"lists": {"tariffs": []}},
		"catalog:write": {"ranges": {"price_per_30d_bounds": {"XTR": {"min": 1, "max": 5}, "RUB": {"min": 100, "max": 500}}, "package_price_per_gib_bounds": {}}}}}`
	was := installed(t, v3auth.SourceRegistry, wide(t), choices)
	// The grant as the database gives it back.
	var stored v3auth.GrantRecord
	if err := json.Unmarshal([]byte(written(t, was.Grant)), &stored); err != nil {
		t.Fatal(err)
	}
	was.Grant = stored
	in := update(t, v3auth.SourceRegistry, was, wide(t))
	if carried, made := sumOf(t, in), sumOf(t, choosing(t, in, choices)); carried != made {
		t.Errorf("carried %s, made %s", carried, made)
	}
}

// Building a window changes neither the grant in force nor what it was built from.
func TestBuildLeavesTheGrantInForceAlone(t *testing.T) {
	was := installed(t, v3auth.SourceRegistry, wide(t), `{"scopes": {"users:create": {"lists": {"tariffs": [1, 2]}}, "users:read": {"objects": "segment", "segment": {"tags": ["b", "a"]}}}}`)
	before := written(t, was.Grant)
	in := choosing(t, update(t, v3auth.SourceRegistry, was, wide(t)), `{"denied": ["users:moderate"], "scopes": {
		"users:create": {"lists": {"tariffs": [5]}}, "users:grant": {"limits": {"days_per_day": 1}}, "users:read": {"segment": {"tags": ["c"]}}}}`)
	build(t, in)
	if after := written(t, was.Grant); after != before {
		t.Errorf("the grant became %s, it was %s", after, before)
	}
}
