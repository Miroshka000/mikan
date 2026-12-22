package v3settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/settings"
)

// everyField is a form of every type and format, a picker of each object of the panel among them.
const everyField = `"n": {"type": "integer", "minimum": 1, "maximum": 9, "title": {"en": "N"}}, "x": {"type": "number", "title": {"en": "X"}},
	"on": {"type": "boolean", "title": {"en": "On"}}, "s": {"type": "string", "minLength": 2, "maxLength": 4, "title": {"en": "S"}},
	"code": {"type": "string", "pattern": "^[a-z]+$", "title": {"en": "Code"}}, "mode": {"enum": ["a", 2], "title": {"en": "Mode"}},
	"mail": {"type": "string", "format": "email", "title": {"en": "Mail"}}, "site": {"type": "string", "format": "url", "title": {"en": "Site"}},
	"host": {"type": "string", "format": "host", "title": {"en": "Host"}},
	"api": {"type": "string", "format": "url", "x-mikan-egress": true, "x-mikan-egress-ports": [443, 8443], "title": {"en": "API"}},
	"smtp": {"type": "string", "format": "host", "x-mikan-egress": true, "x-mikan-egress-ports": [465], "title": {"en": "SMTP"}},
	"links": {"type": "array", "minItems": 1, "maxItems": 3, "items": {"type": "string", "format": "host"}, "x-mikan-links": true, "title": {"en": "Links"}},
	"box": {"type": "object", "properties": {"in": {"type": "string", "title": {"en": "In"}}}, "required": ["in"], "title": {"en": "Box"}},
	"tariff": {"type": "integer", "x-mikan-ref": "tariff", "title": {"en": "Tariff"}},
	"servers": {"type": "array", "items": {"type": "integer"}, "x-mikan-ref": "node", "title": {"en": "Servers"}},
	"folder": {"type": "string", "x-mikan-ref": "folder", "title": {"en": "Folder"}},
	"segment": {"type": "string", "x-mikan-ref": "segment", "title": {"en": "Segment"}},
	"chat": {"type": "integer", "x-mikan-ref": "chat", "title": {"en": "Chat"}}`

// newFormWorld is newWorld with everyField, tariff 3, folder 5 and node 2 of the panel.
func newFormWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t, everyField)
	w.exec(`INSERT INTO tariffs (id, name, duration_days, created_at) VALUES (3, 'Month', 30, 1)`)
	w.exec(`INSERT INTO user_folders (id, name, created_at) VALUES (5, 'Work', 1)`)
	w.exec(`INSERT INTO nodes (id, name, created_at, updated_at) VALUES (2, 'Paris', 1, 1)`)
	return w
}

