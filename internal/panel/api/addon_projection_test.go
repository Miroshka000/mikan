package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/logbuf"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// Who is hidden from an addon goes by the scope of the operation: pii of users:read opens no names in
// the operations of another scope, and a scope whose own classes show the subscriber needs none.
func TestAddonHidesPeopleByTheScopeOfTheCall(t *testing.T) {
	for _, c := range []struct {
		op                  string
		hidden, hiddenByPII bool // without pii of users:read, and with it
	}{
		{"list-users", true, false},
		{"batch-get-users", true, false},
		{"get-filters", true, true},
		{"node-clients", false, false},
		{"user-app-reports", false, false},
		{"get-app-report", false, false},
		{"user-sub-preview", false, false},
	} {
		mark, ok := addonauth.MarkOf(c.op)
		if !ok || mark.Scope == "" {
			t.Fatalf("%s has no scope in the contract", c.op)
		}
		for pii, want := range map[bool]bool{false: c.hidden, true: c.hiddenByPII} {
			grant := addonauth.Grant{mark.Scope: {}}
			if pii {
				grant[scopeUsersRead] = addonauth.Permission{Fields: []addonauth.FieldClass{addonauth.ClassPII}}
			}
			ctx := v3auth.WithPrincipal(context.Background(), v3auth.Principal{Scope: mark.Scope, Grant: grant})
			if got := hidesPeople(ctx); got != want {
				t.Errorf("%s under %s, users:read with pii %v: hidden %v, want %v", c.op, mark.Scope, pii, got, want)
			}
		}
	}
}

// officialWith makes the installation an official one with a grant of scopes, each for its selector.
func (w *v3World) officialWith(scopes map[string]addonauth.Selector) {
	w.t.Helper()
	// Official is getmikan/* of the catalog alone (§2.1, §2.5).
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/' || iid, tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
	permissions := map[string]v3store.StoredPermission{}
	for scope, selector := range scopes {
		permissions[scope] = v3store.StoredPermission{Objects: []addonauth.Selector{selector}}
	}
	w.grant(permissions, nil)
}

// An addon reads a report without the links and keys in its words, gets the logs only where its
// users.link:read covers the subscription, and leaves the report unread for the admin, who gets it whole.
func TestAddonReadsAnAppReport(t *testing.T) {
	w := newV3World(t)
	user, other := w.addUser("ann"), w.addUser("bob")
	w.own(v3auth.ResourceUser, other)
	const words, logs = "не работает https://sub.example/s/abc и vless://id@node.example:443 ключ mk_abcdefghijklmnop0123", "GET https://sub.example/s/ 403"
	report := func(user int64) string {
		id, err := w.st.Q.AddAppReport(context.Background(), db.AddAppReportParams{UserID: user, At: w.now().Unix(), App: "mikan/1.5.0", Text: words, Logs: logs})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("/api/v1/app-reports/%d", id)
	}
	anns, bobs := report(user), report(other)
	const detail = "traffic.detail:read"
	for name, c := range map[string]struct {
		path   string
		grant  map[string]addonauth.Selector
		opened bool
	}{
		"no link":                 {anns, map[string]addonauth.Selector{detail: addonauth.SelectorAll}, false},
		"the link of all":         {anns, map[string]addonauth.Selector{detail: addonauth.SelectorAll, scopeUsersLink: addonauth.SelectorAll}, true},
		"the link of its own":     {bobs, map[string]addonauth.Selector{detail: addonauth.SelectorAll, scopeUsersLink: addonauth.SelectorOwn}, true},
		"the link of another one": {anns, map[string]addonauth.Selector{detail: addonauth.SelectorAll, scopeUsersLink: addonauth.SelectorOwn}, false},
	} {
		w.officialWith(c.grant)
		got := w.addon(http.MethodGet, c.path, "")
		expect(t, name, got, http.StatusOK, "")
		var view struct{ Text, Logs string }
		if err := json.Unmarshal([]byte(got.body), &view); err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"sub.example", "node.example", "mk_abc"} {
			if strings.Contains(view.Text, private) {
				t.Errorf("%s: the words hold %s: %s", name, private, view.Text)
			}
		}
		if !strings.HasPrefix(view.Text, "не работает "+logbuf.Mark) {
			t.Errorf("%s: the words are %q", name, view.Text)
		}
		if want := map[bool]string{true: logs}[c.opened]; view.Logs != want {
			t.Errorf("%s: the logs are %q, want %q", name, view.Logs, want)
		}
	}
	list := w.addon(http.MethodGet, fmt.Sprintf("/api/v1/users/%d/app-reports", user), "")
	if expect(t, "the list", list, http.StatusOK, ""); strings.Contains(list.body, "sub.example") {
		t.Errorf("the list holds the link: %s", list.body)
	}
	if n := w.count(`SELECT COUNT(*) FROM app_reports WHERE seen_at IS NOT NULL`); n != 0 {
		t.Errorf("the addon marked %d reports read", n)
	}
	var whole AppReportView
	if err := json.Unmarshal([]byte(w.admin(http.MethodGet, anns, "").body), &whole); err != nil || whole.Text != words || whole.Logs != logs || !whole.Seen {
		t.Errorf("the admin reads %+v, %v", whole, err)
	}
}

