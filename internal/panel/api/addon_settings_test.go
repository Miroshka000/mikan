package api

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

const (
	v3SettingsPath = "/api/v1/addon-installs/" + v3IID + "/settings"
	v3CheckPath    = "/api/v1/addon-installs/" + v3IID + "/check"
	ownSettings    = "/api/v1/addon/settings"
)

// settingsReviewer is the addon as its settings ask it: it answers as a test has it and counts the
// values it was offered.
type settingsReviewer struct {
	verdict inbox.Verdict
	err     error
	check   v3auth.CheckOutcome
	offered int
	// during runs while the addon looks at a proposal.
	during func(inbox.Proposal)
}

func (r *settingsReviewer) Configure(_ context.Context, _ string, p inbox.Proposal) (inbox.Verdict, error) {
	r.offered++
	if r.during != nil {
		r.during(p)
	}
	return r.verdict, r.err
}

func (r *settingsReviewer) Check(context.Context, string) (v3auth.CheckOutcome, error) {
	return r.check, r.err
}

func (*settingsReviewer) Wake() {}

// newSettingsWorld is newOwnerWorld whose addon, the admin's own process local/tool, has a form with a
// number, a text, a tariff of the panel's and a host of egress.
func newSettingsWorld(t *testing.T) *v3World {
	t.Helper()
	w := newOwnerWorld(t)
	m := toolManifest()
	m["settings"] = json.RawMessage(`{"type": "object", "required": ["days"], "properties": {
		"days": {"type": "integer", "maximum": 30, "default": 7, "title": {"ru": "Дни", "en": "Days\u202e"}},
		"text": {"type": "string", "title": {"en": "Text"}}, "gift": {"type": "integer", "x-mikan-ref": "tariff", "title": {"en": "Gift"}},
		"crm": {"type": "string", "format": "host", "x-mikan-egress": true, "title": {"en": "CRM"}}}}`)
	w.localManifest(m)
	return w
}

// toolManifest is the manifest of the addon of newSettingsWorld without its form.
func toolManifest() map[string]any {
	return map[string]any{
		"manifest": 3, "ref": "local/tool", "version": "1.4.0", "name": map[string]string{"en": "Tool"}, "description": map[string]string{"en": "Tool"},
		"engines": map[string]string{"addon-api": ">=3.0 <4"}, "runtime": map[string]string{"type": "external"},
		"permissions": []map[string]any{{"scope": "users:read"}, {"scope": "users:moderate", "objects": "contacts", "optional": true,
			"limits": map[string]int{"actions_per_day": 20}, "why": map[string]string{"en": "Stop the abusers"}}},
	}
}

// save is the admin's save of values over rev, with the members of more in the body.
func (w *v3World) save(rev int, values, more string) addonAnswer {
	return w.admin(http.MethodPut, v3SettingsPath, fmt.Sprintf(`{"rev": %d, "values": %s%s}`, rev, values, more))
}

// refusalDetails are the details of a refusal: the code and the value by the place.
func refusalDetails(t *testing.T, a addonAnswer) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, d := range decoded[struct{ Errors []huma.ErrorDetail }](t, a).Errors {
		out[d.Location] = d.Message
		if d.Value != nil {
			value, err := json.Marshal(d.Value)
			if err != nil {
				t.Fatal(err)
			}
			out[d.Location] += " " + string(value)
		}
	}
	return out
}

