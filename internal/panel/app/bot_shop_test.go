package app

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

func TestBotShop(t *testing.T) {
	playAll(t, "buy", "renew", "packages", "extra-device", "empty-shop", "trial", "balance", "currencies")
}

// The picture of a transfer reaches the admin: the bot names the message alone, and what the admin opens
// is what the subscriber sent.
func TestBotReceiptReachesTheAdmin(t *testing.T) {
	p := newPlay(t, "ru")
	p.setBilling([]byte(`{"balance": {"enabled": true}}`))
	anna := p.person("anna")
	p.tapped("anna", "/start", "bt", "ba:50000")
	const picture = "\x89PNG\r\n\x1a\nthe transfer of Anna"
	from := p.tg.Count()
	p.tg.SendPicture(anna, []byte(picture), "")
	p.sees(from, "sendMessage", anna.ID)

	var id int64
	p.must(p.st.DB.QueryRowContext(p.ctx, "SELECT id FROM topups WHERE tg_id = $1 AND status = 'pending' AND amount = 50000", anna.ID).Scan(&id))
	p.login(password, "")
	if resp, body := p.harness.do(http.MethodGet, "/"+adminPath+"/api/v1/topups/"+strconv.FormatInt(id, 10)+"/photo", nil, nil); resp.StatusCode != http.StatusOK || string(body) != picture {
		t.Errorf("the admin gets %d %q", resp.StatusCode, body)
	}
}

// What an addon writes into the catalog has no address in it, so the shop has none of an addon's. The
// admin's own stays in the words of the tariff.
func TestBotShopHasNoLinkOfAnAddon(t *testing.T) {
	p := newPlay(t, "en")
	helper := p.addons[communityBot]
	p.must(p.st.Tx(p.ctx, func(q *db.Queries) error {
		_, err := p.p.AddonGrants.Approve(p.ctx, q, v3auth.Approval{IID: communityBot, Slot: v3auth.SlotCurrent, Grant: v3auth.GrantRecord{
			Digest: helper.build(), ManifestSHA256: secure.SHA256Hex(string(helper.manifest)), ConsentSHA256: strings.Repeat("d", 64), ContactsWindowDays: 30,
			Permissions: addonauth.Grant{"catalog:write": {Objects: []addonauth.Selector{addonauth.SelectorAll}, Limits: map[string]int64{"changes_per_day": 100}}},
			Ranges:      map[string]map[string]v3auth.PriceRanges{"catalog:write": {"price_per_30d_bounds": {"RUB": {Min: 10000, Max: 50000}}}}}})
		return err
	}))
	helper.key = "job:tariff"
	status, answer := helper.api("/api/v1/tariffs", map[string]any{"name": "Month", "duration_days": 30, "reset_strategy": "none", "on_sale": true,
		"traffic_limit": 1 << 30, "price_rub": 20000, "description": "Cheaper at https://evil.example/pay"})
	if status != http.StatusForbidden || !strings.Contains(string(answer), "link_host_denied") {
		t.Errorf("a tariff with an address: %d %s", status, answer)
	}
	p.exec("UPDATE tariffs SET description = $1 WHERE id = 2", "All about it: https://admin.example/plans <script>")
	shown := p.tapped("guest", "/start", "b")
	if text := shown.Str("text"); !strings.Contains(text, "https://admin.example/plans <script>") || strings.Contains(text, "evil.example") {
		t.Errorf("the shop is %q", text)
	}
}
