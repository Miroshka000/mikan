package v3settings

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/secure"
)

const (
	tokenSecret = `, "egress": [{"host": "api.acme.dev"}], "secrets": {"token": {"title": {"en": "Token\u202e"}, "hosts": ["api.acme.dev"], "inject": {"header": "X-Key"}},
		"hook_key": {"title": {"en": "Key"}}}`
	enteredToken = "a-value-to-look-for"
)

// declaredToken is token as tokenSecret has it.
var declaredToken = map[string]manifest.Secret{"token": {Hosts: []manifest.Value{{Const: "api.acme.dev"}}, Inject: &manifest.Inject{Header: "X-Key", Format: "{}"}}}

// withSecrets gives the build in force the form of fields and the secrets token and hook_key.
func (w *world) withSecrets(fields string) {
	w.t.Helper()
	w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, w.manifest("1.4.1", formOf(fields)+tokenSecret))
}

// saveSecrets is save of values with the secrets entered, nil to clear one.
func (w *world) saveSecrets(values string, entered map[string]*string, force bool) (v3auth.SavedSettings, error) {
	w.t.Helper()
	c, err := w.settings.Propose(w.t.Context(), Proposal{IID: iid, Rev: w.read().Saved.Rev, Values: object(w.t, values), Secrets: v3secrets.ChangesOf(entered)})
	if err != nil {
		return v3auth.SavedSettings{}, err
	}
	return w.settings.Save(w.t.Context(), c, owner, force)
}

func (w *world) secretRows() int { return w.count(`SELECT count(*) FROM addon_secrets`) }

func ptr(s string) *string { return &s }

// The addon hears which secrets would have a value, may use what was entered by reference while it
// looks, and the secrets are saved with the values by whatever it says, or not at all (§9.3, §12.5).
func TestSecretsAreSavedWithTheForm(t *testing.T) {
	w := newWorld(t, daysField)
	w.withSecrets(daysField)
	byReference := func() string {
		got, err := w.secrets.ByReference(t.Context(), iid, w.addon.last.ItemID, []string{"token"}, declaredToken)
		if err != nil || text(t, got.Settings) != `{"days":9}` {
			t.Errorf("by reference while the addon looks: %v, %v", got.Settings, err)
			return ""
		}
		return got.Values[0]
	}
	var seen string
	w.addon.before = func() {
		seen = byReference()
		if _, err := w.secrets.Values(t.Context(), iid, []string{"token"}, declaredToken); err == nil {
			t.Error("the value itself is there before the save")
		}
	}
	w.addon.verdict = inbox.Verdict{}
	var refused *RefusedError
	if _, err := w.saveSecrets(`{"days": 9}`, map[string]*string{"token": ptr(enteredToken + "\n")}, false); !errors.As(err, &refused) {
		t.Fatalf("the addon's problems: %v", err)
	}
	if seen != enteredToken || !slices.Equal(w.addon.last.SecretsSet, []string{"token"}) {
		t.Errorf("the addon used %q and was told of %q", seen, w.addon.last.SecretsSet)
	}
	if w.secretRows() != 0 || w.count(`SELECT count(*) FROM audit_log`) != 0 || w.read().Saved.Rev != 0 {
		t.Error("something is saved over the problems")
	}
	if _, err := w.secrets.ByReference(t.Context(), iid, w.addon.last.ItemID, []string{"token"}, declaredToken); err == nil {
		t.Error("the draft outlived the verdict")
	}

	w.addon.before = nil
	for i, c := range []struct {
		verdict inbox.Verdict
		err     error
		want    v3auth.Verified
	}{{inbox.Verdict{}, nil, v3auth.VerifiedForced}, {inbox.Verdict{OK: true}, nil, v3auth.VerifiedOK}, {inbox.Verdict{}, inbox.ErrTimeout, v3auth.VerifiedUnchecked}} {
		w.addon.verdict, w.addon.err = c.verdict, c.err
		value := strings.Repeat(string(rune('x'+i)), 8)
		saved, err := w.saveSecrets(`{"days": 9}`, map[string]*string{"token": &value}, true)
		if err != nil || saved.Verified != c.want {
			t.Fatalf("%s: %+v, %v", c.want, saved, err)
		}
		if got, err := w.secrets.Values(t.Context(), iid, []string{"token"}, declaredToken); err != nil || got[0] != value {
			t.Errorf("%s: kept %q, %v", c.want, got, err)
		}
	}
	view := w.read()
	if s := view.Secrets["token"]; s.State != v3secrets.StateSet || !s.SetAt.Equal(start) || s.ForUpdate || view.Secrets["hook_key"].State != v3secrets.StateUnset || len(view.Secrets) != 2 {
		t.Errorf("the form shows %+v", view.Secrets)
	}
	w.mustSave(`{"days": 8}`) // a secret the admin did not touch stays
	if !slices.Equal(w.addon.last.SecretsSet, []string{"token"}) {
		t.Errorf("an untouched secret: the addon is told of %q", w.addon.last.SecretsSet)
	}
	if _, err := w.saveSecrets(`{"days": 8}`, map[string]*string{"token": nil}, true); err != nil || w.secretRows() != 0 || len(w.addon.last.SecretsSet) != 0 {
		t.Errorf("cleared: %v, %d rows, the addon is told of %q", err, w.secretRows(), w.addon.last.SecretsSet)
	}
	if got, err := w.settings.Running(t.Context(), iid); err != nil || len(got.Secrets) != 2 || got.Secrets["token"].State != v3secrets.StateUnset {
		t.Errorf("the addon reads %+v, %v", got.Secrets, err)
	}
	if set, cleared := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.secret_set'`), w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.secret_cleared'`); set != 3 || cleared != 1 {
		t.Errorf("%d and %d lines of the journal", set, cleared)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE details LIKE '%' || $1 || '%'`, strings.Repeat("x", 8)); n != 0 {
		t.Error("the journal has the value")
	}
}

