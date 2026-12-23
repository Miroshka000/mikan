package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

const (
	methodsPath     = "/api/v1/payment-methods"
	shopPath        = methodsPath + "/yookassa"
	shopSettings    = "/api/v1/addon-installs/yookassa/settings"
	badKey          = `{"ok": false, "problems": [{"field": "secret_key", "code": "bad_credentials", "message": {"en": "No such key"}}]}`
	takenKey        = `{"ok": true}`
	anotherShopKey  = "another-value-to-look-for"
	shopWithItsKey  = `{"rev": 0, "values": {"shop_id": "500100"}, "secrets": {"secret_key": "` + secretValue + `"}}`
	shopWithAnother = `{"rev": 1, "values": {"shop_id": "500200"}, "secrets": {"secret_key": "` + anotherShopKey + `"}, "force": true}`
)

// methodWorld is newOwnerWorld with the official adapter of YooKassa, nothing saved in its form.
type methodWorld struct {
	*v3World
	verdict atomic.Pointer[string] // what the adapter answers payment.check with
	// during runs while the adapter has the item.
	during func()
}

func newMethodWorld(t *testing.T) *methodWorld {
	t.Helper()
	w := &methodWorld{v3World: newOwnerWorld(t)}
	w.settings.Verifier = w.methods
	v3paytest.Install(t, w.st, "yookassa")
	return w
}

func (w *methodWorld) answers(verdict string) { w.verdict.Store(&verdict) }

// polls has the adapter run and answer with verdict.
func (w *methodWorld) polls(verdict string) *v3paytest.Adapter {
	w.t.Helper()
	w.answers(verdict)
	return v3paytest.Run(w.t, w.payInbox, "yookassa", func(string, json.RawMessage) (inbox.Answer, bool) {
		if w.during != nil {
			w.during()
		}
		return v3paytest.OK(json.RawMessage(*w.verdict.Load())), true
	})
}

func (w *methodWorld) enable(on string) addonAnswer {
	return w.admin(http.MethodPatch, shopPath, `{"enabled": `+on+`}`)
}

func (w *methodWorld) put(body string) addonAnswer {
	return w.admin(http.MethodPut, shopSettings, body)
}

func (w *methodWorld) method() PaymentMethodView {
	w.t.Helper()
	got := decoded[struct{ Items []PaymentMethodView }](w.t, w.admin(http.MethodGet, methodsPath, ""))
	if len(got.Items) != 1 {
		w.t.Fatalf("the methods %+v", got.Items)
	}
	return got.Items[0]
}

// refusedPlaces fails the test unless a is a 422 with the codes of want at their places.
func refusedPlaces(t *testing.T, what string, a addonAnswer, want map[string]string) {
	t.Helper()
	expect(t, what, a, http.StatusUnprocessableEntity, "validation")
	at := refusalDetails(t, a)
	for place, said := range at {
		at[place], _, _ = strings.Cut(said, " ") // the addon's own words follow the code
	}
	if !maps.Equal(at, want) {
		t.Errorf("%s: refused %v, want %v", what, at, want)
	}
}

