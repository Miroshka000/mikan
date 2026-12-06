package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/panel/subsrc"
	"mikan/internal/panel/tgate"
)

// The state mikan's own app shows: the term, the traffic with its packages, the plan, the bound
// devices with the asking one marked and the unbind rules, only for an app of mikan's, twenty
// times a minute for a subscription.
func TestAppStateOfABoundSubscription(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(h.st.Q)
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyPanelPort: 21355, settings.KeyBrand: "Mikan VPN"} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	clock := func() time.Time { return h.now }
	tariffs, err := h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	users := domain.NewUsers(h.st, domain.NewPool(h.st, clock), noChanges{}, clock)
	u, err := users.Create(ctx, domain.CreateInput{Name: "Ivan", TariffID: tariffs[1].ID}) // 150 GiB, 3 devices, a traffic period
	if err != nil {
		t.Fatal(err)
	}
	sub := "/" + subPath + "/" + u.SubToken
	for hwid, model := range map[string]string{"phone-0123456789": "Pixel 9", "laptop-0123456789": "ThinkPad"} {
		hdr := map[string]string{"User-Agent": "Happ/3.4.1", "X-Hwid": hwid, "X-Device-Os": "Android", "X-Device-Model": model}
		if resp, _ := h.do(http.MethodGet, sub+"?format=uri", nil, hdr); resp.StatusCode != http.StatusOK {
			t.Fatalf("binding %s: %d", hwid, resp.StatusCode)
		}
	}
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	const gib = int64(1) << 30
	grants := fmt.Sprintf("/%s/api/v1/users/%d/grants", adminPath, u.ID)
	if resp, body := h.do(http.MethodPost, grants, map[string]any{"bytes": 5 * gib, "lifetime": "used"}, map[string]string{"X-CSRF-Token": h.csrf}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("a traffic package: %d %s", resp.StatusCode, body)
	}
	if _, err := h.st.DB.ExecContext(ctx, "UPDATE users SET used_up = $1, used_down = $2 WHERE id = $3", gib, 2*gib, u.ID); err != nil {
		t.Fatal(err)
	}
	if u, err = h.st.Q.GetUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	phone := map[string]string{"X-Mikan-App": "mikan/1.5.0", "X-Hwid": "phone-0123456789"}
	state := func(hdr map[string]string) (*http.Response, []byte, subsrc.AppState) {
		t.Helper()
		resp, body := h.do(http.MethodGet, sub+"/app/state", nil, hdr)
		var out subsrc.AppState
		if resp.StatusCode == http.StatusOK && json.Unmarshal(body, &out) != nil {
			t.Fatalf("state: %s", body)
		}
		return resp, body, out
	}

	// No app of mikan's, or one a browser sends from another site: the ordinary 404.
	for _, hdr := range []map[string]string{{"X-Hwid": "phone-0123456789"}, {"X-Mikan-App": "happ/3.4.1"}, {"X-Mikan-App": "mikan/1.5.0", "Sec-Fetch-Site": "cross-site"}} {
		if resp, body, _ := state(hdr); resp.StatusCode != http.StatusNotFound || string(body) != "404 Not Found\n" {
			t.Errorf("%v: %d %q", hdr, resp.StatusCode, body)
		}
	}
	if resp, _ := h.do(http.MethodGet, "/"+subPath+"/"+strings.Repeat("z", 24)+"/app/state", nil, phone); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown token: %d", resp.StatusCode)
	}

	resp, body, got := state(phone)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("state: %d %v %s", resp.StatusCode, resp.Header, body)
	}
	resets, _ := domain.NextReset(u, h.now)
	if got.Name != "Ivan" || got.Brand != "Mikan VPN" || got.State != "active" || got.ExpiresAt == nil || !got.ExpiresAt.Equal(store.Time(u.ExpiresAt.Int64)) ||
		got.ResetsAt == nil || !got.ResetsAt.Equal(resets) || got.Plan == nil || *got.Plan != (subsrc.AppPlan{ID: tariffs[1].ID, Name: tariffs[1].Name}) || got.Speed != 0 || !got.Reports {
		t.Errorf("the subscription: %s", body)
	}
	limit := 150 * gib
	if want := (subsrc.AppTraffic{Up: gib, Down: 2 * gib, Limit: &limit, Extra: 5 * gib, Left: limit - 3*gib + 5*gib}); !reflect.DeepEqual(got.Traffic, want) {
		t.Errorf("traffic %+v, want %+v", got.Traffic, want)
	}
	devices, mine := got.Devices, 0
	for _, d := range devices.List {
		if d.This {
			mine++
			if d.Model != "Pixel 9" || d.OS != "Android" || d.Shared {
				t.Errorf("the asking device: %+v", d)
			}
		}
	}
	if !devices.Binding || devices.Limit != 3 || devices.Mode != "bound" || len(devices.List) != 2 || mine != 1 || strings.Contains(string(body), "phone-0123456789") {
		t.Errorf("devices: %s", body)
	}
	if want := (subsrc.AppUnbind{Limit: 1, Days: 1, Left: 1, ReturnHours: 24}); !reflect.DeepEqual(devices.Unbind, want) {
		t.Errorf("unbind rules %+v, want %+v", devices.Unbind, want)
	}
	if got.Balance != nil || got.Renew != nil || got.PaymentAccess != nil {
		t.Errorf("nothing on sale, no support link: %s", body)
	}

	// With binding off the devices mean nothing: none listed, and only the admin unbinds.
	if err := settings.Set(ctx, set, settings.KeyDeviceBinding, false); err != nil {
		t.Fatal(err)
	}
	if _, body, _ := state(phone); !strings.Contains(string(body), `"devices":{"binding":false,"limit":3,"mode":"bound","list":[],"unbind":{"off":true,"limit":0,"days":0,"left":0,"return_hours":0}}`) {
		t.Errorf("binding off: %s", body)
	}

	// Twenty requests a minute for a subscription, its devices together; another counts its own.
	other, err := users.Create(ctx, domain.CreateInput{Name: "other", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	kabosu := map[string]string{"X-Mikan-App": "kabosu/0.3.0"}
	for i := range 20 {
		if resp, body := h.do(http.MethodGet, "/"+subPath+"/"+other.SubToken+"/app/state", nil, kabosu); resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d: %d %s", i+1, resp.StatusCode, body)
		}
	}
	resp, body = h.do(http.MethodGet, "/"+subPath+"/"+other.SubToken+"/app/state", nil, kabosu)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "60" || strings.TrimSpace(string(body)) != `{"code":"too_many_requests"}` {
		t.Fatalf("the 21st in a minute: %d %v %s", resp.StatusCode, resp.Header, body)
	}
	if resp, _, _ := state(phone); resp.StatusCode != http.StatusOK {
		t.Fatalf("another subscription's count: %d", resp.StatusCode)
	}
	h.advance(time.Minute)
	if resp, _ := h.do(http.MethodGet, "/"+subPath+"/"+other.SubToken+"/app/state", nil, kabosu); resp.StatusCode != http.StatusOK {
		t.Fatalf("a minute later: %d", resp.StatusCode)
	}
}