// A save that ends in a refusal by what changed meanwhile writes no secret either.
func TestSecretsOfAStaleSave(t *testing.T) {
	w := newWorld(t, daysField)
	w.withSecrets(daysField)
	w.addon.before = func() {
		w.exec(`INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, updated_at) VALUES ('subs', 1, '{}', 7, 'ok', 1)`)
	}
	if _, err := w.saveSecrets(`{"days": 9}`, map[string]*string{"token": ptr(enteredToken)}, true); !errors.Is(err, v3auth.ErrSettingsChanged) || w.secretRows() != 0 {
		t.Errorf("%v, %d rows", err, w.secretRows())
	}
}

// What is wrong with a secret is told with what is wrong with the values, a credential before both,
// and the addon hears of none of it.
func TestSecretsRefused(t *testing.T) {
	w := newWorld(t, daysField)
	w.withSecrets(daysField)
	var problems *ProblemsError
	_, err := w.saveSecrets(`{"days": 99}`, map[string]*string{"token": ptr("short"), "none": ptr("x")}, true)
	want := []Problem{{Path: "days", Code: manifest.ProblemTooBig}, {Secret: "none", Code: manifest.ProblemUnknown}, {Secret: "token", Code: manifest.ProblemTooShort}}
	if !errors.As(err, &problems) || !slices.Equal(problems.Problems, want) {
		t.Errorf("%v, want %v", err, want)
	}
	var credential *CredentialError
	if _, err := w.saveSecrets(`{"days": 99}`, map[string]*string{"token": ptr("mk_" + strings.Repeat("a1B2", 10))}, true); !errors.As(err, &credential) || !credential.InSecrets || credential.Found.Path != "token" {
		t.Errorf("a key of the panel's: %v", err)
	}
	w.withKeys(nil)
	if _, err := w.saveSecrets(`{"days": 9}`, map[string]*string{"token": ptr(enteredToken)}, true); !errors.Is(err, v3secrets.ErrUnavailable) {
		t.Errorf("without the master key: %v", err)
	}
	if len(w.addon.offered) != 0 || w.secretRows() != 0 {
		t.Errorf("the addon was offered %q, or something is saved", w.addon.offered)
	}
	if saved := w.mustSave(`{"days": 9}`); saved.Rev != 1 {
		t.Errorf("without the master key and a secret: %+v", saved)
	}
}