// A method that is off is filled in by halves, and is offered once it is whole and its provider takes the
// saved keys (§8.14).
func TestPaymentMethodIsSwitchedOn(t *testing.T) {
	w := newMethodWorld(t)
	expect(t, "half of the form", w.put(`{"rev": 0, "values": {}}`), http.StatusOK, "")
	refusedPlaces(t, "half filled in", w.enable("true"), map[string]string{"body.values.shop_id": "setting_required", "body.secrets.secret_key": "setting_required"})
	if m := w.method(); m.Reason != "incomplete" || strings.Join(m.Missing, " ") != "shop_id secret_key" || m.Enabled || m.Available {
		t.Errorf("half filled in: %+v", m)
	}
	expect(t, "the rest, no adapter polling", w.put(strings.Replace(shopWithItsKey, `"rev": 0`, `"rev": 1`, 1)), http.StatusOK, "")
	expect(t, "on with no adapter polling", w.enable("true"), http.StatusServiceUnavailable, "addon_unavailable")

	adapter := w.polls(badKey)
	refusedPlaces(t, "a key the provider does not take", w.enable("true"), map[string]string{"body.secrets.secret_key": "addon_problem"})
	if m := w.method(); m.Enabled || m.Reason != "off" {
		t.Errorf("refused, and %+v", m)
	}
	w.answers(takenKey)
	for range 2 { // the second changes nothing, and asks nobody
		if m := decoded[PaymentMethodView](t, w.enable("true")); !m.Enabled || !m.Available || m.Reason != "" ||
			!strings.HasPrefix(m.WebhookURL, v3SubBase+"/pay/addon/yookassa/") || m.Name.En != "YooKassa" {
			t.Errorf("on: %+v", m)
		}
	}
	if items := adapter.Items(); len(items) != 2 || items[1].Kind != "payment.check" || !strings.Contains(string(items[1].Body), `"shop_id":"500100"`) {
		t.Errorf("the adapter was asked %+v", items)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.payment_enabled' AND admin_id IS NOT NULL AND target_id = 'yookassa'`); n != 1 {
		t.Errorf("%d lines of the switch", n)
	}
	adapter.Stop()
	if m := w.method(); m.Available || m.Reason != "not_polling" {
		t.Errorf("silent: %+v", m)
	}
	// It goes off while the panel runs no such addons too, and comes on with them alone.
	h := &handlers{d: Deps{Store: w.st, Settings: settings.New(w.st.Q), Billing: w.billing, AddonPayments: w.methods, Now: w.now}}
	asAdmin := context.WithValue(t.Context(), keySession, db.Session{AdminID: w.count(`SELECT id FROM admins`)})
	in := &paymentMethodInput{IID: "yookassa"}
	if off, err := h.updatePaymentMethod(asAdmin, in); err != nil || off.Body.Enabled || off.Body.Reason != "off" {
		t.Errorf("off without them: %+v, %v", off, err)
	}
	in.Body.Enabled = true
	if _, err := h.updatePaymentMethod(asAdmin, in); err == nil || err.Error() != "addons_v3_off" {
		t.Errorf("on without them: %v", err)
	}
	expect(t, "no method", w.admin(http.MethodPatch, methodsPath+"/"+v3IID, `{"enabled": true}`), http.StatusNotFound, "not_found")
}

// A method that is on keeps its working key unless the provider takes the new one: force does not help,
// and an adapter that is silent saves nothing. No answer, line or item has the value of a key.
func TestMethodThatIsOnKeepsAWorkingKey(t *testing.T) {
	w := newMethodWorld(t)
	adapter := w.polls(takenKey)
	expect(t, "the form", w.put(shopWithItsKey), http.StatusOK, "")
	expect(t, "on", w.enable("true"), http.StatusOK, "")
	kept := func(what string, rev int64, key string) {
		t.Helper()
		got, err := w.secrets.Values(t.Context(), "yookassa", []string{"secret_key"}, v3paytest.Secrets(t, "yookassa"))
		if err != nil || got[0] != key || w.count(`SELECT rev FROM addon_settings_v3 WHERE enabled`) != rev {
			t.Errorf("%s: another key or rev is saved, %v", what, err)
		}
	}
	w.answers(badKey)
	refused := w.put(shopWithAnother)
	refusedPlaces(t, "a bad key", refused, map[string]string{"body.secrets.secret_key": "addon_problem"})
	kept("a bad key", 1, secretValue)
	if check := w.admin(http.MethodPost, "/api/v1/addon-installs/yookassa/check", ""); !strings.Contains(check.body, `"status":"fail"`) || !strings.Contains(check.body, `"field":"secret_key"`) {
		t.Errorf("the button «Check»: %s", check.body)
	}
	w.answers(takenKey)
	asked := len(adapter.Items())
	refusedPlaces(t, "no key", w.put(`{"rev": 1, "values": {"shop_id": "500100"}, "secrets": {"secret_key": null}, "force": true}`), map[string]string{"body.secrets.secret_key": "setting_required"})
	refusedPlaces(t, "no shop", w.put(`{"rev": 1, "values": {}, "force": true}`), map[string]string{"body.values.shop_id": "setting_required"})
	if len(adapter.Items()) != asked {
		t.Error("the adapter was asked about a form that is not whole")
	}

	saved := w.put(shopWithAnother)
	expect(t, "a good key", saved, http.StatusOK, "")
	kept("a good key", 2, anotherShopKey)
	expect(t, "by the rev before", w.put(shopWithAnother), http.StatusConflict, "settings_changed")
	for _, item := range adapter.Items() {
		if strings.Contains(string(item.Body), secretValue) || strings.Contains(string(item.Body), anotherShopKey) {
			t.Errorf("an item has a key: %s", item.Body)
		}
	}
	adapter.Stop()
	silent := w.put(`{"rev": 2, "values": {"shop_id": "500300"}, "force": true}`)
	expect(t, "a silent adapter", silent, http.StatusServiceUnavailable, "addon_unavailable")
	kept("a silent adapter", 2, anotherShopKey)
	for what, text := range map[string]string{"a refusal": refused.body, "a save": saved.body, "the log": w.log.String(), "the list": w.admin(http.MethodGet, methodsPath, "").body} {
		if strings.Contains(text, secretValue) || strings.Contains(text, anotherShopKey) {
			t.Errorf("%s has a key", what)
		}
	}
	if w.count(`SELECT count(*) FROM audit_log WHERE details LIKE '%value-to-look-for%'`) != 0 {
		t.Error("the journal has a key")
	}
}

