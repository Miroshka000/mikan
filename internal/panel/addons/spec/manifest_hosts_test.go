package spec

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// §10.4: a host of egress is no name of Telegram for any tier, exact or by a mask, and a mask
// stands over a name that is somebody's.
func TestCheckManifestEgress(t *testing.T) {
	const refused = "manifest_invalid /egress/0/host"
	egress := func(host string) string { return `"egress": [{"host": "` + host + `"}]` }
	for _, way := range []string{"official", "community", "local external, dev"} {
		for _, suffix := range TelegramSuffixes {
			checkRules(t, way, []rule{
				{suffix, egress(suffix), refused},
				{"under " + suffix, egress("api." + suffix), refused},
				{"deep under " + suffix, egress("a.b." + suffix), refused},
				{"a mask over " + suffix, egress("*." + suffix), refused},
				{"a mask under " + suffix, egress("*.api." + suffix), refused},
				{"a name that ends as " + suffix, egress("not" + suffix), ""},
				{"a name with " + suffix + " inside", egress(suffix + ".acme.dev"), ""},
			})
		}
	}
	checkRules(t, "official", []rule{
		{"a mask", egress("*.acme.dev"), ""},
		{"a mask deeper", egress("*.cdn.acme.dev"), ""},
		{"a mask over a suffix of a registry", egress("*.co.uk"), refused},
		{"a mask over a suffix of a service", egress("*.github.io"), refused},
		{"a mask over a site of that service", egress("*.acme.github.io"), ""},
		{"a mask over a suffix by a wildcard", egress("*.acme.ck"), refused},
		{"the second rule", `"egress": [{"host": "api.acme.dev"}, {"host": "t.me"}]`, "manifest_invalid /egress/1/host"},
	})
	for _, port := range EgressClosedPorts {
		checkRules(t, "official", []rule{
			{fmt.Sprint("the port ", port), fmt.Sprintf(`"egress": [{"host": "mail.acme.dev", "ports": [443, %d]}]`, port), "manifest_invalid /egress/0/ports/1"},
			{fmt.Sprint("the port of a setting ", port), fmt.Sprintf(`"settings": {"type": "object", "properties": {"mail": {"type": "string", "format": "host",
				"x-mikan-egress": true, "x-mikan-egress-ports": [%d], "title": {"en": "Mail"}}}}`, port), "manifest_invalid /settings/properties/mail/x-mikan-egress-ports/0"},
		})
	}
	got, e := checkWith(t, installs["official"], `"egress": [{"host": "*.acme.dev"}, {"host": "smtp.acme.dev", "ports": [465, 8443]}]`)
	want := []EgressRule{{Host: "*.acme.dev", Ports: []int{443}}, {Host: "smtp.acme.dev", Ports: []int{465, 8443}}}
	if e != "" || fmt.Sprint(got.Grant.Egress) != fmt.Sprint(want) {
		t.Errorf("%q: egress %v, want %v", e, got.Grant.Egress, want)
	}
}

// secretOf is a manifest with egress to api.acme.dev, a settings field for a host and one secret.
func secretOf(members string) string {
	return `"egress": [{"host": "api.acme.dev"}],
		"settings": {"type": "object", "properties": {"crm": {"type": "string", "format": "host", "x-mikan-egress": true, "title": {"en": "CRM"}}}},
		"secrets": {"key": {"title": {"en": "Key"}` + members + `}}`
}