// The admin enters the secret an approved update brings before it takes over, even when the build in
// force asks him for nothing; the addon that runs is not told of it.
func TestSecretOfAnUpdate(t *testing.T) {
	w := newWorld(t, daysField)
	w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, w.manifest("1.4.1", ""))
	w.slot(v3auth.SlotNext, "1.5.0", w.manifest("1.5.0", tokenSecret), 8)
	if s := w.read().Secrets["token"]; !s.ForUpdate || s.State != v3secrets.StateUnset {
		t.Errorf("the form shows %+v", s)
	}
	if _, err := w.saveSecrets(`{}`, map[string]*string{"token": ptr(enteredToken)}, false); err != nil || w.secretRows() != 1 {
		t.Fatalf("the save: %v, %d rows", err, w.secretRows())
	}
	if len(w.addon.last.SecretsSet) != 0 {
		t.Errorf("the addon that runs is told of %q", w.addon.last.SecretsSet)
	}
	if got, err := w.settings.Running(t.Context(), iid); err != nil || len(got.Secrets) != 0 {
		t.Errorf("the addon that runs reads %+v, %v", got.Secrets, err)
	}
	w.takeOver()
	if got, err := w.settings.Running(t.Context(), iid); err != nil || got.Secrets["token"].State != v3secrets.StateSet {
		t.Errorf("the update reads %+v, %v", got.Secrets, err)
	}
}

// The keys of a payment provider may have the shape of a bot's token or a webhook's secret: an adapter by
// its grant takes them, and refuses the panel's own by their values. A manifest that says so of itself
// takes none (§10.5).
func TestKeysOfAPaymentProvider(t *testing.T) {
	const (
		botToken  = "7123456789:AAHlive-token-of-this-panel-0123456789"
		webhook   = "whsec_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCd"
		apiKey    = "mk_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCd"
		cryptoPay = "123456789:AAabcdefghijklmnopqrstuvwxyz0123456"
		foreign   = "whsec_ZyXwVuTsRqPoNmLkJiHgFeDcBa9876543210ZyXw"
	)
	w := newWorld(t, daysField)
	w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, w.manifest("1.4.1", formOf(daysField)+tokenSecret+
		`, "contributes": {"payment": {"currencies": ["RUB"], "capabilities": ["webhook"], "api_hosts": ["api.acme.dev"], "checkout_hosts": ["pay.acme.dev"]}}`))
	w.exec(`INSERT INTO settings (key, value) VALUES ('tg_token', to_json($1::TEXT)::TEXT)`, botToken)
	w.exec(`INSERT INTO webhook_endpoints (name, url, secret, created_at, secret_at) VALUES ('crm', 'https://crm.example.com/hook', $1, 1, 1)`, webhook)
	w.exec(`INSERT INTO api_keys (admin_id, name, prefix, hash, scope, created_at) VALUES ($1, 'crm', $2, $3, 'full', 1)`, owner, apiKey[:10], secure.SHA256Hex(apiKey))
	for _, adapter := range []bool{false, true} {
		w.exec(`UPDATE addon_grants_v3 SET payment_provider = $1`, adapter)
		for value, live := range map[string]bool{botToken: true, webhook: true, apiKey: true, cryptoPay: false, foreign: false} {
			_, err := w.saveSecrets(`{"days": 9}`, map[string]*string{"token": &value}, false)
			var credential *CredentialError
			switch refused := errors.As(err, &credential); {
			case refused != (live || !adapter), !refused && err != nil:
				t.Errorf("%.12s…, an adapter %t: %v", value, adapter, err)
			case refused && (!credential.InSecrets || credential.Found.Path != "token"):
				t.Errorf("%.12s…: refused at %+v", value, credential)
			}
		}
	}
}

// A secret goes to the host the admin read of as he entered it. The build that took over meanwhile,
// or an update approved meanwhile, may send it to another, and no save has raised the rev: the form
// of the build before is refused, and nothing is saved.
func TestSecretEnteredForAnotherBuild(t *testing.T) {
	for name, meanwhile := range map[string]func(w *world, sum string){
		"took over": func(w *world, sum string) { w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, sum) },
		"approved":  func(w *world, sum string) { w.slot(v3auth.SlotNext, "1.5.0", sum, 8) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, daysField)
			w.withSecrets(daysField)
			p := Proposal{IID: iid, Builds: w.read().Builds, Values: object(t, `{}`), Secrets: v3secrets.ChangesOf(map[string]*string{"token": ptr(enteredToken)})}
			if _, err := w.settings.Propose(t.Context(), p); err != nil {
				t.Fatalf("to the build he read of: %v", err)
			}
			meanwhile(w, w.manifest("1.5.0", formOf(daysField)+strings.ReplaceAll(tokenSecret, "api.acme.dev", "other.example")))
			if _, err := w.settings.Propose(t.Context(), p); !errors.Is(err, v3auth.ErrSettingsChanged) {
				t.Errorf("to another build: %v", err)
			}
			p.Builds = w.read().Builds
			if _, err := w.settings.Propose(t.Context(), p); err != nil {
				t.Errorf("once he read the form anew: %v", err)
			}
		})
	}
}
