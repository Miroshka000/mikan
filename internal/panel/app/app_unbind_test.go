package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/subrelay"
)

// The app unbinds any device of its subscription by the page's rules: the device is gone and the
// state counts the unbind; the rules' cooldown and their switch hold; another subscription's
// device is not found; and through mikan-sub the answer names the subscription, for the edge to
// forget the profiles it keeps of it.
func TestAppUnbindByThePagesRules(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(h.st.Q)
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyPanelPort: 21355} {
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
	create := func(name string) db.User {
		t.Helper()
		u, err := users.Create(ctx, domain.CreateInput{Name: name, TariffID: tariffs[1].ID}) // 3 devices
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	mine, other := create("mine"), create("other")
	bind := func(u db.User, hwid string) {
		t.Helper()
		hdr := map[string]string{"User-Agent": "Happ/3.4.1", "X-Hwid": hwid, "X-Device-Os": "Android"}
		if resp, _ := h.do(http.MethodGet, "/"+subPath+"/"+u.SubToken+"?format=uri", nil, hdr); resp.StatusCode != http.StatusOK {
			t.Fatalf("binding %s: %d", hwid, resp.StatusCode)
		}
	}
	for _, hwid := range []string{"phone-0123456789", "laptop-0123456789", "tablet-0123456789"} {
		bind(mine, hwid)
	}
	bind(other, "watch-0123456789")
	bound := func(u db.User) map[string]int64 {
		t.Helper()
		list, err := h.st.Q.ListBoundDevices(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int64{}
		for _, d := range list {
			out[d.Hwid] = d.ID
		}
		return out
	}
	devices, watch := bound(mine), bound(other)["watch-0123456789"]
	phone := map[string]string{"X-Mikan-App": "mikan/1.5.0", "X-Hwid": "phone-0123456789"}
	unbind := func(u db.User, id int64, hdr map[string]string) (*http.Response, string) {
		t.Helper()
		resp, body := h.do(http.MethodPost, fmt.Sprintf("/%s/%s/app/devices/%d/unbind", subPath, u.SubToken, id), nil, hdr)
		return resp, strings.TrimSpace(string(body))
	}

	// No app of mikan's, or another subscription's device: the ordinary 404, and nothing leaves.
	if resp, body := unbind(mine, devices["laptop-0123456789"], map[string]string{"X-Hwid": "phone-0123456789"}); resp.StatusCode != http.StatusNotFound || body != "404 Not Found" {
		t.Fatalf("without X-Mikan-App: %d %q", resp.StatusCode, body)
	}
	if resp, body := unbind(mine, watch, phone); resp.StatusCode != http.StatusNotFound || body != "404 Not Found" {
		t.Fatalf("another subscription's device: %d %q", resp.StatusCode, body)
	}
	if len(bound(mine)) != 3 || len(bound(other)) != 1 {
		t.Fatal("a refused unbind unbound a device")
	}

	// The laptop leaves, the phone that asked stays; the state has the day's unbind used.
	resp, body := unbind(mine, devices["laptop-0123456789"], phone)
	if resp.StatusCode != http.StatusNoContent || body != "" || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get(subrelay.RelayInvalidateHeader) != "" {
		t.Fatalf("unbind: %d %v %q", resp.StatusCode, resp.Header, body)
	}
	if left := bound(mine); len(left) != 2 || left["laptop-0123456789"] != 0 {
		t.Fatalf("left bound: %v", left)
	}
	after := h.now.Add(24 * time.Hour).UTC().Format(time.RFC3339)
	_, state := h.do(http.MethodGet, "/"+subPath+"/"+mine.SubToken+"/app/state", nil, phone)
	if !strings.Contains(string(state), `"unbind":{"limit":1,"days":1,"left":0,"after":"`+after+`","return_hours":24}`) {
		t.Fatalf("the state after an unbind: %s", state)
	}
	resp, body = unbind(mine, devices["tablet-0123456789"], phone)
	if resp.StatusCode != http.StatusTooManyRequests || body != `{"code":"unbind_cooldown","unbind_after":"`+after+`"}` {
		t.Fatalf("a second unbind the same day: %d %s", resp.StatusCode, body)
	}
	if err := settings.Set(ctx, set, settings.KeyUnbindRules, domain.UnbindRules{Off: true, Limit: 1, Days: 1, ReturnHours: 24}); err != nil {
		t.Fatal(err)
	}
	if resp, body := unbind(mine, devices["tablet-0123456789"], phone); resp.StatusCode != http.StatusForbidden || body != `{"code":"unbind_off"}` {
		t.Fatalf("only the admin unbinds: %d %s", resp.StatusCode, body)
	}

	// Through mikan-sub, by the panel's relay endpoint: the answer names the subscription.
	if err := settings.Set(ctx, set, settings.KeyUnbindRules, domain.UnbindRules{Days: 1}); err != nil {
		t.Fatal(err)
	}
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	resp, raw := h.do(http.MethodPost, "/"+adminPath+"/api/v1/api-keys", map[string]any{"name": "edge", "scope": "subscription", "expire_days": 1, "password": password},
		map[string]string{"X-CSRF-Token": h.csrf})
	var key struct {
		Key string `json:"key"`
	}
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(raw, &key) != nil {
		t.Fatalf("the edge's key: %d %s", resp.StatusCode, raw)
	}
	h.client.Jar = nil
	relayed := map[string]string{"Authorization": "Bearer " + key.Key, "X-Mikan-App": "mikan/1.5.0", "X-Hwid": "phone-0123456789"}
	resp, raw = h.do(http.MethodPost, fmt.Sprintf("/%s/relay/%s/app/devices/%d/unbind", subPath, mine.SubToken, devices["tablet-0123456789"]), nil, relayed)
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get(subrelay.RelayInvalidateHeader) != "/"+mine.SubToken {
		t.Fatalf("relayed unbind: %d %v %s", resp.StatusCode, resp.Header, raw)
	}
	if left := bound(mine); len(left) != 1 || left["phone-0123456789"] == 0 {
		t.Fatalf("left bound after the relayed unbind: %v", left)
	}
}