// §9.3: a secret goes to hosts of egress, says both where it goes and where it stands, and the
// place is one the panel does not fill itself.
func TestCheckManifestSecrets(t *testing.T) {
	const (
		host    = "manifest_invalid /secrets/key/hosts/0"
		noHosts = "manifest_invalid /secrets/key/hosts"
		noPlace = "manifest_invalid /secrets/key/inject"
		inQuery = `, "inject": {"query": "key"}`
	)
	to := func(hosts string) string { return secretOf(`, "hosts": [` + hosts + `]` + inQuery) }
	checkRules(t, "community", []rule{
		{"to a host of egress", to(`"api.acme.dev"`), ""},
		{"to the host of a setting", to(`{"setting": "crm"}`), ""},
		{"to a host outside of egress", to(`"other.acme.dev"`), host},
		{"to a host under one of egress", to(`"v1.api.acme.dev"`), host},
		{"to a host over one of egress", to(`"acme.dev"`), host},
		{"to the second host outside", to(`"api.acme.dev", "other.acme.dev"`), "manifest_invalid /secrets/key/hosts/1"},
		{"to Telegram", to(`"api.telegram.org"`), host},

		{"hosts without a place", secretOf(`, "hosts": ["api.acme.dev"]`), noPlace},
		{"a setting's host without a place", secretOf(`, "hosts": [{"setting": "crm"}], "delivery": "ref"`), noPlace},
		{"a place without hosts", secretOf(inQuery), noHosts},
		{"neither: only signatures are checked", secretOf(``), ""},
		{"by value with neither", secretOf(`, "delivery": "value"`), ""},
		{"by value with hosts alone", secretOf(`, "delivery": "value", "hosts": ["api.acme.dev"]`), ""},
		{"by value with a place alone", secretOf(`, "delivery": "value"` + inQuery), ""},
		{"by value to a host outside of egress", secretOf(`, "delivery": "value", "hosts": ["other.acme.dev"]`), host},
		{"the whole address without hosts", secretOf(`, "inject": {"url": true}`), noHosts},
		{"the whole address by value without hosts", secretOf(`, "delivery": "value", "inject": {"url": true}`), noHosts},
		{"the whole address with hosts", secretOf(`, "hosts": ["api.acme.dev"], "inject": {"url": true}`), ""},
	})
	checkRules(t, "official", []rule{
		{"under a mask", `"egress": [{"host": "*.acme.dev"}], "secrets": {"key": {"title": {"en": "Key"}, "hosts": ["api.acme.dev"]` + inQuery + `}}`, ""},
		{"two labels under a mask", `"egress": [{"host": "*.acme.dev"}], "secrets": {"key": {"title": {"en": "Key"}, "hosts": ["v1.api.acme.dev"]` + inQuery + `}}`, host},
		{"the base of a mask", `"egress": [{"host": "*.acme.dev"}], "secrets": {"key": {"title": {"en": "Key"}, "hosts": ["acme.dev"]` + inQuery + `}}`, host},
	})
	env := installs["community"].env()
	env.PanelHosts = []string{"203.0.113.7", "panel.example.com", "API.acme.dev."}
	if _, e := CheckManifest(manifestWith(t, installs["community"], to(`"api.acme.dev"`)), env); verdict(e) != host {
		t.Errorf("a secret to the panel's own name: %v", e)
	}
}

// §9.3 and egress.yaml: the headers that frame a request or speak to a proxy are the panel's in
// any case, and nothing in a format or a user name ends the header or hides in it.
func TestCheckManifestInject(t *testing.T) {
	inject := func(place string) string {
		return secretOf(`, "hosts": ["api.acme.dev"], "inject": ` + place)
	}
	for _, name := range append(slices.Clone(DeniedInjectHeaders), "accept-encoding", "range", "proxy-authorization", "proxy-", "proxy-x") {
		for _, spelled := range []string{name, strings.ToUpper(name), strings.ToUpper(name[:1]) + name[1:]} {
			checkRules(t, "community", []rule{{spelled, inject(`{"header": "` + spelled + `"}`), "manifest_invalid /secrets/key/inject/header"}})
		}
	}
	for _, hiddenText := range []string{`\n`, `\r\nX-Evil: 1`, `\t`, `\u0000`, `\u007f`, `\u0085`, `\u200b`, `\u202e`, `\u2028`} {
		checkRules(t, "community", []rule{
			{"a format with " + hiddenText, inject(`{"header": "Authorization", "format": "Bearer ` + hiddenText + `{}"}`), "manifest_invalid /secrets/key/inject/format"},
			{"a user with " + hiddenText, inject(`{"basic": {"user": "api` + hiddenText + `"}}`), "manifest_invalid /secrets/key/inject/basic/user"},
		})
	}
	checkRules(t, "community", []rule{
		{"a header of the author's", inject(`{"header": "X-Api-Key"}`), ""},
		{"a header that starts as a closed one", inject(`{"header": "Host-Key"}`), ""},
		{"a header with proxy inside", inject(`{"header": "X-Proxy-Key"}`), ""},
		{"a format", inject(`{"header": "Authorization", "format": "Token token=\"{}\", v=1"}`), ""},
		{"a user", inject(`{"basic": {"user": "api"}}`), ""},
		{"a user with a colon", inject(`{"basic": {"user": "api:key"}}`), "manifest_invalid /secrets/key/inject/basic/user"},
	})
}

