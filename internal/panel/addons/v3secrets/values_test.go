package v3secrets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
	"mikan/internal/panel/store/db"
)

// form is a manifest with a secret of each use, whose hosts are api.acme.dev and the setting crm.
var form = &manifest.Manifest{
	Settings: &manifest.Settings{Properties: map[string]*manifest.Field{"crm": {Type: "string", Format: "host", Egress: true}}},
	Secrets: map[string]manifest.Secret{
		"header": used(manifest.Inject{Header: "X-Key"}), "bearer": used(manifest.Inject{Header: "Authorization", Format: "Bearer {}"}), "query": used(manifest.Inject{Query: "key"}), "path": used(manifest.Inject{Path: "/bot{}/"}),
		"form": used(manifest.Inject{Form: "key"}), "basic": used(manifest.Inject{Basic: &manifest.Basic{User: manifest.Value{Const: "u"}}}),
		"body": used(manifest.Inject{Body: "/key"}), "sigv4": used(manifest.Inject{SigV4: &manifest.SigV4{Service: "s3"}}),
		"hook":    used(manifest.Inject{URL: true}),
		"webhook": {},
		"socket":  {Delivery: manifest.DeliveryValue, Hosts: []manifest.Value{{Const: "api.acme.dev"}}, Inject: &manifest.Inject{Header: "X-Key"}},
	},
}

func used(in manifest.Inject) manifest.Secret {
	return manifest.Secret{Hosts: []manifest.Value{{Const: "api.acme.dev"}, {Setting: "crm"}}, Inject: &in}
}

// entered are changes that set name to value.
func entered(name, value string) Changes { return ChangesOf(map[string]*string{name: &value}) }

// longKey is a value of n characters that does not repeat itself.
func longKey(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "%d.", i)
	}
	return b.String()[:n]
}

// manyCookies is a header of n cookies, each a key of its own.
func manyCookies(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "c%d=a-long-key-%d; ", i, i)
	}
	return b.String()
}

// A value fits the place its secret goes to, or is refused by a code before anything is saved: its
// length, the characters of one line, and an address the secret may go to (§9.3).
func TestValuesFitTheirUse(t *testing.T) {
	values := map[string]any{"crm": "CRM.acme.dev"}
	for _, c := range []struct{ name, value, want string }{
		{"header", "a-long-key", ""},
		{"header", " \ta-long-key\r\n", ""},
		{"header", "  ", manifest.ProblemRequired},
		{"header", "1234567", manifest.ProblemTooShort},
		{"header", "ключключ", ""},
		{"header", "ключклю", manifest.ProblemTooShort},
		{"header", longKey(egress.SecretValueMaxBytes), ""},
		{"header", strings.Repeat("a", egress.SecretValueMaxBytes), ProblemGuessable},
		{"socket", strings.Repeat("ab", 40), ProblemGuessable},
		{"header", strings.Repeat("a", egress.SecretValueMaxBytes+1), manifest.ProblemTooLong},
		{"header", "a-long\nkey", ProblemControlCharacters},
		{"query", "a-long\x00key", ProblemControlCharacters},
		{"path", "a-long\nkey", ProblemControlCharacters},
		{"form", "a-long\nkey", ProblemControlCharacters},
		{"basic", "a-long\nkey", ProblemControlCharacters},
		{"body", "a-long\nkey", ""},
		{"sigv4", "a-long\nkey", ""},
		{"webhook", "a", ""},
		{"socket", "a", ""},
		{"socket", "a\nb", ProblemControlCharacters},
		{"hook", "https://api.acme.dev/hooks/1", ""},
		{"hook", "HTTPS://crm.ACME.dev:8443/hooks/1?a=z", ""},
		{"hook", "http://api.acme.dev/hooks/1", manifest.ProblemHTTPS},
		{"hook", "api.acme.dev/hooks/1", manifest.ProblemHTTPS},
		{"hook", "https://other.acme.dev/hooks/1", ProblemHostDenied},
		{"hook", "https://api.acme.dev@other.acme.dev/", manifest.ProblemURL},
		{"hook", "https://api.acme.dev/hooks/1#part", manifest.ProblemURL},
		{"hook", "https://192.0.2.1/hooks/1", manifest.ProblemURL},
		{"hook", "https://api.acme.dev" + strings.Repeat("/long-part", 33), manifest.ProblemURL},
		{"none", "a-long-key", manifest.ProblemUnknown},
		{"query", "40719385", ProblemGuessable},
		{"sigv4", "40719385", ProblemGuessable},
		{"header", "Bearer 40719385", ProblemGuessable},
		{"bearer", "40719385", ProblemGuessable},
		{"header", manyCookies(33), manifest.ProblemTooMany},
		{"hook", "https://api.acme.dev/send?pin=4071", ProblemGuessable},
		{"hook", "https://api.acme.dev/send?key=a-long-key-of-1&pin=4071", ""},
		{"socket", "40719385", ""},
		{"webhook", "4071", ""},
	} {
		got := entered(c.name, c.value).Problems([]*manifest.Manifest{form}, values)
		if c.want == "" && len(got) != 0 || c.want != "" && !slices.Equal(got, []Problem{{Name: c.name, Code: c.want}}) {
			t.Errorf("%s %.40q: %v, want %q", c.name, c.value, got, c.want)
		}
	}
	if got := entered("hook", "https://crm.acme.dev/1").Problems([]*manifest.Manifest{form}, nil); !slices.Equal(got, []Problem{{"hook", ProblemHostDenied}}) {
		t.Errorf("a host of a field without a value: %v", got)
	}
}

