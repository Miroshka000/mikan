package v3migrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// settingsWorld is a panel that adapters of v1 left their settings in.
type settingsWorld struct {
	t       *testing.T
	st      *store.Store
	secrets *v3secrets.Service
}

func settingsNow() time.Time { return time.Unix(1_800_000_000, 0) }

func newSettingsWorld(t *testing.T) *settingsWorld {
	t.Helper()
	st, err := storetest.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return settingsWorldOn(t, st)
}

func settingsWorldOn(t *testing.T, st *store.Store) *settingsWorld {
	t.Helper()
	keys, err := v3secrets.NewKeyring(strings.Repeat("0a", 32))
	if err != nil {
		t.Fatal(err)
	}
	return &settingsWorld{t: t, st: st, secrets: v3secrets.NewService(keys, v3store.NewSecrets(st.Q, settingsNow))}
}

func (w *settingsWorld) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

// text is the one value of a query, "none" for no row.
func (w *settingsWorld) text(query string, args ...any) string {
	w.t.Helper()
	var text string
	err := w.st.DB.QueryRowContext(context.Background(), query, args...).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "none"
	}
	if err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	return text
}

// saved has the panel keep raw as the settings of the adapter id of v1.
func (w *settingsWorld) saved(id, raw string) {
	w.t.Helper()
	w.exec(`INSERT INTO settings (key, value) VALUES ('addon.' || $1::TEXT, $2)`, id, raw)
}

func (w *settingsWorld) kept(id string) string {
	return w.text(`SELECT value FROM settings WHERE key = 'addon.' || $1::TEXT`, id)
}

// move moves the settings of id in a transaction of their own.
func (w *settingsWorld) move(id string) (MovedSettings, error) {
	var moved MovedSettings
	err := w.st.Tx(w.t.Context(), func(q *db.Queries) error {
		var err error
		moved, err = NewAdapterSettings(w.secrets, settingsNow).Move(w.t.Context(), q, id)
		return err
	})
	return moved, err
}

func (w *settingsWorld) mustMove(id string) MovedSettings {
	w.t.Helper()
	moved, err := w.move(id)
	if err != nil {
		w.t.Fatalf("move the settings of %s: %v", id, err)
	}
	return moved
}

// written is all a move of the settings of id writes, by table.
func (w *settingsWorld) written(id string) string {
	return w.text(`SELECT concat_ws(' ', (SELECT count(*) FROM addon_settings_v3 WHERE iid = $1), (SELECT count(*) FROM addon_secrets WHERE iid = $1),
		(SELECT count(*) FROM addon_found_credentials WHERE iid = $1), (SELECT count(*) FROM audit_log WHERE target_id = $1))`, id)
}

// Each adapter gets all the admin had set for it, whether or not it was on, its keys sealed; and what v1
// had is gone with the commit, once.
func TestMoveTheSettingsOfEachAdapter(t *testing.T) {
	w := newSettingsWorld(t)
	filled := map[string]map[string]any{
		"cardlink":  {"api_token": "api-token-of-cardlink", "shop_id": "shop_1", "method": "SBP", "payer_pays_commission": true},
		"cryptobot": {"token": cryptoPayToken, "testnet": false},
		"platega":   {"merchant_id": "5b0c6f0e-2d4a-4f7e-9c3b-8a1d2e3f4a5b", "secret": "merchant-key-of-platega", "method": "11"},
		"rollypay":  {"api_key": "api-key-of-rollypay", "signing_secret": rollyPaySecret, "method": "crypto", "test": true},
		"tribute":   {"api_key": "api-key-of-tribute", "products": "12, 34"},
		"yookassa":  {"shop_id": "500100", "secret_key": "test_shop-key-of-yookassa", "receipt_vat_code": "7"},
	}
	for i, id := range slices.Sorted(maps.Keys(filled)) {
		values, on := filled[id], i%2 == 0
		adapter, _ := officialAdapter(id)
		for _, f := range infoV1(t, id).Settings {
			if _, ok := values[f.Key]; !ok {
				t.Fatalf("the test says nothing of %s of %s", f.Key, id)
			}
		}
		raw, err := json.Marshal(billing.AddonConfig{Enabled: on, Values: values})
		if err != nil {
			t.Fatal(err)
		}
		v3paytest.Install(t, w.st, id)
		w.saved(id, string(raw))
		if moved := w.mustMove(id); len(moved.Warnings) > 0 {
			t.Errorf("%s: %+v", id, moved.Warnings)
		}
		form, secrets := maps.Clone(values), map[string]string{}
		for _, name := range adapter.Secrets {
			secrets[name], _ = values[name].(string)
			delete(form, name)
		}
		want, _ := json.Marshal(form)
		if got := w.text(`SELECT concat_ws(' ', values = $2::TEXT::JSONB, enabled, verified, rev, grant_rev, updated_by) FROM addon_settings_v3 WHERE iid = $1`, id, string(want)); got != fmt.Sprintf("%s unchecked 1 1", map[bool]string{true: "t t", false: "t f"}[on]) {
			t.Errorf("%s: the form is %s", id, got)
		}
		names := slices.Sorted(maps.Keys(secrets))
		opened, err := w.secrets.Values(t.Context(), id, names, v3paytest.Secrets(t, id))
		if err != nil {
			t.Fatal(err)
		}
		for i, name := range names {
			if opened[i] != secrets[name] {
				t.Errorf("%s: %s is another", id, name)
			}
		}
		if w.kept(id) != "none" {
			t.Errorf("%s: the keys are still in the open", id)
		}
		before := w.written(id)
		if moved := w.mustMove(id); moved.was != "" || w.written(id) != before {
			t.Errorf("%s: moved again: %s, was %s", id, w.written(id), before)
		}
	}
}