// A payment adapter's only way out is api_hosts, and its secrets go there; a buyer may be led to
// a bot of a provider (§8.14).
func TestCheckManifestPaymentHosts(t *testing.T) {
	payment := func(api, checkout, secretHost string) string {
		return `"contributes": {"payment": {"currencies": ["RUB"], "capabilities": ["refund"], "api_hosts": ["` + api + `"], "checkout_hosts": ["` + checkout + `"]}},
			"secrets": {"key": {"title": {"en": "Key"}, "hosts": ["` + secretHost + `"], "inject": {"query": "key"}}}`
	}
	checkRules(t, "official", []rule{
		{"an adapter", payment("api.pay.dev", "pay.dev", "api.pay.dev"), ""},
		{"a checkout in a bot", payment("api.pay.dev", "t.me", "api.pay.dev"), ""},
		{"an API of Telegram", payment("api.telegram.org", "pay.dev", "api.pay.dev"), "manifest_invalid /contributes/payment/api_hosts/0"},
		{"a secret beside api_hosts", payment("api.pay.dev", "pay.dev", "pay.dev"), "manifest_invalid /secrets/key/hosts/0"},
	})
	got, _ := checkWith(t, installs["official"], payment("api.pay.dev", "t.me", "api.pay.dev"))
	if want := (PaymentAdapter{API: []string{"api.pay.dev"}, Checkout: []string{"t.me"}, Capabilities: []string{"refund"}}); fmt.Sprint(got.Grant.Payment) != fmt.Sprint(want) {
		t.Errorf("payment %+v, want %+v", got.Grant.Payment, want)
	}
	if got.Assessment.Danger != DangerCrit {
		t.Errorf("a payment adapter is %s", got.Assessment.Danger)
	}
}

// The grant keeps of a secret what consent compares by: a change of the place, a host or the
// delivery widens it.
func TestCheckManifestSecretsInTheGrant(t *testing.T) {
	got, e := checkWith(t, installs["community"], secretOf(`, "hosts": ["api.acme.dev", {"setting": "crm"}], "inject": {"header": "Authorization"}`))
	want := []Secret{{Name: "key", Hosts: []string{"api.acme.dev"}, HostSettings: []string{"crm"}, Inject: `{"header":"Authorization","format":"{}"}`, Delivery: DeliveryRef}}
	if e != "" || fmt.Sprintf("%+v", got.Grant.Secrets) != fmt.Sprintf("%+v", want) {
		t.Errorf("%q: %+v, want %+v", e, got.Grant.Secrets, want)
	}
	if got.Assessment.Danger != DangerSens {
		t.Errorf("a secret by reference with hosts is %s", got.Assessment.Danger)
	}
	got, e = checkWith(t, installs["community"], secretOf(`, "delivery": "value"`))
	if e != "" || got.Grant.Secrets[0].Delivery != DeliveryValue || got.Assessment.Danger != DangerCrit {
		t.Errorf("%q: a secret by value %+v is %s", e, got.Grant.Secrets, got.Assessment.Danger)
	}
}

// §3.3, §4.8: the grant knows where each field of the form opens the admin's hosts, so a version
// that opens more of a field the admin has filled in widens it.
func TestCheckManifestSettingsHosts(t *testing.T) {
	form := func(crm, site string) string {
		return `"settings": {"type": "object", "properties": {
			"crm": {"type": "string", "format": "host", "x-mikan-egress": true` + crm + `, "title": {"en": "CRM"}},
			"site": {"type": "string", "format": "url"` + site + `, "title": {"en": "Site"}},
			"mail": {"type": "object", "title": {"en": "Mail"}, "properties": {
				"in": {"type": "string", "format": "host", "x-mikan-egress": true, "x-mikan-egress-ports": [993, 465], "title": {"en": "In"}},
				"out": {"type": "string", "format": "host", "x-mikan-egress": true, "x-mikan-egress-ports": [465], "title": {"en": "Out"}}}},
			"sites": {"type": "array", "items": {"type": "string", "format": "url"}, "x-mikan-links": true, "title": {"en": "Sites"}},
			"tariff": {"type": "integer", "x-mikan-ref": "tariff", "title": {"en": "Tariff"}}}}`
	}
	old, e := checkWith(t, installs["community"], form("", ""))
	if e != "" || !slices.Equal(old.Grant.SettingsExtensions, []string{ExtensionEgress, ExtensionLinks}) ||
		fmt.Sprint(old.Grant.SettingsPorts, old.Grant.SettingsLinks) != "map[crm:[443] mail/properties/in:[465 993] mail/properties/out:[465]] [sites]" {
		t.Errorf("%q: extensions %v, ports %v, links %v", e, old.Grant.SettingsExtensions, old.Grant.SettingsPorts, old.Grant.SettingsLinks)
	}
	if want := "Connect to the hosts you set in the settings: ports 443, 465, 993"; !slices.Equal(EgressLines(old.Grant, LangEn), []string{want}) {
		t.Errorf("the consent says %q, want %q", EgressLines(old.Grant, LangEn), want)
	}
	for name, tc := range map[string]struct{ crm, site, opened string }{
		"a new port":                        {crm: `, "x-mikan-egress-ports": [443, 8443]`, opened: "crm:8443"},
		"egress to the host of a url field": {site: `, "x-mikan-egress": true`, opened: "site:443"},
		"links to the host of a url field":  {site: `, "x-mikan-links": true`, opened: "site:links"},
	} {
		next, e := checkWith(t, installs["community"], form(tc.crm, tc.site))
		want := []DiffEntry{{Axis: DiffSettingsHosts, Item: tc.opened}}
		if d := Diff(old.Grant, next.Grant, TierCommunity); e != "" || !slices.Equal(d.Added, want) || len(d.Widened) != 0 {
			t.Errorf("%s: %q %+v, want added %+v", name, e, d, want)
		}
		if d := Diff(next.Grant, old.Grant, TierCommunity); d.Widens() || !slices.Equal(d.Removed, want) {
			t.Errorf("%s taken back: %+v, want removed %+v", name, d, want)
		}
	}
}