// The preview is of users.link:read: it asks for no users:read besides.
func TestAddonPreviewNeedsNoUsersRead(t *testing.T) {
	ctx := v3auth.WithPrincipal(context.Background(), v3auth.Principal{Scope: scopeUsersLink, Grant: addonauth.Grant{scopeUsersLink: {}}})
	// The handler goes past the people to a panel without subscriptions served.
	if status, m := statusOf(t, second((&handlers{}).userSubPreview(ctx, &subPreviewInput{ID: 1}))); status != http.StatusNotFound {
		t.Errorf("the preview: %d %s", status, m.Detail)
	}
}

func second[T any](_ T, err error) error { return err }

// A subscription names its account by the installation's handle, a device and its ban by one handle of the device; the admin and a key get the HWID and no handle.
func TestAddonGetsHandlesOfAccountsAndDevices(t *testing.T) {
	w := newV3World(t)
	const tgID, hwid = 555, "phone-0123456789"
	linked, plain := w.linkSubscription("ann", tgID, 0), w.addUser("bob")
	u, err := w.st.Q.GetUser(context.Background(), linked)
	if err != nil {
		t.Fatal(err)
	}
	devices := domain.NewDevices(w.st, domain.NewPool(w.st, w.now), noChanges{}, w.now)
	if _, err := devices.Bind(context.Background(), u, domain.DeviceInfo{HWID: hwid}, false); err != nil {
		t.Fatal(err)
	}
	w.exec(`INSERT INTO device_bans (user_id, hwid, label, banned_at) VALUES ($1, $2, 'Tablet', $3)`, linked, hwid, w.now().Unix())
	w.officialWith(map[string]addonauth.Selector{scopeUsersRead: addonauth.SelectorAll, "devices:read": addonauth.SelectorAll})

	card := fmt.Sprintf("/api/v1/users/%d", linked)
	account := regexp.MustCompile(`"account":"(acc_[A-Z2-7]{20})"`)
	device := regexp.MustCompile(`"hwid":"(hwid_[A-Z2-7]{20})"`)
	read := func(path string, form *regexp.Regexp) string {
		got := w.addon(http.MethodGet, path, "")
		expect(t, path, got, http.StatusOK, "")
		found := form.FindAllStringSubmatch(got.body, -1)
		if len(found) != 1 || strings.Contains(got.body, hwid) {
			t.Fatalf("%s: %s", path, got.body)
		}
		return found[0][1]
	}
	handle := read(card, account)
	if listed := read("/api/v1/users", account); listed != handle {
		t.Errorf("the list has %s, the card %s", listed, handle)
	}
	if tg, err := v3store.NewHandles(w.st.Q).Account(context.Background(), v3IID, handle); err != nil || tg != tgID {
		t.Errorf("%s is of %d, %v", handle, tg, err)
	}
	if bound, banned := read(card+"/bound-devices", device), read(card+"/device-bans", device); bound != banned {
		t.Errorf("one device has the handles %s and %s", bound, banned)
	}
	if got := w.addon(http.MethodGet, fmt.Sprintf("/api/v1/users/%d", plain), ""); strings.Contains(got.body, `"account"`) {
		t.Errorf("a subscription of no account: %s", got.body)
	}
	w.giveOwnerCredentials()
	key := w.apiKey("full")
	for name, get := range map[string]func(path string) addonAnswer{
		"admin": w.adminGet, "key": func(path string) addonAnswer { return key(http.MethodGet, path, "") }} {
		if got := get(card); got.status != http.StatusOK || strings.Contains(got.body, `"account"`) {
			t.Errorf("%s: the card is %d %s", name, got.status, got.body)
		}
		for _, path := range []string{card + "/bound-devices", card + "/device-bans"} {
			if got := get(path); !strings.Contains(got.body, `"hwid":"`+hwid+`"`) {
				t.Errorf("%s: %s is %d %s", name, path, got.status, got.body)
			}
		}
	}
}

