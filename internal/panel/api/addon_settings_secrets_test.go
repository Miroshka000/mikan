package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"testing"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

const secretValue = "a-value-to-look-for"

// newSecretsWorld is newSettingsWorld whose addon has secrets: token by reference, socket it reads.
func newSecretsWorld(t *testing.T) *v3World {
	t.Helper()
	w := newOwnerWorld(t)
	m := toolManifest()
	m["settings"] = json.RawMessage(`{"type": "object", "properties": {"days": {"type": "integer", "maximum": 30, "title": {"en": "Days"}},
		"crm": {"type": "string", "format": "host", "x-mikan-egress": true, "title": {"en": "CRM"}}}}`)
	m["egress"] = json.RawMessage(`[{"host": "api.acme.dev"}]`)
	m["secrets"] = json.RawMessage(`{"token": {"title": {"en": "Token\u202e"}, "description": {"en": "From the partner"}, "hosts": ["api.acme.dev", {"setting": "crm"}], "inject": {"header": "X-Key"}},
		"socket": {"title": {"en": "Socket"}, "delivery": "value"}}`)
	w.localManifest(m)
	return w
}

// The admin enters a secret and clears it; both sides read its state and time, and its value is in no
// answer and no line of the log, whatever the save ends in (§9.3, §10.5).
func TestSecretIsWrittenAndNeverRead(t *testing.T) {
	w := newSecretsWorld(t)
	quiet := func(what string, a addonAnswer) addonAnswer {
		t.Helper()
		if strings.Contains(a.body, secretValue) {
			t.Errorf("%s: the answer has the value: %s", what, a.body)
		}
		return a
	}
	form := decoded[AddonSettingsView](t, w.admin(http.MethodGet, v3SettingsPath, ""))
	token := form.Secrets["token"]
	if token.State != "unset" || token.SetAt != nil || token.Title.En != "Token" || token.Description.En != "From the partner" || token.AddonReads || token.ForUpdate ||
		len(token.Hosts) != 1 || token.Hosts[0] != "api.acme.dev" || len(token.HostFields) != 1 || token.HostFields[0] != "crm" || !form.Secrets["socket"].AddonReads {
		t.Errorf("the fields %+v", form.Secrets)
	}

	const secrets = `, "secrets": {"token": "` + secretValue + `"}`
	expect(t, "the form of another build", quiet("another build", w.save(0, `{"days": 1}`, secrets+`, "builds": "0a1b"`)), http.StatusConflict, "settings_changed")
	w.reviewer.verdict = inbox.Verdict{}
	expect(t, "the addon's problems", quiet("problems", w.save(0, `{"days": 1}`, secrets+`, "builds": "`+form.Builds+`"`)), http.StatusUnprocessableEntity, "validation")
	for what, body := range map[string]string{
		"no rev":                  `{"values": {}` + secrets + `}`,
		"a member there is not":   `{"rev": 0, "values": {}, "more": 1` + secrets + `}`,
		"a value of another type": `{"rev": 0, "values": {}, "secrets": {"token": ["` + secretValue + `"]}}`,
		"a list":                  `{"rev": 0, "values": {}, "secrets": ["` + secretValue + `"]}`,
		"broken JSON":             `{"rev": 0, "values": {}` + secrets,
	} {
		if got := quiet(what, w.admin(http.MethodPut, v3SettingsPath, body)); got.status != http.StatusUnprocessableEntity && got.status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", what, got.status, got.body)
		}
	}
	if w.count(`SELECT count(*) FROM addon_secrets`) != 0 {
		t.Error("a refused save kept a secret")
	}
	w.reviewer.verdict = inbox.Verdict{OK: true}
	expect(t, "the save", quiet("the save", w.save(0, `{"days": 1}`, secrets)), http.StatusOK, "")
	form = decoded[AddonSettingsView](t, quiet("the form", w.admin(http.MethodGet, v3SettingsPath, "")))
	if s := form.Secrets["token"]; s.State != "set" || s.SetAt == nil {
		t.Errorf("the field after the save %+v", s)
	}
	own := quiet("the addon", w.addon(http.MethodGet, ownSettings, ""))
	if !strings.Contains(own.body, `"secrets":{"socket":{"set":false},"token":{"set":true,"set_at":"`) {
		t.Errorf("the addon reads %s", own.body)
	}
	expect(t, "a clear", w.save(1, `{"days": 1}`, `, "secrets": {"token": null}`), http.StatusOK, "")
	if own := w.addon(http.MethodGet, ownSettings, ""); !strings.Contains(own.body, `"token":{"set":false}`) {
		t.Errorf("the addon after a clear reads %s", own.body)
	}
	if strings.Contains(w.log.String(), secretValue) {
		t.Error("the log has the value")
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE details LIKE '%' || $1 || '%'`, secretValue); n != 0 {
		t.Error("the journal has the value")
	}
}

// What is wrong with a secret stands at its name with a code and nothing of the value, and nothing of
// the save is kept.
func TestSecretsRefusedAtTheirFields(t *testing.T) {
	w := newSecretsWorld(t)
	got := w.save(0, `{"days": 99}`, `, "secrets": {"token": "short", "none": "x", "socket": " "}`)
	expect(t, "the save", got, http.StatusUnprocessableEntity, "validation")
	want := map[string]string{"body.values.days": "setting_too_big", "body.secrets.token": "setting_too_short", "body.secrets.none": "setting_unknown",
		"body.secrets.socket": "setting_required"}
	if at := refusalDetails(t, got); !maps.Equal(at, want) {
		t.Errorf("refused %v, want %v", at, want)
	}
	key := "mk_" + strings.Repeat("a1B2", 10)
	got = w.save(0, `{"days": 1}`, `, "secrets": {"token": "`+key+`"}`)
	expect(t, "a key", got, http.StatusForbidden, "admin_credential_refused")
	if at := refusalDetails(t, got); at["body.secrets.token"] == "" || strings.Contains(got.body, key) {
		t.Errorf("a key: %s", got.body)
	}
	operator := w.operator(support.CreateInput{Level: support.LevelChange, Extended: true, ShowPeople: true})
	denied := operator(http.MethodPut, v3SettingsPath, `{"rev": 0, "values": {}, "secrets": {"token": "`+secretValue+`"}}`)
	expect(t, "an operator", denied, http.StatusForbidden, "support_denied")
	if w.reviewer.offered != 0 || w.count(`SELECT count(*) FROM addon_secrets`) != 0 || w.count(`SELECT count(*) FROM addon_settings_v3`) != 0 {
		t.Error("the addon has heard of it, or something is saved")
	}
}

// Without its master key the panel refuses a secret by its code and saves the settings all the same.
func TestSecretsWithoutTheMasterKey(t *testing.T) {
	w := newSecretsWorld(t)
	keyless := v3secrets.NewService(nil, v3store.NewSecrets(w.st.Q, w.now))
	h := &handlers{d: Deps{AddonsV3: true, AddonSettings: v3settings.New(w.st, w.grants, keyless, w.reviewer, w.now)}}
	value := secretValue
	in := &addonSettingsSaveInput{IID: v3IID}
	in.Body.Values, in.Body.Secrets = AddonFormValues{"days": json.Number("1")}, AddonSecretChanges{"token": &value}
	ctx := context.WithValue(t.Context(), keySession, db.Session{AdminID: int64(w.count(`SELECT id FROM admins`))})
	if _, err := h.saveAddonInstallSettings(ctx, in); err == nil || err.Error() != "secrets_unavailable" {
		t.Errorf("a secret: %v", err)
	}
	in.Body.Secrets = nil
	if out, err := h.saveAddonInstallSettings(ctx, in); err != nil || out.Body.Rev != 1 {
		t.Errorf("the settings alone: %+v, %v", out, err)
	}
}
