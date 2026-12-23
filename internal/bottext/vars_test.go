package bottext

import (
	"maps"
	"testing"
	"time"
)

func TestVars(t *testing.T) {
	now := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	gb := func(n int64) *int64 { n <<= 30; return &n }
	three := int64(3)
	for _, c := range []struct {
		name, lang string
		s          Subscription
		want       map[string]string
	}{
		{"no limits", "ru", Subscription{Name: "a", State: Active, Used: 1 << 30, Devices: 2},
			map[string]string{"name": "a", "state": "✅ Работает", "until": "бессрочно", "days": "—", "term": "бессрочно", "used": "1 ГБ", "limit": "без лимита", "left": "без лимита",
				"traffic": "1 ГБ, без лимита", "reset": "", "devices": "2"}},
		{"every limit", "en", Subscription{Name: "a", Tariff: "Month", State: Expiring, ExpiresAt: now.Add(25 * time.Hour), Used: 1 << 30, Limit: gb(10), Packages: 5 << 30, Left: 14 << 30,
			ResetsAt: now.AddDate(0, 0, 5), Devices: 2, DeviceLimit: &three},
			map[string]string{"name": "a", "tariff": "Month", "state": "⏳ Ends soon", "until": "January 16, 2027", "days": "2 days", "term": "until January 16, 2027 — 2 days left", "used": "1 GB",
				"limit": "10 GB", "left": "14 GB", "traffic": "1 GB of 10 GB + packages 5 GB", "reset": "Jan 20", "devices": "2 of 3"}},
		{"over, devices online", "ru", Subscription{State: Expired, ExpiresAt: now.Add(-time.Hour), Limit: gb(0), Devices: 7, DeviceLimit: &three, OnlineLimit: true},
			map[string]string{"name": "", "state": "⛔️ Подписка закончилась", "until": "15 января 2027", "days": "0 дней", "term": "до 15 января 2027 — осталось 0 дней", "used": "0 Б",
				"limit": "0 Б", "left": "0 Б", "traffic": "0 Б из 0 Б", "reset": "", "devices": "до 3 одновременно"}},
	} {
		if got := Words(c.lang).Vars(c.s, now); !maps.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	if got := Words("ru").Vars(Subscription{State: "of tomorrow"}, now)["state"]; got != ru.StateOff {
		t.Errorf("an unknown state: %q", got)
	}
}