// The admin fills in the form of the manifest, its words fit to be shown, and the addon reads what he
// saved, its numbers as they were written (§12.5): before the first save nothing, of rev 0, and a
// secret by its mark alone, on either side.
func TestAddonReadsWhatTheAdminSaves(t *testing.T) {
	w := newSettingsWorld(t)
	w.exec(`INSERT INTO addon_secrets (iid, name, key_id, nonce, ciphertext, set_at) VALUES ($1, 'token', repeat('0', 16),
		decode(repeat('00', 12), 'hex'), decode(repeat('00', 17), 'hex'), 1)`, v3IID)
	own := func(want string) {
		t.Helper()
		got := w.addon(http.MethodGet, ownSettings, "")
		if got.status != http.StatusOK || got.body != want+"\n" {
			t.Errorf("the addon reads %d %s, want %s", got.status, got.body, want)
		}
	}
	own(`{"values":{},"secrets":{},"rev":0,"verified":"unchecked"}`)
	got := w.admin(http.MethodGet, v3SettingsPath, "")
	expect(t, "the form", got, http.StatusOK, "")
	for _, part := range []string{`"properties":{"days":{`, `"default":7,"title":{"en":"Days","ru":"Дни"}`, `"values":{}`, `"secrets":{}`, `"rev":0`, `"verified":"unchecked"`,
		`"problems":[]`, `"host_approval":{"danger":"sens","requires_reauth":false}`} {
		if !strings.Contains(got.body, part) {
			t.Errorf("the form %s, want %s in it", got.body, part)
		}
	}
	if strings.Contains(got.body, "saved_at") {
		t.Errorf("saved before the first save: %s", got.body)
	}

	saved := w.save(0, `{"days": 9, "text": "9007199254740993", "gift": null}`, "")
	expect(t, "a null", saved, http.StatusUnprocessableEntity, "validation")
	saved = w.save(0, `{"days": 9, "text": "Hello"}`, "")
	expect(t, "the save", saved, http.StatusOK, "")
	if want := `{"rev":1,"verified":"ok","problems":[],"saved_at":"` + w.now().UTC().Format(time.RFC3339) + "\"}\n"; saved.body != want {
		t.Errorf("saved %s, want %s", saved.body, want)
	}
	own(`{"values":{"days":9,"text":"Hello"},"secrets":{},"rev":1,"verified":"ok"}`)
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.settings_saved' AND admin_id IS NOT NULL AND target_id = $1`, v3IID); n != 1 {
		t.Errorf("%d lines of the save", n)
	}
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`)
	if got := w.addon(http.MethodGet, ownSettings, ""); got.status == http.StatusOK {
		t.Errorf("a suspended addon reads %s", got.body)
	}
	expect(t, "the admin's own session", w.admin(http.MethodGet, ownSettings, ""), http.StatusUnauthorized, "wrong_listener")
}

// The settings are an operation of the protocol (§12.3): an addon may read them as often as it asks
// anything, and the changes it is allowed in a second stay for its own.
func TestAddonReadsItsSettingsWithoutAKey(t *testing.T) {
	w := newSettingsWorld(t)
	for range 10 {
		got := call(w.via(v3Peer, true), http.MethodGet, ownSettings, "", "Authorization", bearerAccess+w.token)
		expect(t, "a read", got, http.StatusOK, "")
	}
}

// What the panel does not take of a value stands at its place with its code, and the values are
// saved nowhere (§12.5).
func TestSettingsRefusedAtTheirFields(t *testing.T) {
	w := newSettingsWorld(t)
	got := w.save(0, `{"text": 1, "gift": 404, "crm": "crm.local", "none": 1}`, `, "force": true, "approve_hosts": ["crm.local"]`)
	expect(t, "the save", got, http.StatusUnprocessableEntity, "validation")
	want := map[string]string{"body.values.days": "setting_required", "body.values.text": "setting_type", "body.values.gift": "setting_not_found",
		"body.values.crm": `setting_not_public "crm.local"`, "body.values.none": "setting_unknown"}
	if at := refusalDetails(t, got); !maps.Equal(at, want) {
		t.Errorf("refused %v, want %v", at, want)
	}
	key := "mk_" + strings.Repeat("a1B2", 10)
	got = w.save(0, `{"days": 1, "text": "`+key+`"}`, "")
	expect(t, "a key", got, http.StatusForbidden, "admin_credential_refused")
	if at := refusalDetails(t, got); at["body.values.text"] == "" || strings.Contains(got.body, key) {
		t.Errorf("a key: %s", got.body)
	}
	words := make([]string, 10_001)
	for i := range words {
		words[i] = fmt.Sprintf("word-%012d", i)
	}
	expect(t, "more than can be looked through", w.save(0, `{"days": 1, "text": "`+strings.Join(words, " ")+`"}`, ""), http.StatusRequestEntityTooLarge, "body_too_large")
	if got := w.save(0, `{"days": 1, "text": "`+strings.Repeat("a", addonSettingsBodyMax)+`"}`, ""); got.status != http.StatusRequestEntityTooLarge {
		t.Errorf("a body past its limit: %d", got.status)
	}
	if got := w.save(0, `{"days": 1, "text": "a", "text": "b"}`, ""); got.status != http.StatusBadRequest {
		t.Errorf("two values of one field: %d %s", got.status, got.body)
	}
	for name, body := range map[string]string{"no rev": `{"values": {"days": 1}}`, "no values": `{"rev": 0}`, "values that are a list": `{"rev": 0, "values": []}`,
		"values that are null": `{"rev": 0, "values": null}`, "a member there is not": `{"rev": 0, "values": {}, "verified": "ok"}`} {
		if got := w.admin(http.MethodPut, v3SettingsPath, body); got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}
	if w.reviewer.offered != 0 || w.count(`SELECT count(*) FROM addon_settings_v3`) != 0 {
		t.Errorf("the addon was offered %d times, or something is saved", w.reviewer.offered)
	}
}

// The addon's problems stand at the fields in its own words, and nothing is saved until the admin
// saves over them; an addon that is not there leaves the values unchecked (§12.5). A save over
// another one is told so.
func TestSettingsTheAddonLooksAt(t *testing.T) {
	w := newSettingsWorld(t)
	w.reviewer.verdict = inbox.Verdict{Problems: []v3auth.AddonProblem{{Field: "days", Code: "too_big", Message: map[string]string{"ru": "Не больше 14"}},
		{Field: "made_up", Code: "odd", Message: map[string]string{}}}}
	refused := w.save(0, `{"days": 20}`, "")
	expect(t, "problems", refused, http.StatusUnprocessableEntity, "validation")
	want := map[string]string{"body.values.days": `addon_problem {"code":"too_big","field":"days","message":{"ru":"Не больше 14"}}`,
		"body.values": `addon_problem {"code":"odd","message":{}}`}
	if at := refusalDetails(t, refused); !maps.Equal(at, want) {
		t.Errorf("refused %v, want %v", at, want)
	}
	forced := w.save(0, `{"days": 20}`, `, "force": true`)
	expect(t, "forced", forced, http.StatusOK, "")
	if got := decoded[AddonSavedSettings](t, forced); got.Verified != "forced" || len(got.Problems) != 2 || got.Problems[0].Message.Ru != "Не больше 14" {
		t.Errorf("forced %+v", got)
	}
	if got := decoded[AddonSettingsView](t, w.admin(http.MethodGet, v3SettingsPath, "")); got.Verified != "forced" || len(got.Problems) != 2 || got.SavedAt == nil {
		t.Errorf("the form after %+v", got.AddonSavedSettings)
	}
	w.reviewer.verdict = inbox.Verdict{}
	silent := w.save(1, `{"days": 20}`, "")
	expect(t, "no word of what is wrong", silent, http.StatusUnprocessableEntity, "validation")
	if at := refusalDetails(t, silent); !maps.Equal(at, map[string]string{"body.values": "addon_problem"}) {
		t.Errorf("no word of what is wrong: %v", at)
	}
	w.reviewer.err = inbox.ErrUnavailable
	unchecked := w.save(1, `{"days": 20}`, "")
	expect(t, "nobody there", unchecked, http.StatusOK, "")
	if got := decoded[AddonSavedSettings](t, unchecked); got.Rev != 2 || got.Verified != "unchecked" {
		t.Errorf("nobody there: %+v", got)
	}
	expect(t, "over an old save", w.save(1, `{"days": 3}`, ""), http.StatusConflict, "settings_changed")
}

// A host the addon has not opens by the admin's word (§3.3, §4.8): the refusal names it at its field,
// and the save that approves it takes his password and a code of 2FA when the grant it is a way out for
// is critical. Without them nothing is saved, and the addon has not heard of the values.
func TestNewHostIsTheAdminsWord(t *testing.T) {
	w := newSettingsWorld(t)
	const values, approve = `{"days": 1, "crm": "CRM.acme.dev"}`, `, "approve_hosts": ["crm.acme.dev"]`
	waits := w.save(0, values, "")
	expect(t, "a new host", waits, http.StatusUnprocessableEntity, "validation")
	if at := refusalDetails(t, waits); !maps.Equal(at, map[string]string{"body.values.crm": `host_not_approved "crm.acme.dev"`}) {
		t.Errorf("a new host: %v", at)
	}
	if w.reviewer.offered != 0 {
		t.Error("the addon has heard of it")
	}
	w.outside.asked()
	expect(t, "approved", w.save(0, values, approve), http.StatusOK, "")
	if calls := w.outside.asked(); !slices.Contains(calls, "host.GrantsChanged") {
		t.Errorf("the host is not told of the new rev: asked %q", calls)
	}
	if rev := w.count(`SELECT rev FROM addon_grants_v3`); rev != 2 || w.count(`SELECT grant_rev FROM addon_settings_v3`) != rev {
		t.Errorf("the grant is of rev %d", rev)
	}

	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"users:moderate": {"objects": ["contacts"], "fields": [], "limits": {"actions_per_day": 20}}}'`)
	if got := decoded[AddonSettingsView](t, w.admin(http.MethodGet, v3SettingsPath, "")); got.HostApproval == nil || *got.HostApproval != (AddonHostApproval{Danger: "crit", RequiresReauth: true}) {
		t.Errorf("the form of a critical grant: %+v", got.HostApproval)
	}
	expect(t, "a value beside the host", w.save(1, `{"days": 2, "crm": "crm.acme.dev"}`, ""), http.StatusOK, "")
	if calls := w.outside.asked(); slices.Contains(calls, "host.GrantsChanged") {
		t.Errorf("no grant changed: asked %q", calls)
	}
	offered := w.reviewer.offered
	const another, approveIt = `{"days": 2, "crm": "other.acme.dev"}`, `, "approve_hosts": ["other.acme.dev"]`
	noPassword := w.save(2, another, approveIt)
	expect(t, "no password", noPassword, http.StatusUnprocessableEntity, "validation")
	if at := refusalDetails(t, noPassword); at["body.password"] != "wrong_password" {
		t.Errorf("no password: %v", at)
	}
	noCode := w.save(2, another, approveIt+fmt.Sprintf(`, "password": %q`, ownerPassword))
	if at := refusalDetails(t, noCode); at["body.totp"] != "invalid_totp" {
		t.Errorf("no code: %v", at)
	}
	if w.reviewer.offered != offered || w.count(`SELECT rev FROM addon_settings_v3`) != 2 || w.count(`SELECT rev FROM addon_grants_v3`) != 2 {
		t.Error("saved, raised or offered without the password")
	}
	expect(t, "with the password", w.admin(http.MethodPut, v3SettingsPath, w.credentials(`, "rev": 2, "values": `+another+approveIt)), http.StatusOK, "")
	if rev := w.count(`SELECT rev FROM addon_grants_v3`); rev != 3 {
		t.Errorf("the grant is of rev %d", rev)
	}
}

