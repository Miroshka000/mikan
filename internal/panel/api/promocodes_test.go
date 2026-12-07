package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

func TestValidatePromoBody(t *testing.T) {
	now := time.Unix(2_000_000_000, 0)
	base := PromoBody{Code: "SAVE", Type: "percent", Value: 20, PerUserLimit: 1}
	past, soon := now.Unix()-1, now.Unix()+60
	ended := db.PromoCode{UsedCount: 3, EndsAt: sql.NullInt64{Int64: past, Valid: true}}
	cases := []struct {
		name  string
		in    PromoBody
		old   db.PromoCode
		field string
		want  string
	}{
		{name: "no code", in: func() PromoBody { x := base; x.Code = "  "; return x }(), field: "body.code", want: "bad_code"},
		{name: "past end", in: func() PromoBody { x := base; x.EndsAt = &past; return x }(), field: "body.ends_at", want: "ends_at_past"},
		{name: "another past end", in: func() PromoBody { x := base; v := past - 60; x.EndsAt = &v; return x }(), old: ended, field: "body.ends_at", want: "ends_at_past"},
		{name: "start after end", in: func() PromoBody { x := base; x.StartsAt, x.EndsAt = &soon, &past; return x }(), field: "body.ends_at", want: "bad_dates"},
		{name: "max uses below used", in: func() PromoBody { x := base; v := int64(2); x.MaxUses = &v; return x }(), old: db.PromoCode{UsedCount: 3}, field: "body.max_uses", want: "max_uses_below_used"},
		{name: "bad percent", in: func() PromoBody { x := base; x.Value = 101; return x }(), field: "body.value", want: "bad_percent"},
		{name: "too many days", in: func() PromoBody { x := base; x.Type, x.Value = "days", 36501; return x }(), field: "body.value", want: "bad_promo_days"},
		{name: "traffic above grant maximum", in: func() PromoBody { x := base; x.Type = "traffic"; x.Value = domain.MaxGrantBytes + 1; return x }(), field: "body.value", want: "bad_traffic"},
		{name: "fixed without a currency", in: func() PromoBody { x := base; x.Type = "fixed"; return x }(), field: "body.currency", want: "bad_currency"},
		{name: "unknown type", in: func() PromoBody { x := base; x.Type = "gift"; return x }(), field: "body.type", want: "bad_type"},
		{name: "reservation too long", in: func() PromoBody { x := base; x.DiscountTtl = 31 * 24 * 3600; return x }(), field: "body.discount_ttl", want: "bad_value"},
		{name: "pool only for traffic bonus", in: func() PromoBody { x := base; id := int64(4); x.PoolID = &id; return x }(), field: "body.pool_id", want: "bad_pool"},
		{name: "minimum without a currency", in: func() PromoBody { x := base; x.MinOrder = 100; return x }(), field: "body.currency", want: "promo_sum_needs_currency"},
		{name: "maximum without a currency", in: func() PromoBody { x := base; x.MaxDiscount = 5000; return x }(), field: "body.currency", want: "promo_sum_needs_currency"},
		{name: "new users only unsupported for bonus", in: func() PromoBody { x := base; x.Type = "traffic"; x.Value = 1 << 30; x.NewUsersOnly = true; return x }(), field: "body.new_users_only", want: "new_users_only_not_supported_for_bonus"},
		{name: "a plan that cannot be", in: func() PromoBody { x := base; x.TariffIDs = []int64{1, 0}; return x }(), field: "body.tariff_ids", want: "bad_tariff_ids"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validatePromoBody(tc.in, now, tc.old)
			if err == nil {
				t.Fatalf("validatePromoBody() = nil, want %s at %s", tc.want, tc.field)
			}
			status, m := statusOf(t, err)
			if status != http.StatusUnprocessableEntity || len(m.Errors) != 1 || m.Errors[0].Location != tc.field || m.Errors[0].Message != tc.want {
				t.Fatalf("validatePromoBody() = %d %+v, want %s at %s", status, m.Errors, tc.want, tc.field)
			}
		})
	}
	ok := base
	ok.Currency, ok.MinOrder, ok.MaxDiscount = "RUB", 100, 500000
	if err := validatePromoBody(ok, now, db.PromoCode{}); err != nil {
		t.Fatalf("sums in rubles refused: %v", err)
	}
	// A code that ended keeps its end through any other change.
	kept := base
	kept.EndsAt, kept.Name = &past, "renamed"
	if err := validatePromoBody(kept, now, ended); err != nil {
		t.Fatalf("an ended code with its end kept: %v", err)
	}
}

// promoFixture is a panel to save promo codes on, as the admin's session.
type promoFixture struct {
	*hostFixture
	tariff int64 // a plan that exists
}

func newPromoFixture(t *testing.T) *promoFixture {
	t.Helper()
	f := newHostFixture(t, false)
	ts, err := f.st.ListTariffs(context.Background())
	if err != nil || len(ts) == 0 {
		t.Fatalf("tariffs: %v %v", ts, err)
	}
	return &promoFixture{hostFixture: f, tariff: ts[0].ID}
}