// CryptoBot has nothing but its key to save, and a transaction that runs again writes once.
func TestMoveOnceHoweverOftenTheTransactionRuns(t *testing.T) {
	w := newSettingsWorld(t)
	v3paytest.Install(t, w.st, "cryptobot")
	raw := `{"enabled":true,"values":{"token":"` + cryptoPayToken + `"}}`
	w.saved("cryptobot", raw)
	var moved MovedSettings
	runs := 0
	err := w.st.Tx(t.Context(), func(q *db.Queries) error {
		var err error
		if moved, err = NewAdapterSettings(w.secrets, settingsNow).Move(t.Context(), q, "cryptobot"); err != nil {
			return err
		}
		if runs++; runs == 1 {
			return &pgconn.PgError{Code: "40001"}
		}
		return nil
	})
	if err != nil || runs != 2 || w.written("cryptobot") != "1 1 0 3" {
		t.Fatalf("%v after %d runs: %s", err, runs, w.written("cryptobot"))
	}
	if got := w.text(`SELECT concat_ws(' ', values, enabled) FROM addon_settings_v3`); got != "{} t" {
		t.Errorf("the form is %s", got)
	}
	if got := w.text(`SELECT string_agg(action, ' ' ORDER BY id) FROM audit_log`); got != "addon.settings_saved addon.payment_enabled addon.secret_set" {
		t.Errorf("the journal has %s", got)
	}
	if text := fmt.Sprintf("%v %+v %#v", moved, moved, moved); strings.Contains(text, "123456") {
		t.Errorf("the key is printed: %s", text)
	}

	// The host does not take the installation: the keys go back where they were.
	if err := w.st.Tx(t.Context(), func(q *db.Queries) error {
		if err := q.DeleteAddonInstallData(t.Context(), "cryptobot"); err != nil {
			return err
		}
		return moved.PutBack(t.Context(), q)
	}); err != nil || w.kept("cryptobot") != raw {
		t.Errorf("%v: put back %t", err, w.kept("cryptobot") == raw)
	}
}

// A move that is refused, or that finds what it cannot read, leaves the setting whole, and says nothing
// of what is in it.
func TestMoveLeavesTheKeysWhereItCannotMoveThem(t *testing.T) {
	const key = "Qv8_shop-key"
	const readable = `{"enabled": true, "values": {"shop_id": "500100", "secret_key": "` + key + `"}}`
	for name, tc := range map[string]struct {
		raw     string
		keyless bool
		refused error
	}{
		"no master key":     {raw: readable, keyless: true, refused: v3secrets.ErrUnavailable},
		"cut short":         {raw: readable[:len(readable)-4]},
		"more than JSON":    {raw: readable + key},
		"of another make":   {raw: `{"enabled": "` + key + `", "values": {}}`},
		"values are a text": {raw: `{"enabled": true, "values": "` + key + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSettingsWorld(t)
			v3paytest.Install(t, w.st, "yookassa")
			w.saved("yookassa", tc.raw)
			if tc.keyless {
				w.secrets = v3secrets.NewService(nil, v3store.NewSecrets(w.st.Q, settingsNow))
			}
			moved, err := w.move("yookassa")
			if !errors.Is(err, tc.refused) || err != nil && strings.Contains(err.Error(), "Qv8") {
				t.Errorf("%v, want %v", err, tc.refused)
			}
			if unread := slices.Equal(moved.Warnings, []Warning{{Code: WarnSettingsUnreadable}}); unread == (tc.refused != nil) {
				t.Errorf("warnings %+v", moved.Warnings)
			}
			if w.kept("yookassa") != tc.raw || w.written("yookassa") != "0 0 0 0" {
				t.Errorf("kept as it was: %t, written %s", w.kept("yookassa") == tc.raw, w.written("yookassa"))
			}
		})
	}
}

