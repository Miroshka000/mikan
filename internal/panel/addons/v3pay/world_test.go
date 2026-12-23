package v3pay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// panelStore is the one database of the tests, which run one after another.
var panelStore *store.Store

func TestMain(m *testing.M) {
	code, err := runWithStore(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, "v3pay tests:", err)
		code = 1
	}
	os.Exit(code)
}

func runWithStore(m *testing.M) (code int, err error) {
	dir, err := os.MkdirTemp("", "v3pay")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	if panelStore, err = storetest.Open(context.Background(), dir); err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, panelStore.Close()) }()
	return m.Run(), nil
}

// world is a panel with the payment adapters a test installs.
type world struct {
	t       *testing.T
	st      *store.Store
	host    *v3store.HostTable
	inbox   *inbox.Dispatcher
	keys    *v3secrets.Keyring
	secrets *v3secrets.Service
	pay     *Service
}

var start = time.Unix(1_800_000_000, 0)

func now() time.Time { return start }

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, st: panelStore, host: v3store.NewHostTable(), inbox: v3paytest.NewInbox()}
	for _, table := range []string{"addon_installs", "addon_manifests", "addon_migrations", "addon_migration_runs", "settings"} {
		w.exec(`DELETE FROM ` + table)
	}
	w.withKey(strings.Repeat("0a", 32))
	return w
}

// withKey has the panel run anew with the master key of digits.
func (w *world) withKey(digits string) {
	w.t.Helper()
	keys, err := v3secrets.NewKeyring(digits)
	if err != nil {
		w.t.Fatal(err)
	}
	w.keys = keys
	w.secrets = v3secrets.NewService(keys, v3store.NewSecrets(w.st.Q, now))
	w.pay = w.over(w.st.Q)
}

// over is the service of the world reading through q.
func (w *world) over(q *db.Queries) *Service {
	return New(Deps{Store: v3store.NewPayments(q, w.host), Tx: w.st.Tx, Secrets: v3secrets.NewService(w.keys, v3store.NewSecrets(q, now)),
		Inbox: w.inbox, Log: slog.New(slog.DiscardHandler), Now: now})
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

// secret enters the value of a secret of iid.
func (w *world) secret(iid, name, value string) {
	w.t.Helper()
	if err := w.secrets.Put(context.Background(), w.st.Q, iid, map[string]string{name: value}, v3paytest.Secrets(w.t, iid), 0); err != nil {
		w.t.Fatal(err)
	}
}

// The keys of the adapters of the tests, none of them anybody's.
const (
	shopKey     = "test_shop-key-of-yookassa"
	merchantKey = "merchant-key-of-platega"
	tributeKey  = "api-key-of-tribute"
)

// yookassa is the adapter of YooKassa with all it needs, switched on. Nobody polls for it yet.
func (w *world) yookassa() {
	w.t.Helper()
	v3paytest.Install(w.t, w.st, "yookassa")
	v3paytest.Save(w.t, w.st, "yookassa", `{"shop_id": "500100"}`, true)
	w.secret("yookassa", "secret_key", shopKey)
}

func (w *world) platega() {
	w.t.Helper()
	v3paytest.Install(w.t, w.st, "platega")
	v3paytest.Save(w.t, w.st, "platega", `{"merchant_id": "5b0c6f0e-2d4a-4f7e-9c3b-8a1d2e3f4a5b"}`, true)
	w.secret("platega", "secret", merchantKey)
}

func (w *world) tribute() {
	w.t.Helper()
	v3paytest.Install(w.t, w.st, "tribute")
	v3paytest.Save(w.t, w.st, "tribute", `{}`, true)
	w.secret("tribute", "api_key", tributeKey)
}

// run has the adapter iid answer every item with result.
func (w *world) run(iid, result string) *v3paytest.Adapter {
	w.t.Helper()
	return v3paytest.Run(w.t, w.inbox, iid, func(string, json.RawMessage) (inbox.Answer, bool) {
		return v3paytest.OK(json.RawMessage(result)), true
	})
}

func (w *world) method(iid string) (Method, bool) {
	w.t.Helper()
	m, ok, err := w.pay.Method(w.t.Context(), iid)
	if err != nil {
		w.t.Fatal(err)
	}
	return m, ok
}

// wantError fails the test unless err is an *Error of code.
func wantError(t *testing.T, err error, code string, retry bool) {
	t.Helper()
	var failed *Error
	if !errors.As(err, &failed) || failed.Code != code || failed.Retry != retry {
		t.Errorf("%v, want %s with retry %t", err, code, retry)
	}
}