// Every type and format of the form is held to it, and so is what only the panel knows: an object
// there is not, a host no one may open, a text it cannot keep. The problems say where, all of them at
// once, and the addon has not heard of the values.
func TestValuesTheFormDoesNotTake(t *testing.T) {
	w := newFormWorld(t)
	for values, want := range map[string][]Problem{
		`{"n": "1"}`: {{Path: "n", Code: "type"}}, `{"n": 1.5}`: {{Path: "n", Code: "type"}}, `{"n": 0}`: {{Path: "n", Code: "too_small"}},
		`{"n": 10}`: {{Path: "n", Code: "too_big"}}, `{"n": null}`: {{Path: "n", Code: "type"}}, `{"x": true}`: {{Path: "x", Code: "type"}},
		`{"on": 1}`: {{Path: "on", Code: "type"}}, `{"s": "a"}`: {{Path: "s", Code: "too_short"}}, `{"s": "abcde"}`: {{Path: "s", Code: "too_long"}},
		`{"code": "A1"}`: {{Path: "code", Code: "pattern"}}, `{"mode": "b"}`: {{Path: "mode", Code: "enum"}}, `{"mail": "Anna <a@acme.dev>"}`: {{Path: "mail", Code: "email"}},
		`{"site": "ftp://acme.dev"}`: {{Path: "site", Code: "url"}}, `{"host": "https://acme.dev"}`: {{Path: "host", Code: "host"}},
		`{"api": "http://api.acme.dev"}`: {{Path: "api", Code: "https"}}, `{"api": "https://api.acme.dev:444"}`: {{Path: "api", Code: "port"}},
		`{"api": "https://203.0.113.7/"}`: {{Path: "api", Code: "host"}}, `{"links": []}`: {{Path: "links", Code: "too_few"}},
		`{"links": ["a.dev", "b.dev", "c.dev", "d.dev"]}`: {{Path: "links", Code: "too_many"}}, `{"links": ["a.dev", "b"]}`: {{Path: "links[1]", Code: "host"}},
		`{"box": {}}`: {{Path: "box.in", Code: "required"}}, `{"box": {"in": "a", "out": 1}}`: {{Path: "box.out", Code: "unknown"}},
		`{"none": 1, "a/b~c": 2}`: {{Path: "a/b~c", Code: "unknown"}, {Path: "none", Code: "unknown"}},
		`{"segment": "7"}`:        {{Path: "segment", Code: "unavailable"}}, `{"chat": -100}`: {{Path: "chat", Code: "unavailable"}},

		`{"tariff": 4}`: {{Path: "tariff", Code: ProblemNotFound}}, `{"servers": [2, 3, 2, 4]}`: {{Path: "servers[1]", Code: ProblemNotFound}, {Path: "servers[3]", Code: ProblemNotFound}},
		`{"folder": "six"}`: {{Path: "folder", Code: ProblemNotFound}}, `{"folder": "05"}`: {{Path: "folder", Code: ProblemNotFound}},
		`{"tariff": 99999999999999999999}`:           {{Path: "tariff", Code: ProblemNotFound}},
		`{"smtp": "mail.local"}`:                     {{Path: "smtp", Code: ProblemNotPublic, Host: "mail.local"}},
		`{"links": ["a.dev", "Router.LAN."]}`:        {{Path: "links", Code: ProblemNotPublic, Host: "router.lan"}},
		`{"api": "https://API.telegram.org/bot"}`:    {{Path: "api", Code: ProblemTelegram, Host: "api.telegram.org"}},
		`{"s": "a\u0000b", "box": {"in": "\u0000"}}`: {{Path: "box.in", Code: ProblemCharacters}, {Path: "s", Code: ProblemCharacters}},
		`{"n": 0, "tariff": 4, "smtp": "x.localhost"}`: {{Path: "n", Code: "too_small"}, {Path: "smtp", Code: ProblemNotPublic, Host: "x.localhost"},
			{Path: "tariff", Code: ProblemNotFound}},
	} {
		var refused *ProblemsError
		if _, err := w.save(values, true, "mail.local", "x.localhost", "router.lan", "api.telegram.org"); !errors.As(err, &refused) || !reflect.DeepEqual(refused.Problems, want) {
			t.Errorf("%s: %v, want %+v", values, err, want)
		}
	}
	if len(w.addon.offered) != 0 || w.read().Saved.Rev != 0 {
		t.Errorf("the addon was offered %q, saved rev %d", w.addon.offered, w.read().Saved.Rev)
	}
	many := `{"servers": [` + strings.TrimSuffix(strings.Repeat("7,", 500), ",") + `]}`
	var refused *ProblemsError
	if _, err := w.save(many, false); !errors.As(err, &refused) || len(refused.Problems) != spec.InboxProblemsMax {
		t.Errorf("500 objects there are not: %v", err)
	}
}

// What fits goes to the addon and into the database as the admin wrote it, but for a whole number
// written as another, which an addon's integer would not read. A link to Telegram may be saved: the
// rules of the bot's messages say where it leads (§8.3).
func TestValuesTheFormTakes(t *testing.T) {
	w := newFormWorld(t)
	const values = `{"n": 7.0, "x": 1.50, "on": false, "s": "a\nb", "code": "abc", "mode": 2.0, "mail": "a@acme.dev", "site": "http://203.0.113.7:81/x",
		"host": "203.0.113.7.nip.io", "api": "https://API.acme.dev:8443/v1", "smtp": "mail.acme.dev", "links": ["T.me", "acme.dev"], "box": {"in": ""},
		"tariff": 3e0, "servers": [2, 2], "folder": "5"}`
	const kept = `{"api":"https://API.acme.dev:8443/v1","box":{"in":""},"code":"abc","folder":"5","host":"203.0.113.7.nip.io","links":["T.me","acme.dev"],` +
		`"mail":"a@acme.dev","mode":2,"n":7,"on":false,"s":"a\nb","servers":[2,2],"site":"http://203.0.113.7:81/x","smtp":"mail.acme.dev","tariff":3,"x":1.50}`
	w.mustSave(values, "api.acme.dev", "mail.acme.dev", "t.me", "acme.dev")
	if len(w.addon.offered) != 1 || w.addon.offered[0] != kept {
		t.Errorf("offered\n%s\nwant\n%s", w.addon.offered, kept)
	}
	if got, err := w.settings.Running(t.Context(), iid); err != nil || text(t, got.Values) != kept {
		t.Errorf("the addon reads\n%s\nwant\n%s", text(t, got.Values), kept)
	}
}