// A credential of the panel's goes to no addon, a key of the provider's in the shape of one does; the
// admin is told of the panel's.
func TestMoveKeepsThePanelsCredentials(t *testing.T) {
	w := newSettingsWorld(t)
	botToken, apiKey := "987654321:AA"+strings.Repeat("zQ4", 11), "mk_"+secure.Token(40)
	w.exec(`INSERT INTO settings (key, value) VALUES ('tg_token', to_json($1::TEXT)::TEXT)`, botToken)
	w.exec(`INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'root', 'x', 1)`)
	w.exec(`INSERT INTO api_keys (admin_id, name, prefix, hash, scope, created_at) VALUES (1, 'shop', $1, $2, 'full', 1)`, apiKey[:10], secure.SHA256Hex(apiKey))
	v3paytest.Install(t, w.st, "cryptobot")
	w.saved("cryptobot", `{"enabled": true, "values": {"token": "`+botToken+`"}}`)
	v3paytest.Install(t, w.st, "rollypay")
	w.saved("rollypay", `{"enabled": true, "values": {"api_key": "`+apiKey+`", "signing_secret": "`+rollyPaySecret+`"}}`)

	// Moved, put back as the host refuses the installation, and moved again: it is found once.
	if err := w.st.Tx(t.Context(), func(q *db.Queries) error {
		moved, err := NewAdapterSettings(w.secrets, settingsNow).Move(t.Context(), q, "rollypay")
		if err != nil {
			return err
		}
		if err := q.DeleteAddonInstallData(t.Context(), "rollypay"); err != nil {
			return err
		}
		return moved.PutBack(t.Context(), q)
	}); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM audit_log`)
	w.exec(`DELETE FROM addon_installs WHERE iid = 'rollypay'`)
	v3paytest.Install(t, w.st, "rollypay")

	for id, want := range map[string]struct{ secret, names, found string }{
		"cryptobot": {"token", "none", "settings bot_token   1 "},
		"rollypay":  {"api_key", "signing_secret", "settings api_key " + apiKey[:10] + " shop 1 pending"},
	} {
		if moved := w.mustMove(id); !slices.Equal(moved.Warnings, []Warning{{WarnSecretNotMoved, want.secret, reasonCredential}}) {
			t.Errorf("%s: warnings %+v", id, moved.Warnings)
		}
		if got := w.text(`SELECT COALESCE(string_agg(name, ' '), 'none') FROM addon_secrets WHERE iid = $1`, id); got != want.names {
			t.Errorf("%s has the secrets %s", id, got)
		}
		if got := w.text(`SELECT concat_ws(' ', source, kind, key_prefix, key_name, count, decision) FROM addon_found_credentials WHERE iid = $1`, id); got != want.found {
			t.Errorf("%s: found %q, want %q", id, got, want.found)
		}
		if w.kept(id) != "none" {
			t.Errorf("%s: what was found is still there", id)
		}
	}
	if n := w.text(`SELECT count(*) FROM audit_log WHERE action = 'credential.found' AND strpos(details, $1) = 0`, apiKey[3:]); n != "2" {
		t.Errorf("%s lines of what was found", n)
	}
}

// The keys go to mikan's own adapter of the id alone, and never over what the admin has saved since.
func TestMoveIntoNoOtherInstallation(t *testing.T) {
	const raw = `{"enabled": true, "values": {"shop_id": "500100", "secret_key": "test_shop-key-of-yookassa"}}`
	for name, change := range map[string]string{
		"a community addon of the name":    `UPDATE addon_installs SET ref = 'acme/yookassa', tier = 'community', source_kind = 'registry'`,
		"another official addon":           `UPDATE addon_installs SET ref = 'getmikan/platega'`,
		"stopped with protocol 1":          `UPDATE addon_installs SET protocol = 1, state = 'stopped'`,
		"removed":                          `UPDATE addon_installs SET state = 'removed', removed_at = 1`,
		"filled in by the admin meanwhile": `INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, updated_at) VALUES ('yookassa', 3, '{}', 1, 'ok', 1)`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newSettingsWorld(t)
			v3paytest.Install(t, w.st, "yookassa")
			w.saved("yookassa", raw)
			w.exec(change)
			before := w.written("yookassa")
			if moved := w.mustMove("yookassa"); moved.Warnings != nil || w.kept("yookassa") != raw || w.written("yookassa") != before {
				t.Errorf("%+v, written %s, was %s", moved.Warnings, w.written("yookassa"), before)
			}
		})
	}
}