// A field inside an object, or in the objects of an array, widens by itself (§4.8): a host the admin
// entered in it for another purpose does not open by what the fields beside it open already.
func TestDiffOfFieldsInsideTheForm(t *testing.T) {
	form := func(in, note string) string {
		field := func(name, marks string) string {
			return `"` + name + `": {"type": "string", "format": "host"` + marks + `, "title": {"en": "` + name + `"}}`
		}
		fields := `"properties": {` + strings.Join([]string{
			field("in", `, "x-mikan-egress": true, "x-mikan-egress-ports": [993`+in+`]`),
			field("out", `, "x-mikan-egress": true, "x-mikan-egress-ports": [465]`),
			field("site", `, "x-mikan-links": true`),
			field("note", note),
		}, ",") + `}`
		return `"settings": {"type": "object", "properties": {
			"mail": {"type": "object", ` + fields + `, "title": {"en": "Mail"}},
			"boxes": {"type": "array", "items": {"type": "object", ` + fields + `}, "title": {"en": "Boxes"}}}}`
	}
	old, e := checkWith(t, installs["community"], form("", ""))
	if e != "" {
		t.Fatal(e)
	}
	for name, tc := range map[string]struct{ in, note, opened string }{
		"egress on a port of the field beside it": {note: `, "x-mikan-egress": true, "x-mikan-egress-ports": [993]`, opened: "note:993"},
		"a port of the field beside it":           {in: ", 465", opened: "in:465"},
		"links as the field beside it has":        {note: `, "x-mikan-links": true`, opened: "note:links"},
	} {
		next, e := checkWith(t, installs["community"], form(tc.in, tc.note))
		want := []DiffEntry{{Axis: DiffSettingsHosts, Item: "boxes/items/properties/" + tc.opened}, {Axis: DiffSettingsHosts, Item: "mail/properties/" + tc.opened}}
		if d := Diff(old.Grant, next.Grant, TierCommunity); e != "" || !slices.Equal(d.Added, want) || len(d.Widened) != 0 {
			t.Errorf("%s: %q %+v, want added %+v", name, e, d, want)
		}
		if d := Diff(next.Grant, old.Grant, TierCommunity); d.Widens() || !slices.Equal(d.Removed, want) {
			t.Errorf("%s taken back: %+v, want removed %+v", name, d, want)
		}
	}
}

// The schema lets an object have items, which no value of the form ever fills in: what they are
// said to open hides nothing of the field items of that object.
func TestDiffTellsItemsFromAFieldOfThatName(t *testing.T) {
	form := func(ports string) string {
		host := func(ports string) string {
			return `{"type": "string", "format": "host", "x-mikan-egress": true, "x-mikan-egress-ports": [` + ports + `], "title": {"en": "Items"}}`
		}
		return `"settings": {"type": "object", "properties": {"shop": {"type": "object", "title": {"en": "Shop"},
			"properties": {"items": ` + host(ports) + `}, "items": ` + host("443, 465") + `}}}`
	}
	old, before := checkWith(t, installs["community"], form("443"))
	next, after := checkWith(t, installs["community"], form("443, 465"))
	want := []DiffEntry{{Axis: DiffSettingsHosts, Item: "shop/properties/items:465"}}
	if d := Diff(old.Grant, next.Grant, TierCommunity); before != "" || after != "" || !slices.Equal(d.Added, want) {
		t.Errorf("%q, %q: %+v, want added %+v", before, after, d, want)
	}
}

func TestPublicRegistry(t *testing.T) {
	for image, want := range map[string]bool{
		"acme/tool": true, "ghcr.io/acme/tool": true, "registry.example.com:5000/acme/tool": true, "203.0.113.9:5000/tool": true,
		"localhost/tool": false, "localhost:5000/tool": false, "app.localhost/tool": false, "registry:5000/tool": false,
		"10.0.0.5/tool": false, "192.168.1.2:5000/tool": false, "127.1/tool": false, "0x7f.1/tool": false, "169.254.169.254/tool": false,
	} {
		if got := PublicRegistry(image); got != want {
			t.Errorf("PublicRegistry(%s) = %t", image, got)
		}
	}
}