// body is a promo code's body with every field, changed by edit.
func promoBody(edit func(map[string]any)) map[string]any {
	b := map[string]any{"code": "SAVE", "name": "", "description": "", "type": "percent", "value": 20, "currency": "",
		"per_user_limit": 1, "discount_ttl": 0, "min_order": 0, "max_discount": 0, "tariff_ids": []int64{},
		"first_purchase_only": false, "new_users_only": false, "enabled": true}
	if edit != nil {
		edit(b)
	}
	return b
}

// save sends a promo code's body; it returns the status and the answer.
func (f *promoFixture) save(method, path string, body map[string]any) (int, string) {
	f.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.send(method, path, string(raw))
}

// refusedAt says that the answer is a 422 that names field with code.
func (f *promoFixture) refusedAt(status int, resp, field, code string) {
	f.t.Helper()
	var p routingProblem
	_ = json.Unmarshal([]byte(resp), &p)
	if status != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Location != field || p.Errors[0].Message != code {
		f.t.Fatalf("%d %s, want 422 %s at %s", status, resp, code, field)
	}
}

// A code refused for what it names (a group, plans, an end, the code itself) is a 422 of
// that field, so the form shows it there; plans are checked at once, archived ones count.
func TestPromoCodeRefusalsNameTheirField(t *testing.T) {
	f := newPromoFixture(t)
	ctx := context.Background()
	status, resp := f.save(http.MethodPost, "/api/v1/promocodes", promoBody(func(b map[string]any) {
		b["type"], b["value"], b["pool_id"] = "traffic", 1<<30, 999_999
	}))
	f.refusedAt(status, resp, "body.pool_id", "pool_not_found")
	status, resp = f.save(http.MethodPost, "/api/v1/promocodes", promoBody(func(b map[string]any) { b["tariff_ids"] = []int64{f.tariff, 999_999} }))
	f.refusedAt(status, resp, "body.tariff_ids", "bad_tariff_ids")
	status, resp = f.save(http.MethodPost, "/api/v1/promocodes", promoBody(func(b map[string]any) { b["ends_at"] = 1_700_000_000 }))
	f.refusedAt(status, resp, "body.ends_at", "ends_at_past")
	if _, err := f.st.ArchiveTariff(ctx, f.tariff); err != nil {
		t.Fatal(err)
	}
	if status, resp := f.save(http.MethodPost, "/api/v1/promocodes", promoBody(func(b map[string]any) { b["tariff_ids"] = []int64{f.tariff, f.tariff} })); status != http.StatusOK {
		t.Fatalf("a code for an archived plan, named twice: %d %s", status, resp)
	}
	status, resp = f.save(http.MethodPost, "/api/v1/promocodes", promoBody(func(b map[string]any) { b["code"] = "save" }))
	f.refusedAt(status, resp, "body.code", "duplicate_code")
	many := make([]int64, 1001)
	for i := range many {
		many[i] = f.tariff
	}
	if status, resp := f.save(http.MethodPost, "/api/v1/promocodes", promoBody(func(b map[string]any) { b["code"], b["tariff_ids"] = "MANY", many })); status != http.StatusUnprocessableEntity {
		t.Fatalf("1001 plans: %d %s", status, resp)
	}
}

// A code that ended can still be renamed or switched off with its end as it is; a new end
// in the past is refused.
func TestEndedPromoCodeKeepsItsEnd(t *testing.T) {
	f := newPromoFixture(t)
	ctx := context.Background()
	ended := int64(1_700_000_000) // before the fixture's clock
	p, err := f.st.CreatePromoCode(ctx, db.CreatePromoCodeParams{Code: "OLD", Type: "percent", Value: 10, PerUserLimit: 1,
		TariffIds: "[]", EndsAt: sql.NullInt64{Int64: ended, Valid: true}, Enabled: 1, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/promocodes/" + strconv.FormatInt(p.ID, 10)
	status, resp := f.save(http.MethodPut, path, promoBody(func(b map[string]any) {
		b["code"], b["name"], b["ends_at"], b["enabled"] = "OLD", "last year's", ended, false
	}))
	if status != http.StatusOK {
		t.Fatalf("an ended code renamed: %d %s", status, resp)
	}
	if got, err := f.st.GetPromoCode(ctx, p.ID); err != nil || got.Name != "last year's" || got.Enabled != 0 || got.EndsAt.Int64 != ended {
		t.Fatalf("saved: %+v %v", got, err)
	}
	status, resp = f.save(http.MethodPut, path, promoBody(func(b map[string]any) { b["code"], b["ends_at"] = "OLD", ended+60 }))
	f.refusedAt(status, resp, "body.ends_at", "ends_at_past")
	if status, resp := f.save(http.MethodPut, "/api/v1/promocodes/999999", promoBody(nil)); status != http.StatusNotFound {
		t.Fatalf("no such code: %d %s", status, resp)
	}
}

// A database that fails to answer is the server's error, not a field the admin got wrong.
func TestPromoCodeDatabaseErrorIsNotAField(t *testing.T) {
	f := newPromoFixture(t)
	if _, err := f.deps.Store.DB.ExecContext(context.Background(), "ALTER TABLE tariffs RENAME TO tariffs_gone"); err != nil {
		t.Fatal(err)
	}
	if status, resp := f.save(http.MethodPost, "/api/v1/promocodes", promoBody(func(b map[string]any) { b["tariff_ids"] = []int64{f.tariff} })); status != http.StatusInternalServerError {
		t.Fatalf("tariffs unreadable: %d %s", status, resp)
	}
}