// Only the admin's own session saves the settings and asks the addon of them (Р35, §4.8): neither an
// API key, nor a support operator at any level and in the extended mode, nor an addon. An operator
// reads the form.
func TestSettingsAreTheOwnersToSave(t *testing.T) {
	w := newSettingsWorld(t)
	const body = `{"rev": 0, "values": {"days": 1}}`
	key := w.apiKey("full")
	expect(t, "a key saves", key(http.MethodPut, v3SettingsPath, body), http.StatusForbidden, "session_only")
	expect(t, "a key reads", key(http.MethodGet, v3SettingsPath, ""), http.StatusForbidden, "session_only")
	expect(t, "a key asks", key(http.MethodPost, v3CheckPath, ""), http.StatusForbidden, "session_only")
	for _, in := range []support.CreateInput{{Level: support.LevelView}, {Level: support.LevelChange}, {Level: support.LevelChange, Extended: true, ShowPeople: true}} {
		as := w.operator(in)
		expect(t, in.Level+" saves", as(http.MethodPut, v3SettingsPath, body), http.StatusForbidden, "support_denied")
		expect(t, in.Level+" asks", as(http.MethodPost, v3CheckPath, ""), http.StatusForbidden, "support_denied")
		expect(t, in.Level+" reads", as(http.MethodGet, v3SettingsPath, ""), http.StatusOK, "")
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		expect(t, "the addon, "+method, w.addon(method, v3SettingsPath, body), http.StatusForbidden, "scope_never")
	}
	expect(t, "the addon asks", w.addon(http.MethodPost, v3CheckPath, ""), http.StatusForbidden, "scope_never")
	if w.reviewer.offered != 0 || w.count(`SELECT count(*) FROM addon_settings_v3`) != 0 {
		t.Error("something is saved")
	}
	// A lost line in supportDeniedOps lets no operator through.
	h := &handlers{d: Deps{AddonsV3: true, AddonSettings: v3settings.New(w.st, w.grants, w.secrets, w.reviewer, w.now)}}
	operator := withSupportGrant(t.Context(), db.SupportGrant{Level: support.LevelTerminal, Extended: true})
	if _, err := h.saveAddonInstallSettings(operator, &addonSettingsSaveInput{IID: v3IID}); err == nil || err.Error() != "support_denied" {
		t.Errorf("an operator in the handler of a save: %v", err)
	}
	if _, err := h.checkAddonInstall(operator, &addonInstallInput{IID: v3IID}); err == nil || err.Error() != "support_denied" {
		t.Errorf("an operator in the handler of a check: %v", err)
	}
	h.d.AddonsV3 = false
	if _, err := h.saveAddonInstallSettings(t.Context(), &addonSettingsSaveInput{IID: v3IID}); err == nil || err.Error() != "addons_v3_off" {
		t.Errorf("a panel without addons v3: %v", err)
	}
}