// A payment and a top-up name their account by the handle for an addon alone.
func TestAddonGetsHandlesOfPaymentsAndTopups(t *testing.T) {
	w := newV3World(t)
	w.exec(`INSERT INTO payments (provider, kind, status, tg_id, tariff_name, amount, currency, payload, created_at) VALUES ('stars', 'package', 'pending', 555, 'Month', 100, 'XTR', 'p-1', 1)`)
	w.exec(`INSERT INTO topups (tg_id, amount, currency, status, created_at) VALUES (555, 100, 'RUB', 'pending', 1)`)
	h := &handlers{d: Deps{Store: w.st, AddonGate: w.gate, Now: w.now}}
	addon := v3auth.WithPrincipal(context.Background(), v3auth.Principal{IID: v3IID})
	for name, ctx := range map[string]context.Context{"addon": addon, "admin": context.Background()} {
		payments, err := h.listPayments(ctx, &listPaymentsInput{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		topups, err := h.listTopups(ctx, &listTopupsInput{Before: 1 << 62, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(payments.Body.Items) != 1 || len(topups.Body.Items) != 1 {
			t.Fatalf("%s: %+v, %+v", name, payments.Body, topups.Body)
		}
		paid, topped := payments.Body.Items[0].Account, topups.Body.Items[0].Account
		if paid != topped || v3auth.IsAccountHandle(paid) != (name == "addon") {
			t.Errorf("%s: the payment is of %q, the top-up of %q", name, paid, topped)
		}
	}
}

// The handles of a page of 500 subscriptions are one read of the links and one write of the handles.
func TestAddonHandlesOfAPageAreOneQuery(t *testing.T) {
	w := newV3World(t)
	ctx := context.Background()
	w.linkSubscription("ann", 555, 0)
	w.exec(`INSERT INTO users (name, sub_token, period_start, created_at, updated_at) SELECT 'u' || i, 'token-' || i, 1, 1, 1 FROM generate_series(1, 499) i`)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) SELECT id, 1000 + id, 1 FROM users ON CONFLICT DO NOTHING`)
	traced, trace, err := storetest.WithTrace(ctx, w.st)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	h := &handlers{d: Deps{Store: traced, AddonGate: &AddonGate{Handles: v3store.NewHandles(traced.Q)}}}
	ids := make([]int64, 0, 500)
	users, err := w.st.Q.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		ids = append(ids, u.ID)
	}
	accounts, err := h.accountsOfUsers(v3auth.WithPrincipal(ctx, v3auth.Principal{IID: v3IID}), ids)
	if err != nil || len(accounts) != 500 {
		t.Fatalf("%d handles, %v", len(accounts), err)
	}
	_, statements := trace.Take()
	var names []string
	for _, s := range statements {
		names = append(names, s.Name)
	}
	if want := []string{"TgLinksOfUsers", "GetAddonHandleKey", "MakeAddonHandleKey", "AddAddonAccountRefs"}; !slices.Equal(names, want) {
		t.Errorf("a page takes %v, want %v", names, want)
	}
}
