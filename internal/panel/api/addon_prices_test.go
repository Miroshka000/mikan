package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
)

// A price is compared with the bounds without dividing, so what does not come out even in months
// or GiB moves no bound (РА9).
func TestPricePastBounds(t *testing.T) {
	price := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	var none sql.NullInt64
	bounds := v3auth.PriceRanges{"RUB": {Min: 10000, Max: 50000}}
	free := v3auth.PriceRanges{"RUB": {Min: 0, Max: 50000}}
	month := func(days int64) goods { return goods{amount: days, unit: priceMonthDays} }
	size := func(bytes int64) goods { return goods{amount: bytes, unit: bytesPerGiB} }
	for _, c := range []struct {
		name       string
		bounds     v3auth.PriceRanges
		rub, stars sql.NullInt64
		of         goods
		want       string
	}{
		{"the least", bounds, price(10000), none, month(30), ""},
		{"below the least", bounds, price(9999), none, month(30), "price_rub"},
		{"the most", bounds, price(50000), none, month(30), ""},
		{"above the most", bounds, price(50001), none, month(30), "price_rub"},
		{"a week, rounded up", bounds, price(2334), none, month(7), ""},
		{"a week, rounded down", bounds, price(2333), none, month(7), "price_rub"},
		{"a year for a month's price", bounds, price(10000), none, month(365), "price_rub"},
		{"a currency without bounds", bounds, price(10000), price(100), month(30), "price_stars"},
		{"no bounds", nil, price(10000), none, month(30), "price_rub"},
		{"no price", bounds, none, none, month(30), "price_rub"},
		{"no price, zero allowed", free, none, none, month(30), ""},
		{"zero, not allowed", bounds, price(0), none, month(30), "price_rub"},
		{"zero, allowed", free, price(0), none, month(30), ""},
		{"endless", free, price(0), none, month(0), "price_rub"},
		{"a GiB", bounds, price(10000), none, size(1 << 30), ""},
		{"a GiB and a byte for a GiB's price", bounds, price(10000), none, size(1<<30 + 1), "price_rub"},
		{"100 TiB at the most", v3auth.PriceRanges{"RUB": {Min: 1000, Max: 1000}}, price(1000 * 100 << 10), none, size(100 << 40), ""},
		{"100 TiB a kopeck over", v3auth.PriceRanges{"RUB": {Min: 1000, Max: 1000}}, price(1000*100<<10 + 1), none, size(100 << 40), "price_rub"},
	} {
		if got := pricePastBounds(c.bounds, c.rub, c.stars, c.of); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// writeCatalog is catalog:write over every tariff and package: 100–500 ₽ for 30 days and 1–10 ₽
// for a GiB, no price in Stars.
func writeCatalog() map[string]v3store.StoredPermission {
	return map[string]v3store.StoredPermission{scopeCatalogWrite: {Objects: []addonauth.Selector{addonauth.SelectorAll},
		Limits: map[string]int64{"changes_per_day": 100},
		Ranges: map[string]v3auth.PriceRanges{budgetPricePer30Days: {"RUB": {Min: 10000, Max: 50000}}, budgetPackagePerGiB: {"RUB": {Min: 100, Max: 1000}}}}}
}

// with is base with the fields of over in it; a nil one is taken out.
func with(t *testing.T, base, over map[string]any) string {
	t.Helper()
	body := maps.Clone(base)
	for k, v := range over {
		if body[k] = v; v == nil {
			delete(body, k)
		}
	}
	out, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func monthTariff() map[string]any {
	return map[string]any{"name": "Month", "duration_days": 30, "reset_strategy": "none", "traffic_limit": 1 << 30, "price_rub": 20000}
}

func tenGiB() map[string]any {
	return map[string]any{"name": "10 GiB", "bytes": 10 << 30, "lifetime": "used", "price_rub": 5000}
}

func (w *v3World) row(table string, id int64) string {
	w.t.Helper()
	var row string
	if err := w.st.DB.QueryRow(`SELECT to_jsonb(t)::text FROM `+table+` t WHERE id = $1`, id).Scan(&row); err != nil {
		w.t.Fatal(err)
	}
	return row
}

func madeID(t *testing.T, got addonAnswer) int64 {
	t.Helper()
	var made struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(got.body), &made); err != nil || made.ID == 0 {
		t.Fatalf("no id in %d %s", got.status, got.body)
	}
	return made.ID
}

// What catalog:write does not let an addon make of a tariff is refused on creation and on a
// change, and leaves the catalog as it was.
func TestAddonV3TariffWithinTheBounds(t *testing.T) {
	w := newV3World(t)
	w.grant(writeCatalog(), nil)
	term := func(days, rub int64) map[string]any { return map[string]any{"days": days, "price_rub": rub} }
	created := w.addon(http.MethodPost, "/api/v1/tariffs", with(t, monthTariff(), nil))
	expect(t, "within the bounds", created, http.StatusCreated, "")
	id := madeID(t, created)
	path := fmt.Sprintf("/api/v1/tariffs/%d", id)
	before, tariffs := w.row("tariffs", id), w.count(`SELECT count(*) FROM tariffs`)
	for _, c := range []struct {
		name, at string
		over     map[string]any
	}{
		{"no traffic limit", "body.traffic_limit", map[string]any{"traffic_limit": nil}},
		{"100 TiB and a byte", "body.traffic_limit", map[string]any{"traffic_limit": int64(domain.MaxGrantBytes) + 1}},
		{"endless", "body.duration_days", map[string]any{"duration_days": 0}},
		{"an endless term", "body.terms[1].days", map[string]any{"terms": []any{term(30, 20000), term(0, 50000)}}},
		{"gifts", "body.gifts", map[string]any{"gifts": []int64{}}},
		{"a group", "body.group_id", map[string]any{"group_id": 0}},
		{"servers", "body.servers", map[string]any{"servers": map[string]any{"all": true}}},
		{"pools", "body.pools", map[string]any{"pools": []any{}}},
		{"extra devices", "body.extra_devices", map[string]any{"device_limit": 1, "extra_devices": map[string]any{"price_rub": 100, "price_stars": nil, "max": 1}}},
		{"cheap", "body.price_rub", map[string]any{"price_rub": 9999}},
		{"no price", "body.price_rub", map[string]any{"price_rub": nil}},
		{"a second currency", "body.price_stars", map[string]any{"price_stars": 100}},
		{"a cheap second term", "body.terms[1].price_rub", map[string]any{"terms": []any{term(30, 20000), term(365, 20000)}}},
		{"45 days are two months of a billing day", "body.price_rub", map[string]any{"billing_day": 1, "duration_days": 45, "price_rub": 15000}},
	} {
		for _, call := range []struct{ method, path string }{{http.MethodPost, "/api/v1/tariffs"}, {http.MethodPut, path}} {
			got := w.addon(call.method, call.path, with(t, monthTariff(), c.over))
			expect(t, call.method+" "+c.name, got, http.StatusForbidden, "budget_exhausted")
			if got.value != budgetPricePer30Days || got.retryAfter != "" || !strings.Contains(got.body, `"`+c.at+`"`) {
				t.Errorf("%s %s: value %q, Retry-After %q, want %s: %s", call.method, c.name, got.value, got.retryAfter, c.at, got.body)
			}
		}
	}
	if w.row("tariffs", id) != before || w.count(`SELECT count(*) FROM tariffs`) != tariffs {
		t.Error("a refused call changed the catalog")
	}

	// A year for a month's price that the admin sells already: the body does not name it, the
	// tariff would keep it.
	w.exec(`INSERT INTO tariff_terms (tariff_id, sort, days, price_rub) VALUES ($1, 0, 30, 20000), ($1, 1, 365, 20000)`, id)
	expect(t, "a kept term past the bounds", w.addon(http.MethodPut, path, with(t, monthTariff(), nil)), http.StatusForbidden, "budget_exhausted")
	expect(t, "terms within the bounds", w.addon(http.MethodPut, path, with(t, monthTariff(), map[string]any{"terms": []any{term(30, 20000), term(365, 130000)}})),
		http.StatusOK, "")

	// The admin is held to none of it.
	expect(t, "the admin", w.admin(http.MethodPut, path, with(t, monthTariff(), map[string]any{"traffic_limit": nil, "duration_days": 0, "price_rub": 100, "terms": []any{term(0, 100)}})),
		http.StatusOK, "")

	// Its own tariff an addon goes on with; the seeded ones are not its.
	own := writeCatalog()
	p := own[scopeCatalogWrite]
	p.Objects = []addonauth.Selector{addonauth.SelectorOwn}
	own[scopeCatalogWrite] = p
	w.grant(own, nil)
	seeded := w.count(`SELECT min(id) FROM tariffs`)
	expect(t, "a tariff of the admin's", w.addon(http.MethodPut, fmt.Sprintf("/api/v1/tariffs/%d", seeded), with(t, monthTariff(), nil)), http.StatusNotFound, "object_denied")
	expect(t, "its own tariff", w.addon(http.MethodDelete, path, ""), http.StatusNoContent, "")
}

func TestAddonV3PackageWithinTheBounds(t *testing.T) {
	w := newV3World(t)
	w.grant(writeCatalog(), nil)
	created := w.addon(http.MethodPost, "/api/v1/packages", with(t, tenGiB(), nil))
	expect(t, "within the bounds", created, http.StatusCreated, "")
	id := madeID(t, created)
	path := fmt.Sprintf("/api/v1/packages/%d", id)
	before := w.row("traffic_packages", id)
	for name, over := range map[string]map[string]any{
		"cheap":             {"price_rub": 999},
		"dear":              {"price_rub": 10001},
		"no price":          {"price_rub": nil},
		"a second currency": {"price_stars": 10},
		"more for the same": {"bytes": 50<<30 + 1},
	} {
		for _, call := range []struct{ method, path string }{{http.MethodPost, "/api/v1/packages"}, {http.MethodPut, path}} {
			got := w.addon(call.method, call.path, with(t, tenGiB(), over))
			expect(t, call.method+" "+name, got, http.StatusForbidden, "budget_exhausted")
			if got.value != budgetPackagePerGiB {
				t.Errorf("%s: value %q", name, got.value)
			}
		}
	}
	if w.row("traffic_packages", id) != before || w.count(`SELECT count(*) FROM traffic_packages`) != 1 {
		t.Error("a refused call changed the packages")
	}
	expect(t, "a change", w.addon(http.MethodPut, path, with(t, tenGiB(), map[string]any{"price_rub": 1000})), http.StatusOK, "")
	if n := w.count(`SELECT count(*) FROM addon_object_access WHERE kind = 'package' AND source = 'own' AND object_id = $1`, fmt.Sprint(id)); n != 1 {
		t.Errorf("the package is its maker's %d times", n)
	}
	expect(t, "no package", w.addon(http.MethodPut, "/api/v1/packages/999999", with(t, tenGiB(), nil)), http.StatusNotFound, "not_found")
}