// An operator who is not shown the subscribers reads the values without what the API hides of a
// person, and the form as its author wrote it, whatever its fields are named and in their order: the
// names of a form are not the API's.
func TestOperatorReadsTheFormWhole(t *testing.T) {
	w := newSettingsWorld(t)
	m := toolManifest()
	const fields = `{"telegram":{"type":"boolean","title":{"en":"Telegram"}},"tg_id":{"type":"integer","title":{"en":"Chat"}},"contact":{"type":"string","title":{"en":"Contact"}},"ip":{"type":"string","title":{"en":"IP"}}}`
	m["settings"] = json.RawMessage(`{"type": "object", "properties": ` + fields + `}`)
	w.localManifest(m)
	const values = `{"contact":"owner@acme.dev","ip":"192.0.2.1","telegram":true,"tg_id":77}`
	expect(t, "the save", w.save(0, values, ""), http.StatusOK, "")
	for _, c := range []struct {
		in   support.CreateInput
		want string
	}{
		{support.CreateInput{Level: support.LevelView}, `{"contact":"","ip":"","telegram":true,"tg_id":0}`},
		{support.CreateInput{Level: support.LevelView, ShowPeople: true}, values},
	} {
		got := w.operator(c.in)(http.MethodGet, v3SettingsPath, "")
		if got.status != http.StatusOK || !strings.Contains(got.body, `"properties":`+fields) || !strings.Contains(got.body, `"values":`+c.want) {
			t.Errorf("shown the subscribers %v: %d %s, want the values %s", c.in.ShowPeople, got.status, got.body, c.want)
		}
	}
}

