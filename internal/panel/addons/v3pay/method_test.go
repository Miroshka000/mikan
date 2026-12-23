package v3pay

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/store/db"
)

// A payment method is an adapter of the catalog, told by its manifest alone: neither an addon of
// another source nor an official one of another kind is one.
func TestMethodsAreTheAdaptersOfTheCatalog(t *testing.T) {
	w := newWorld(t)
	w.yookassa()
	v3paytest.Install(t, w.st, "platega")
	w.exec(`UPDATE addon_grants_v3 SET payment_provider = false WHERE iid = 'platega'`)
	w.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT 'shop', 'local/shop', 'local', 3, '1.0.0', 'sha256:a', sha256, 'local', 'running', 1, 1 FROM addon_manifests LIMIT 1`)
	w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, payment_provider, approved_at)
		SELECT 'shop', 'current', 1, 'active', 'sha256:a', sha256, repeat('c', 64), true, 1 FROM addon_manifests LIMIT 1`)
	w.run("yookassa", `{}`)

	methods, err := w.pay.Methods(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(methods) != 1 {
		t.Fatalf("%d methods, want YooKassa alone: %+v", len(methods), methods)
	}
	got := methods[0]
	if !strings.HasPrefix(got.Help["en"], "The shop ID and the secret key") {
		t.Errorf("help: %q", got.Help)
	}
	got.Help = nil
	want := Method{IID: "yookassa", Version: "3.0.0", Name: map[string]string{"ru": "ЮKassa", "en": "YooKassa"},
		Currencies: []string{"RUB"}, Capabilities: []string{"webhook", "refund", "receipt_email"}, CheckoutHosts: []string{"yoomoney.ru"},
		State: v3auth.InstallRunning, Enabled: true, Live: true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
	for _, iid := range []string{"platega", "shop", "nobody", ""} {
		if _, ok := w.method(iid); ok {
			t.Errorf("%q is a payment method", iid)
		}
	}
}

// Whatever a method lacks keeps it from the buyers, and its card says what.
func TestMethodIsReadyWithAllItNeeds(t *testing.T) {
	stopped := func(w *world) {
		w.host.Run("yookassa", v3store.HostRuntime{Epoch: 1, RunningDigest: v3paytest.Digest, Stopped: true}, "", "")
	}
	tests := []struct {
		name     string
		change   func(w *world)
		currency string
		is       func(m Method) bool // what the card shows
	}{
		{name: "switched off", change: func(w *world) { w.exec(`UPDATE addon_settings_v3 SET enabled = false`) }, is: func(m Method) bool { return !m.Enabled }},
		{name: "another currency", currency: "USD", is: func(Method) bool { return true }},
		{name: "suspended", change: func(w *world) {
			w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`)
		}, is: func(m Method) bool { return m.Suspended }},
		{name: "stopped", change: func(w *world) { w.exec(`UPDATE addon_installs SET state = 'stopped'`) }, is: func(m Method) bool { return m.Stopped }},
		{name: "keeps crashing", change: func(w *world) { w.exec(`UPDATE addon_installs SET state = 'crashloop'`) }, is: func(m Method) bool { return m.Stopped }},
		{name: "stopped by the host", change: stopped, is: func(m Method) bool { return m.Stopped }},
		{name: "no required setting", change: func(w *world) { w.exec(`UPDATE addon_settings_v3 SET values = '{"receipt_vat_code": "1"}'`) },
			is: func(m Method) bool { return slices.Equal(m.Missing, []string{"shop_id"}) }},
		{name: "a setting the form no longer takes", change: func(w *world) { w.exec(`UPDATE addon_settings_v3 SET values = '{"shop_id": "shop"}'`) },
			is: func(m Method) bool { return slices.Equal(m.Missing, []string{"shop_id"}) }},
		{name: "no key", change: func(w *world) { w.exec(`DELETE FROM addon_secrets`) },
			is: func(m Method) bool { return slices.Equal(m.Missing, []string{"secret_key"}) && m.Reenter == nil }},
		{name: "a key of another master key", change: func(w *world) { w.withKey(strings.Repeat("0b", 32)) },
			is: func(m Method) bool {
				return slices.Equal(m.Missing, []string{"secret_key"}) && slices.Equal(m.Reenter, []string{"secret_key"})
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.yookassa()
			adapter := w.run("yookassa", `{}`)
			if m, _ := w.method("yookassa"); !m.Ready("RUB") {
				t.Fatalf("not ready with all it needs: %+v", m)
			}
			if tt.change != nil {
				tt.change(w)
			}
			currency := tt.currency
			if currency == "" {
				currency = "RUB"
			}
			if m, ok := w.method("yookassa"); !ok || m.Ready(currency) || !tt.is(m) {
				t.Errorf("%t, ready %t: %+v", ok, m.Ready(currency), m)
			}
			adapter.Stop()
			if m, _ := w.method("yookassa"); m.Live {
				t.Error("live with no poll")
			}
		})
	}
	t.Run("removed", func(t *testing.T) {
		w := newWorld(t)
		w.yookassa()
		w.exec(`UPDATE addon_installs SET state = 'removed', removed_at = 1`)
		if m, ok := w.method("yookassa"); ok {
			t.Errorf("still a method: %+v", m)
		}
	})
}

// The list takes two queries whatever the number of the methods.
func TestMethodsAreReadAtOnce(t *testing.T) {
	w := newWorld(t)
	w.yookassa()
	w.platega()
	w.tribute()
	counted := &countingDB{DBTX: w.st.DB}
	pay := w.over(db.New(counted))
	methods, err := pay.Methods(t.Context())
	if err != nil || len(methods) != 3 {
		t.Fatalf("%d methods, %v", len(methods), err)
	}
	if counted.queries != 2 {
		t.Errorf("%d queries for %d methods, want 2", counted.queries, len(methods))
	}
}

type countingDB struct {
	db.DBTX
	queries int
}

func (c *countingDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.queries++
	return c.DBTX.QueryContext(ctx, query, args...)
}

// The switch is no save of the form: its rev stays. There is nothing to switch on before the first
// save, and nothing to switch off either.
func TestSetEnabled(t *testing.T) {
	w := newWorld(t)
	v3paytest.Install(t, w.st, "yookassa")
	if err := SetEnabled(t.Context(), w.st.Q, "yookassa", true); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("on with nothing saved: %v", err)
	}
	if err := SetEnabled(t.Context(), w.st.Q, "yookassa", false); err != nil {
		t.Errorf("off with nothing saved: %v", err)
	}
	v3paytest.Save(t, w.st, "yookassa", `{}`, false)
	for _, on := range []bool{true, false} {
		if err := SetEnabled(t.Context(), w.st.Q, "yookassa", on); err != nil {
			t.Fatal(err)
		}
		var rev int
		if err := w.st.DB.QueryRow(`SELECT rev FROM addon_settings_v3`).Scan(&rev); err != nil {
			t.Fatal(err)
		}
		if m, _ := w.method("yookassa"); m.Enabled != on || rev != 1 {
			t.Errorf("enabled %t of rev %d, want %t of rev 1", m.Enabled, rev, on)
		}
	}
}