// A form is saved half filled in by the word that its method is off: one switched on while the adapter
// looked is not.
func TestSaveAgainstTheSwitch(t *testing.T) {
	w := newMethodWorld(t)
	w.polls(takenKey)
	expect(t, "the form", w.put(shopWithItsKey), http.StatusOK, "")
	w.during = func() { w.exec(`UPDATE addon_settings_v3 SET enabled = true`) }
	expect(t, "the save", w.put(`{"rev": 1, "values": {}, "secrets": {"secret_key": null}}`), http.StatusConflict, "settings_changed")
	if w.count(`SELECT count(*) FROM addon_secrets`) != 1 {
		t.Error("the key of a method that is on is gone")
	}
}

// An operator sees the methods, without the secret address of their webhooks, and switches none, whatever
// his level.
func TestOperatorAndPaymentMethods(t *testing.T) {
	w := newMethodWorld(t)
	operator := w.operator(support.CreateInput{Level: support.LevelChange, Extended: true, ShowPeople: true})
	list := operator(http.MethodGet, methodsPath, "")
	expect(t, "the list", list, http.StatusOK, "")
	if !strings.Contains(list.body, `"webhook_url":""`) {
		t.Errorf("the list %s", list.body)
	}
	expect(t, "the switch", operator(http.MethodPatch, shopPath, `{"enabled": false}`), http.StatusForbidden, "support_denied")
}

func TestWhyAMethodIsNotOffered(t *testing.T) {
	all := v3pay.Method{Enabled: true, Live: true, Currencies: []string{"RUB"}}
	for want, change := range map[string]func(*v3pay.Method){
		"":                func(*v3pay.Method) {},
		"off":             func(m *v3pay.Method) { m.Enabled, m.Live = false, false },
		"not_polling":     func(m *v3pay.Method) { m.Live = false },
		"no_rubles":       func(m *v3pay.Method) { m.Currencies, m.Enabled = []string{"USD"}, false },
		"incomplete":      func(m *v3pay.Method) { m.Missing, m.Enabled = []string{"shop_id"}, false },
		"secrets_reenter": func(m *v3pay.Method) { m.Missing, m.Reenter = []string{"secret_key"}, []string{"secret_key"} },
		"stopped":         func(m *v3pay.Method) { m.Stopped, m.Missing = true, []string{"shop_id"} },
		"suspended":       func(m *v3pay.Method) { m.Suspended, m.Stopped = true, true },
	} {
		m := all
		change(&m)
		if got := methodReason(m); got != want {
			t.Errorf("%+v: %q, want %q", m, got, want)
		}
	}
}