// What an addon says in its own words may name a person, and no mask finds a name in a text: an operator
// the admin does not show the subscribers gets the codes of its report, of its problems and the scopes it
// asks for, without the words (§8.6).
func TestSupportReadsNoWordsOfAnAddon(t *testing.T) {
	const name = "Иван Петров"
	w := newSettingsWorld(t)
	words := map[string]string{"ru": "Не доставлено: " + name}
	problems := []v3auth.AddonProblem{{Field: "days", Code: "too_big", Message: words}}
	w.outside.healths = map[string]inbox.Health{v3IID: {Runtime: v3auth.Runtime{Report: v3auth.AddonReport{Status: v3auth.ReportDegraded, Code: "undelivered", Message: words, At: v3Start},
		Check: v3auth.CheckOutcome{Status: v3auth.CheckFail, Problems: problems, At: v3Start}}}}
	w.reviewer.verdict = inbox.Verdict{Problems: problems}
	expect(t, "forced", w.save(0, `{"days": 20}`, `, "force": true`), http.StatusOK, "")
	w.exec(`UPDATE addon_grants_v3 SET denied_optional = '{users:moderate}'`)
	expect(t, "ask", w.addon(http.MethodPost, askPath, fmt.Sprintf(`{"scope": "users:moderate", "why": {"ru": %q}}`, name)), http.StatusAccepted, "")
	for _, reader := range []struct {
		who   string
		as    func() caller // an access opened ends the one before
		words bool
	}{
		{"not shown the subscribers", func() caller { return w.operator(support.CreateInput{Level: support.LevelView}) }, false},
		{"shown them", func() caller { return w.operator(support.CreateInput{Level: support.LevelView, ShowPeople: true}) }, true},
		{"the admin", func() caller { return w.asAdmin }, true},
	} {
		as := reader.as()
		for path, code := range map[string]string{v3InstallPath: "undelivered", v3SettingsPath: "too_big", v3RequestsOfInst1: "users:moderate"} {
			got := as(http.MethodGet, path, "")
			expect(t, reader.who+" "+path, got, http.StatusOK, "")
			if strings.Contains(got.body, name) != reader.words || !strings.Contains(got.body, code) {
				t.Errorf("%s, %s: %s", reader.who, path, got.body)
			}
		}
	}
}