// An expired subscription in its renewal access: the app is told what is left of it, by time
// and by traffic, while it lasts.
func TestAppStateInTheRenewalAccess(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(h.st.Q)
	if err := settings.Set(ctx, set, settings.KeyPublicHost, "203.0.113.10"); err != nil {
		t.Fatal(err)
	}
	access, err := domain.LoadPaymentAccess(ctx, set)
	if err != nil {
		t.Fatal(err)
	}
	inbounds, err := h.st.Q.ListInbounds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range inbounds {
		if access.InboundID = in.ID; access.Matches(in) {
			break
		}
		access.InboundID = 0
	}
	if access.InboundID == 0 {
		t.Fatal("no VLESS inbound")
	}
	if err := settings.Set(ctx, set, domain.KeyPaymentAccess, access); err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return h.now }
	tariffs, err := h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	users := domain.NewUsers(h.st, domain.NewPool(h.st, clock), noChanges{}, clock)
	u, err := users.Create(ctx, domain.CreateInput{Name: "payment", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	expire := func(at time.Time) {
		t.Helper()
		u.ExpiresAt = sql.NullInt64{Int64: at.Unix(), Valid: true}
		if _, err := h.st.DB.ExecContext(ctx, "UPDATE users SET expires_at = $1 WHERE id = $2", u.ExpiresAt.Int64, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	spend := func(bytes int64) {
		t.Helper()
		if err := h.st.Q.AddPaymentAccessTraffic(ctx, db.AddPaymentAccessTrafficParams{UserIds: []int64{u.ID}, ExpiredAts: []int64{u.ExpiresAt.Int64}, Bytes: []int64{bytes}}); err != nil {
			t.Fatal(err)
		}
	}
	state := func() (subsrc.AppState, string) {
		t.Helper()
		resp, body := h.do(http.MethodGet, "/"+subPath+"/"+u.SubToken+"/app/state", nil, map[string]string{"X-Mikan-App": "mikan/1.5.0"})
		var out subsrc.AppState
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &out) != nil {
			t.Fatalf("state: %d %s", resp.StatusCode, body)
		}
		return out, string(body)
	}
	if got, body := state(); got.State != "active" || got.PaymentAccess != nil {
		t.Fatalf("an active subscription: %s", body)
	}
	expire(h.now.Add(-time.Hour))
	until := store.Time(u.ExpiresAt.Int64 + int64(access.Days)*86400)
	const mib = int64(1) << 20
	if got, body := state(); got.State != "expired" || got.PaymentAccess == nil || !got.PaymentAccess.Until.Equal(until) || got.PaymentAccess.Left != int64(access.TrafficMiB)*mib {
		t.Fatalf("in the renewal access: %s", body)
	}
	spend(50 * mib)
	if got, body := state(); got.PaymentAccess == nil || got.PaymentAccess.Left != int64(access.TrafficMiB-50)*mib {
		t.Fatalf("some of its traffic spent: %s", body)
	}
	spend(int64(access.TrafficMiB-50) * mib)
	if got, body := state(); got.State != "expired" || got.PaymentAccess != nil {
		t.Fatalf("its traffic spent: %s", body)
	}
	expire(h.now.Add(-14 * 24 * time.Hour))
	if got, body := state(); got.State != "expired" || got.PaymentAccess != nil {
		t.Fatalf("past its days: %s", body)
	}
}

// Where the app sends its subscriber to renew: the web checkout on the subscription page while
// the page shows the shop and there is a tariff for it, then the bot with this subscription,
// then the support link. The balance is the linked Telegram account's, while balances are on.
func TestAppStateRenewAndBalance(t *testing.T) {
	bot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var result any = true
		switch r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:] {
		case "getMe":
			result = map[string]any{"id": 1, "is_bot": true, "username": "renew_bot", "first_name": "Renew"}
		case "getUpdates":
			result = []any{}
			time.Sleep(10 * time.Millisecond)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}))
	t.Cleanup(bot.Close)
	// A payment adapter that takes rubles: the web checkout sells through adapters only.
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer tok":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/v1/info":
			_, _ = io.WriteString(w, `{"id":"fake","protocol":1,"version":"1.0.0","name":{"en":"Fake"},"currencies":["RUB"],"settings":[]}`)
		case r.URL.Path == "/v1/check":
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(adapter.Close)
	dir := t.TempDir()
	host, _ := json.Marshal(addons.State{Adapters: map[string]addons.Installed{"fake": {Version: "1.0.0", Digest: "sha256:" + strings.Repeat("c", 64), Status: "running",
		Listen: strings.TrimPrefix(adapter.URL, "http://"), Token: "tok"}}})
	if err := os.MkdirAll(filepath.Join(dir, "addons"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "addons", "state.json"), host, 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(o *Options) { o.DataDir, o.TelegramAPI = dir, bot.URL })
	ctx := t.Context()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(h.st.Q)
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyPanelPort: 21355, tgate.KeyEnabled: true, tgate.KeyToken: tgToken} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.p.Billing.SetAddonConfig(ctx, "fake", true, addons.Settings{}); err != nil {
		t.Fatal(err)
	}
	running, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.p.Gateway.Run(running); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	for deadline := time.Now().Add(5 * time.Second); !h.p.Gateway.Status().Running; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the bot did not start")
		}
	}
	clock := func() time.Time { return h.now }
	tariffs, err := h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := domain.NewUsers(h.st, domain.NewPool(h.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "renew", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	state := func() subsrc.AppState {
		t.Helper()
		resp, body := h.do(http.MethodGet, "/"+subPath+"/"+u.SubToken+"/app/state", nil, map[string]string{"X-Mikan-App": "kabosu/0.3.0"})
		var out subsrc.AppState
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &out) != nil {
			t.Fatalf("state: %d %s", resp.StatusCode, body)
		}
		return out
	}
	const support = "https://t.me/mikan_support"
	web := "https://203.0.113.10:21355/" + subPath + "/" + u.SubToken + "#shop"
	renew := func(why, via, url string) {
		t.Helper()
		got := state().Renew
		switch {
		case via == "" && got == nil:
		case via == "" || got == nil || got.Via != via:
			t.Fatalf("%s: renew %+v, want %s", why, got, via)
		case via == subsrc.RenewTelegram && !strings.HasPrefix(got.URL, url), via != subsrc.RenewTelegram && got.URL != url:
			t.Fatalf("%s: renew at %q, want %q", why, got.URL, url)
		}
	}
	pay := func(c billing.Config) {
		t.Helper()
		if err := settings.Set(ctx, set, billing.KeyConfig, c); err != nil {
			t.Fatal(err)
		}
	}
	sell := func(stars, rub int64) {
		t.Helper()
		price := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: v > 0} }
		tr := tariffs[1]
		if _, err := h.st.Q.UpdateTariff(ctx, db.UpdateTariffParams{Name: tr.Name, TrafficLimit: tr.TrafficLimit, DurationDays: tr.DurationDays, DeviceLimit: tr.DeviceLimit,
			ResetStrategy: tr.ResetStrategy, Sort: tr.Sort, PriceStars: price(stars), PriceRub: price(rub), OnSale: 1, ID: tr.ID}); err != nil {
			t.Fatal(err)
		}
	}
	shopBlock := func(on bool) {
		t.Helper()
		page := subpage.Default()
		for i := range page.Blocks {
			if page.Blocks[i].Type == "shop" {
				page.Blocks[i].On = on
			}
		}
		if err := settings.Set(ctx, set, settings.KeySubPage, page); err != nil {
			t.Fatal(err)
		}
	}

	renew("nothing on sale, no support link", "", "")
	if err := settings.Set(ctx, set, settings.KeySupportURL, support); err != nil {
		t.Fatal(err)
	}
	renew("only the support link", subsrc.RenewSupport, support)
	pay(billing.Config{Enabled: true, Website: true, Stars: true, AllowNew: true})
	sell(0, 19900)
	renew("the web checkout", subsrc.RenewWeb, web)
	shopBlock(false)
	renew("the page without its shop", subsrc.RenewTelegram, "https://t.me/renew_bot?start=")
	shopBlock(true)
	sell(100, 0) // Stars only: the bot sells it, the web checkout does not
	renew("no tariff for the web checkout", subsrc.RenewTelegram, "https://t.me/renew_bot?start=")
	pay(billing.Config{Enabled: false, Website: true, Stars: true, AllowNew: true})
	renew("selling off", subsrc.RenewSupport, support)

	if got := state().Balance; got != nil {
		t.Fatalf("balances off: %+v", got)
	}
	balances := billing.BalanceConfig{Enabled: true, Currency: "RUB", Details: "A transfer, as the bot explains"}
	pay(billing.Config{Balance: balances})
	if got := state().Balance; got != nil {
		t.Fatalf("no Telegram account: %+v", got)
	}
	if err := h.st.Q.LinkTg(ctx, db.LinkTgParams{UserID: u.ID, TgID: 555, CreatedAt: h.now.Unix()}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Q.CreditBalance(ctx, db.CreditBalanceParams{TgID: 555, Amount: 15000, UpdatedAt: h.now.Unix()}); err != nil {
		t.Fatal(err)
	}
	if got := state().Balance; got == nil || *got != (subsrc.AppBalance{Amount: 15000, Currency: "RUB"}) {
		t.Fatalf("the linked account's balance: %+v", got)
	}
	balances.Enabled = false
	pay(billing.Config{Balance: balances})
	if got := state().Balance; got != nil {
		t.Fatalf("balances turned off: %+v", got)
	}
}