// A value with a credential in it is saved nowhere and offered to nobody (§10.5): one of the shape of
// a key or a token whoever's it is, and one of the panel's own by its value, of those the admin chose
// too. The refusal says what it is and where, and an error of it never the value. It comes before
// what the form says, as a key fits a field of text and an address one of url.
func TestValuesWithCredentials(t *testing.T) {
	w := newWorld(t, `"text": {"type": "string", "title": {"en": "Text"}}, "site": {"type": "string", "format": "url", "title": {"en": "Site"}},
		"list": {"type": "array", "items": {"type": "string", "maxLength": 3}, "title": {"en": "List"}}`)
	const password, subPath, subToken = "correct-horse-battery-staple", "secret-path-of-subs", "a1b2c3d4e5f6g7h8i9j0k1l2"
	for key, value := range map[string]string{"tg_backup_password": password, settings.KeySubPath: subPath} {
		if err := settings.Set(t.Context(), settings.New(w.st.Q), key, value); err != nil {
			t.Fatal(err)
		}
	}
	w.exec(`INSERT INTO webhook_endpoints (name, url, secret, created_at, secret_at) VALUES ('w', 'https://acme.dev', 'whook-of-the-panel-0123456789', 1, 1)`)
	key := "mk_" + strings.Repeat("a1B2", 10)
	for name, c := range map[string]struct {
		values, secret string
		want           credscan.Finding
	}{
		"an API key":                    {`{"text": "key %s"}`, key, credscan.Finding{Kind: credscan.KindAPIKey, Path: "text"}},
		"a key where it does not fit":   {`{"list": ["a", "%s"]}`, key, credscan.Finding{Kind: credscan.KindAPIKey, Path: "list[1]"}},
		"a key in a field there is not": {`{"none": {"in": "%s"}}`, key, credscan.Finding{Kind: credscan.KindAPIKey, Path: "none.in"}},
		"a bot's token":                 {`{"text": "%s"}`, "123456789:" + strings.Repeat("A", 35), credscan.Finding{Kind: credscan.KindBotToken, Path: "text"}},
		"an address of a subscription": {`{"site": "https://vpn.acme.dev/%s/x"}`, subPath,
			credscan.Finding{Kind: credscan.KindSubscriptionLink, Path: "site"}},
		"the password of the backups": {`{"text": "%s"}`, password, credscan.Finding{Kind: credscan.KindBackupPassword, Path: "text"}},
		"the secret of a webhook": {`{"text": "%s"}`, "whook-of-the-panel-0123456789",
			credscan.Finding{Kind: credscan.KindWebhookSecret, Path: "text"}},
	} {
		var refused *CredentialError
		_, err := w.save(fmt.Sprintf(c.values, c.secret), true)
		if !errors.As(err, &refused) || refused.Found != c.want {
			t.Errorf("%s: %v, want %+v", name, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), c.secret) {
			t.Errorf("%s: the error repeats it: %v", name, err)
		}
	}
	if len(w.addon.offered) != 0 || w.read().Saved.Rev != 0 || w.count(`SELECT count(*) FROM audit_log`) != 0 {
		t.Errorf("the addon was offered %d times, or something is saved", len(w.addon.offered))
	}
	if saved := w.mustSave(fmt.Sprintf(`{"text": "%s"}`, subToken)); saved.Rev != 1 {
		t.Errorf("a word like a token that is nobody's: %+v", saved)
	}
}

// A number is written anew only when it is whole and written as if it were not, and small enough for
// a float64 to hold it exactly.
func TestWholeNumbers(t *testing.T) {
	for given, want := range map[string]string{
		`7.0`: `7`, `7e2`: `700`, `-0.0`: `0`, `70e-1`: `7`, `7.5`: `7.5`, `7`: `7`, `-7`: `-7`, `9007199254740993`: `9007199254740993`,
		`9007199254740993.0`: `9007199254740993.0`, `1e300`: `1e300`, `1e999`: `1e999`, `[1.0, {"a": 2.0}]`: `[1,{"a":2}]`, `"7.0"`: `"7.0"`, `null`: `null`,
	} {
		if got := text(t, wholeNumbers(object(t, `{"v": `+given+`}`))); got != `{"v":`+want+`}` {
			t.Errorf("%s: %s, want %s", given, got, want)
		}
	}
	if got := wholeNumbers(nil); got == nil {
		t.Error("no values are null")
	}
}

// A pointer into the values is a path as credscan writes one.
func TestPathOfAPointer(t *testing.T) {
	for pointer, want := range map[string]string{"": "", "/days": "days", "/hosts/2": "hosts[2]", "/box/list/0/in": "box.list[0].in", "/a~1b~0c": "a/b~c"} {
		if got := pathOf(pointer); got != want {
			t.Errorf("%q: %q, want %q", pointer, got, want)
		}
	}
}

// What is wrong with one field empties no other, however many the form has.
func TestFittingGoesFieldByField(t *testing.T) {
	form := &manifest.Settings{Type: "object", Properties: map[string]*manifest.Field{}}
	values := map[string]any{}
	for i := range 60 {
		name := fmt.Sprintf("f%d", i)
		form.Properties[name] = &manifest.Field{Type: "integer"}
		form.Properties["r"+name] = &manifest.Field{Type: "string"}
		form.Required = append(form.Required, "r"+name)
		values[name] = "not a number"
	}
	values["f59"], values["gone"] = json.Number("7"), "x"
	if got := fitting(form, values); !reflect.DeepEqual(got, map[string]any{"f59": json.Number("7")}) {
		t.Errorf("kept %v", got)
	}
	if got := fitting(nil, values); got == nil || len(got) != 0 {
		t.Errorf("no form keeps %v", got)
	}
}