// apiKey calls the panel with an API key of scope.
func (w *v3World) apiKey(scope string) caller {
	w.t.Helper()
	made := w.admin(http.MethodPost, "/api/v1/api-keys", w.credentials(fmt.Sprintf(`, "name": "k", "scope": %q`, scope)))
	key := decoded[struct{ Key string }](w.t, made).Key
	if key == "" {
		w.t.Fatalf("no key: %s", made.body)
	}
	return func(method, path, body string) addonAnswer {
		return call(w.via(v3Peer, false), method, path, body, "Authorization", "Bearer "+key)
	}
}

// The button «Check» gives what the addon answers, its failure of the item too, and says when it is
// not there or silent (§12.4, §12.5).
func TestAdminChecksTheAddon(t *testing.T) {
	w := newSettingsWorld(t)
	w.reviewer.check = v3auth.CheckOutcome{Status: v3auth.CheckWarn, At: w.now(), Problems: []v3auth.AddonProblem{{Field: "days", Code: "slow", Message: map[string]string{"en": "Slow"}}}}
	got := w.admin(http.MethodPost, v3CheckPath, "")
	if want := `{"status":"warn","problems":[{"field":"days","code":"slow","message":{"en":"Slow"}}],"at":"` + w.reviewer.check.At.UTC().Format(time.RFC3339) + "\"}\n"; got.status != http.StatusOK || got.body != want {
		t.Errorf("the check %d %s, want %s", got.status, got.body, want)
	}
	w.reviewer.err = &inbox.AnswerError{Code: "partner_down", Retry: true}
	got = w.admin(http.MethodPost, v3CheckPath, "")
	if want := `{"status":"fail","problems":[{"code":"partner_down","message":{}}]}` + "\n"; got.status != http.StatusOK || got.body != want {
		t.Errorf("a failure of the addon's %d %s, want %s", got.status, got.body, want)
	}
	w.reviewer.err = inbox.ErrUnavailable
	got = w.admin(http.MethodPost, v3CheckPath, "")
	expect(t, "nobody there", got, http.StatusServiceUnavailable, "addon_unavailable")
	if got.retryAfter == "" {
		t.Error("nobody there: no Retry-After")
	}
	w.reviewer.err = inbox.ErrTimeout
	expect(t, "silent", w.admin(http.MethodPost, v3CheckPath, ""), http.StatusGatewayTimeout, "addon_timeout")
}

// An addon without settings and an installation there is not have none to show, save or check.
func TestSettingsThereAreNot(t *testing.T) {
	w := newSettingsWorld(t)
	at := func(iid, path string) string { return strings.Replace(path, v3IID, iid, 1) }
	none := func(what, iid, code string) {
		t.Helper()
		expect(t, what+": the form", w.admin(http.MethodGet, at(iid, v3SettingsPath), ""), http.StatusNotFound, code)
		expect(t, what+": a save", w.admin(http.MethodPut, at(iid, v3SettingsPath), `{"rev": 0, "values": {}}`), http.StatusNotFound, code)
		expect(t, what+": a check", w.admin(http.MethodPost, at(iid, v3CheckPath), ""), http.StatusNotFound, code)
	}
	none("no installation", "nobody", "not_found")
	w.localManifest(toolManifest())
	none("no settings", v3IID, "addon_no_settings")
}

// Every code of a problem of a value, the form's and the panel's own, is among those whose texts the
// admin panel has (TestErrorCodesHaveTexts): their constants are read where they are declared.
func TestProblemsOfValuesHaveTexts(t *testing.T) {
	var codes []string
	for _, file := range []string{"../../../sdk/addon-go/manifest/values.go", "../addons/v3settings/values.go", "../addons/v3secrets/values.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.ValueSpec); ok && len(c.Values) == 1 && strings.HasPrefix(c.Names[0].Name, "Problem") {
				code, err := strconv.Unquote(c.Values[0].(*ast.BasicLit).Value)
				if err != nil {
					t.Fatal(err)
				}
				codes = append(codes, code)
			}
			return true
		})
	}
	if len(codes) < 20 {
		t.Fatalf("only %d codes found: %q", len(codes), codes)
	}
	for _, code := range codes {
		if !slices.Contains(codesByText, settingCode+code) {
			t.Errorf("%s is not in codesByText", settingCode+code)
		}
	}
}