// A secret goes by the build in force when both declare it, and one of the update alone by the
// update (§9.3); what neither has is neither entered nor cleared.
func TestSecretsOfAnUpdate(t *testing.T) {
	update := &manifest.Manifest{Secrets: map[string]manifest.Secret{"webhook": used(manifest.Inject{Header: "X-Key"}), "fresh": used(manifest.Inject{Header: "X-Key"})}}
	short := "short"
	got := ChangesOf(map[string]*string{"webhook": &short, "fresh": &short, "header": nil, "gone": nil}).Problems([]*manifest.Manifest{form, update}, nil)
	if want := []Problem{{"fresh", manifest.ProblemTooShort}, {"gone", manifest.ProblemUnknown}}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// Of an addon that takes payments a key in the shape of someone's token is taken, and a live secret
// of the panel's is not; of any other neither is (§10.5).
func TestCredentialsAmongTheSecrets(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO settings (key, value) VALUES ('tg_backup_password', '"correct horse battery"')`)
	shaped, live := "123456789:AAabcdefghijklmnopqrstuvwxyz0123456", "correct horse battery"
	for _, c := range []struct {
		value    string
		payments bool
		found    bool
	}{{shaped, false, true}, {shaped, true, false}, {live, false, true}, {live, true, true}, {"a-long-key", false, false}} {
		found, err := entered("api_key", c.value).Credential(t.Context(), w.st.Q, c.payments)
		if err != nil || (found != nil) != c.found || found != nil && found.Path != "api_key" {
			t.Errorf("%.12s…, payments %t: %+v, %v", c.value, c.payments, found, err)
		}
	}
}

// Changes are saved in one transaction, null clears a secret, and those untouched stay. The names
// told to the addon are of the secrets that have a value to use once they are.
func TestSaveOfChanges(t *testing.T) {
	w := newWorld(t)
	s := w.service("0a")
	w.mustPut(s, "subs", map[string]string{"kept": "1", "cleared": "2", "changed": "3"})
	w.mustPut(w.service("0b"), "subs", map[string]string{"foreign": "4"})
	value := "new"
	c := ChangesOf(map[string]*string{"changed": &value, "fresh": &value, "cleared": nil})
	declared := map[string]manifest.Secret{"changed": {}, "cleared": {}, "foreign": {}, "fresh": {}, "kept": {}, "unset": {}}
	if set, err := s.SetWith(t.Context(), "subs", declared, c); err != nil || !slices.Equal(set, []string{"changed", "fresh", "kept"}) {
		t.Errorf("set once saved: %q, %v", set, err)
	}
	if err := w.st.Tx(t.Context(), func(q *db.Queries) error { return s.Save(t.Context(), q, "subs", c, nil, 1) }); err != nil {
		t.Fatal(err)
	}
	got, err := s.Values(t.Context(), "subs", []string{"changed", "fresh", "kept"}, nil)
	if err != nil || !slices.Equal(got, []string{"new", "new", "1"}) {
		t.Errorf("saved %q, %v", got, err)
	}
	w.wantState(s, "subs", "cleared", StateUnset)

	none := w.service("")
	if err := none.CanSave(c); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a value without the key: %v", err)
	}
	if err := none.CanSave(ChangesOf(map[string]*string{"kept": nil})); err != nil {
		t.Errorf("a clear without the key: %v", err)
	}
}

// A draft is for the requests by reference of its installation that name its item, until it is
// withdrawn: what gives a value away never sees it (§12.5).
func TestDraftIsForItsItemAlone(t *testing.T) {
	w := newWorld(t)
	s := w.service("0a")
	w.mustPut(s, "subs", map[string]string{"api_key": "saved", "other": "saved other", "cleared": "x"})
	w.mustPut(s, "shop", map[string]string{"api_key": "the shop's"})
	value := "entered"
	settings := map[string]any{"user": "u"}
	withdraw := s.Offer("subs", "item_1", settings, nil, ChangesOf(map[string]*string{"api_key": &value, "cleared": nil}))

	reads := func(what, iid, item string, want []string, draft bool) {
		t.Helper()
		got, err := s.ByReference(t.Context(), iid, item, []string{"other", "api_key"}[2-len(want):], nil)
		if err != nil || !slices.Equal(got.Values, want) || (got.Settings != nil) != draft || draft && !maps.Equal(got.Settings, settings) {
			t.Errorf("%s: %q, %v, %v", what, got.Values, got.Settings, err)
		}
	}
	reads("the item", "subs", "item_1", []string{"saved other", "entered"}, true)
	reads("another item", "subs", "item_2", []string{"saved other", "saved"}, false)
	reads("no item", "subs", "", []string{"saved other", "saved"}, false)
	reads("another installation", "shop", "item_1", []string{"the shop's"}, false)
	var unset *UnsetError
	if _, err := s.ByReference(t.Context(), "subs", "item_1", []string{"cleared"}, nil); !errors.As(err, &unset) || unset.State != StateUnset {
		t.Errorf("one cleared in the draft: %v", err)
	}
	if got, err := s.Values(t.Context(), "subs", []string{"api_key", "cleared"}, nil); err != nil || !slices.Equal(got, []string{"saved", "x"}) {
		t.Errorf("the value itself: %q, %v", got, err)
	}
	withdraw()
	reads("after the verdict", "subs", "item_1", []string{"saved other", "saved"}, false)
	if len(s.drafts) != 0 {
		t.Errorf("%d drafts are left", len(s.drafts))
	}
}

// What an admin entered prints as nothing, by itself and in what holds it.
func TestChangesPrintNothing(t *testing.T) {
	const value = "a-value-to-look-for"
	c, r := entered("api_key", value), Reference{Values: []string{value}}
	var out bytes.Buffer
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		fmt.Fprintf(&out, format+format+format, c, r, struct{ C Changes }{c})
	}
	log := slog.New(slog.NewTextHandler(&out, nil))
	log.Info("text", "changes", c, "reference", r)
	slog.New(slog.NewJSONHandler(&out, nil)).InfoContext(context.Background(), "json", "changes", c)
	if strings.Contains(out.String(), value) {
		t.Errorf("printed %s", out.String())
	}
}
