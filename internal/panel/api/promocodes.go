package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

type PromoCodeView struct {
	ID                int64      `json:"id"`
	Code              string     `json:"code"`
	Name              string     `json:"name"`
	Description       string     `json:"description"`
	Type              string     `json:"type" enum:"days,traffic,percent,fixed"`
	Value             int64      `json:"value"`
	Currency          string     `json:"currency"`
	StartsAt          *time.Time `json:"starts_at,omitempty"`
	EndsAt            *time.Time `json:"ends_at,omitempty"`
	MaxUses           *int64     `json:"max_uses,omitempty"`
	UsedCount         int64      `json:"used_count"`
	PerUserLimit      int64      `json:"per_user_limit"`
	DiscountTtl       int64      `json:"discount_ttl"`
	MinOrder          int64      `json:"min_order"`
	MaxDiscount       int64      `json:"max_discount"`
	TariffIDs         []int64    `json:"tariff_ids"`
	PoolID            *int64     `json:"pool_id,omitempty"`
	FirstPurchaseOnly bool       `json:"first_purchase_only"`
	NewUsersOnly      bool       `json:"new_users_only"`
	Enabled           bool       `json:"enabled"`
	Status            string     `json:"status"`
	CreatedAt         time.Time  `json:"created_at"`
	CreatedBy         *int64     `json:"created_by,omitempty"`
}
type PromoBody struct {
	Code              string  `json:"code" minLength:"1" maxLength:"64"`
	Name              string  `json:"name" maxLength:"120"`
	Description       string  `json:"description" maxLength:"500"`
	Type              string  `json:"type" enum:"days,traffic,percent,fixed"`
	Value             int64   `json:"value" minimum:"1" doc:"days: дни; traffic: байты (минимум 1 GiB); percent: проценты 1-100; fixed: сумма в минимальных единицах оплаты"`
	Currency          string  `json:"currency" doc:"Для fixed: RUB или XTR; RUB — копейки, XTR — Stars. Для percent: пусто — любая валюта, тогда min_order и max_discount равны 0. Для остальных типов не используется."`
	StartsAt          *int64  `json:"starts_at,omitempty" doc:"Unix time в секундах"`
	EndsAt            *int64  `json:"ends_at,omitempty" doc:"Unix time в секундах; новое значение не может быть в прошлом, прошедшее у кода можно оставить как есть"`
	MaxUses           *int64  `json:"max_uses,omitempty" minimum:"1"`
	PerUserLimit      int64   `json:"per_user_limit" minimum:"1"`
	DiscountTtl       int64   `json:"discount_ttl" minimum:"0" doc:"Срок действия резерва скидки в секундах; 0 = 30 минут"`
	MinOrder          int64   `json:"min_order" minimum:"0" doc:"Минимальная сумма заказа в минимальных единицах оплаты: RUB — копейки, XTR — Stars"`
	MaxDiscount       int64   `json:"max_discount" minimum:"0" doc:"Максимальная скидка в минимальных единицах оплаты: RUB — копейки, XTR — Stars"`
	TariffIDs         []int64 `json:"tariff_ids" maxItems:"1000" doc:"Тарифы, на которые действует код (архивные тоже); пусто — на любой"`
	PoolID            *int64  `json:"pool_id,omitempty" minimum:"1" doc:"Группа серверов для бонусного трафика; без значения — основной трафик"`
	FirstPurchaseOnly bool    `json:"first_purchase_only"`
	NewUsersOnly      bool    `json:"new_users_only"`
	Enabled           bool    `json:"enabled"`
}
type promoListInput struct {
	Limit  int64  `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Offset int64  `query:"offset" minimum:"0" default:"0" doc:"Аддонам закрыто: их страницы — по cursor"`
	Cursor string `query:"cursor" maxLength:"200" doc:"Только аддонам: next_cursor прошлой страницы"`
}
type promoListOutput struct {
	Body struct {
		Items      []PromoCodeView `json:"items"`
		NextCursor *string         `json:"next_cursor,omitempty" doc:"cursor следующей страницы, только аддонам; нет поля — страница последняя"`
		Total      int64           `json:"total"`
	}
}

// promoCodesPage is a page of the codes and how many there are in all; next is the cursor of the one
// after it, an addon's alone.
type promoCodesPage struct {
	rows  []db.PromoCode
	total int64
	next  *string
}
type promoOneOutput struct{ Body PromoCodeView }
type promoRedemptionsInput struct {
	Limit  int64  `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Offset int64  `query:"offset" minimum:"0" default:"0" doc:"Аддонам закрыто: их страницы — по cursor"`
	Cursor string `query:"cursor" maxLength:"200" doc:"Только аддонам: next_cursor прошлой страницы"`
	Q      string `query:"q" maxLength:"64" doc:"Часть кода (без учёта регистра) или ID клиента либо его Telegram ID целиком"`
}
type PromoRedemptionView struct {
	ID             int64      `json:"id"`
	PromoID        int64      `json:"promo_id"`
	UserID         *int64     `json:"user_id,omitempty"`
	TgID           int64      `json:"tg_id"`
	PaymentID      *int64     `json:"payment_id,omitempty"`
	Status         string     `json:"status"`
	RedeemedAt     time.Time  `json:"redeemed_at"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	Days           int64      `json:"days"`
	Bytes          int64      `json:"bytes"`
	DiscountAmount int64      `json:"discount_amount"`
	OriginalAmount int64      `json:"original_amount"`
	FinalAmount    int64      `json:"final_amount"`
	Currency       string     `json:"currency"`
	Code           string     `json:"code"`
}
type promoRedemptionsOutput struct {
	Body struct {
		Items      []PromoRedemptionView `json:"items"`
		NextCursor *string               `json:"next_cursor,omitempty" doc:"cursor следующей страницы, только аддонам; нет поля — страница последняя"`
		Total      int64                 `json:"total"`
	}
}

// redemptionsPage is a page of the history of the codes, as promoCodesPage.
type redemptionsPage struct {
	rows  []db.ListPromoRedemptionsWithCodeRow
	total int64
	next  *string
}
type PromoStatsView struct {
	PromoCodes            int64 `json:"promo_codes"`
	Active                int64 `json:"active"`
	SuccessfulActivations int64 `json:"successful_activations"`
	BonusDays             int64 `json:"bonus_days"`
	BonusBytes            int64 `json:"bonus_bytes"`
	DiscountOrders        int64 `json:"discount_orders"`
	DiscountAmount        int64 `json:"discount_amount"`
}
type promoStatsOutput struct{ Body PromoStatsView }

func (h *handlers) registerPromocodes() {
	tags := []string{"promocodes"}
	huma.Register(h.api, huma.Operation{OperationID: "list-promocodes", Method: http.MethodGet, Path: "/api/v1/promocodes", Summary: "Промокоды", Tags: tags}, h.listPromocodes)
	huma.Register(h.api, huma.Operation{OperationID: "create-promocode", Method: http.MethodPost, Path: "/api/v1/promocodes", Summary: "Создать промокод", Tags: tags}, h.createPromocode)
	huma.Register(h.api, huma.Operation{OperationID: "update-promocode", Method: http.MethodPut, Path: "/api/v1/promocodes/{id}", Summary: "Изменить промокод", Tags: tags}, h.updatePromocode)
	huma.Register(h.api, huma.Operation{OperationID: "enable-promocode", Method: http.MethodPost, Path: "/api/v1/promocodes/{id}/enabled", Summary: "Включить или выключить промокод", Tags: tags}, h.enablePromocode)
	huma.Register(h.api, huma.Operation{OperationID: "delete-promocode", Method: http.MethodDelete, Path: "/api/v1/promocodes/{id}", Summary: "Удалить промокод", Tags: tags}, h.deletePromocode)
	huma.Register(h.api, huma.Operation{OperationID: "list-promocode-redemptions", Method: http.MethodGet, Path: "/api/v1/promocodes/redemptions", Summary: "История промокодов", Tags: tags}, h.listPromocodeRedemptions)
	huma.Register(h.api, huma.Operation{OperationID: "promocode-stats", Method: http.MethodGet, Path: "/api/v1/promocodes/stats", Summary: "Статистика промокодов", Tags: tags}, h.promocodeStats)
}

func promoView(p db.PromoCode, now time.Time) PromoCodeView {
	var ids []int64
	_ = json.Unmarshal([]byte(p.TariffIds), &ids)
	st := "active"
	if p.Deleted != 0 {
		st = "deleted"
	} else if p.Enabled == 0 {
		st = "disabled"
	} else if p.StartsAt.Valid && now.Unix() < p.StartsAt.Int64 {
		st = "inactive"
	} else if p.EndsAt.Valid && now.Unix() >= p.EndsAt.Int64 {
		st = "expired"
	} else if p.MaxUses.Valid && p.UsedCount >= p.MaxUses.Int64 {
		st = "exhausted"
	}
	return PromoCodeView{ID: p.ID, Code: p.Code, Name: p.Name, Description: p.Description, Type: p.Type, Value: p.Value, Currency: p.Currency, StartsAt: store.TimePtr(p.StartsAt), EndsAt: store.TimePtr(p.EndsAt), PoolID: func() *int64 {
		if p.PoolID.Valid {
			v := p.PoolID.Int64
			return &v
		}
		return nil
	}(), MaxUses: func() *int64 {
		if p.MaxUses.Valid {
			x := p.MaxUses.Int64
			return &x
		}
		return nil
	}(), UsedCount: p.UsedCount, PerUserLimit: p.PerUserLimit, DiscountTtl: p.DiscountTtl, MinOrder: p.MinOrder, MaxDiscount: p.MaxDiscount, TariffIDs: ids, FirstPurchaseOnly: p.FirstPurchaseOnly != 0, NewUsersOnly: p.NewUsersOnly != 0, Enabled: p.Enabled != 0, Status: st, CreatedAt: store.Time(p.CreatedAt), CreatedBy: func() *int64 {
		if p.CreatedBy.Valid {
			x := p.CreatedBy.Int64
			return &x
		}
		return nil
	}()}
}

// validatePromoBody checks a promo code's body against itself and against the code it
// changes (old; the zero value for a new code). A refusal is the 422 of the field at fault,
// so the form shows it there.
func validatePromoBody(in PromoBody, now time.Time, old db.PromoCode) error {
	if promo.Normalize(in.Code) == "" {
		return fieldErr("body.code", "bad_code")
	}
	if err := promoTypeErr(in); err != nil {
		return err
	}
	if err := promoDatesErr(in, now, old.EndsAt); err != nil {
		return err
	}
	return promoLimitsErr(in, old.UsedCount)
}

// promoTypeErr checks the value and the currency against the code's type.
func promoTypeErr(in PromoBody) error {
	switch in.Type {
	case "days":
		if in.Value > promo.MaxDays {
			return fieldErr("body.value", "bad_promo_days")
		}
	case "traffic":
		if in.Value < domain.MinGrantBytes || in.Value > domain.MaxGrantBytes {
			return fieldErr("body.value", "bad_traffic")
		}
	case "percent":
		if in.Value < 1 || in.Value > 100 {
			return fieldErr("body.value", "bad_percent")
		}
		if in.Currency != "" && in.Currency != "RUB" && in.Currency != "XTR" {
			return fieldErr("body.currency", "bad_currency")
		}
		// Sums are in the currency's smallest unit: kopecks and Stars do not compare.
		if in.Currency == "" && (in.MinOrder > 0 || in.MaxDiscount > 0) {
			return fieldErr("body.currency", "promo_sum_needs_currency")
		}
	case "fixed":
		if in.Currency != "RUB" && in.Currency != "XTR" {
			return fieldErr("body.currency", "bad_currency")
		}
	default:
		return fieldErr("body.type", "bad_type")
	}
	return nil
}

// promoDatesErr checks the dates. An end in the past is refused only when it is being set:
// a code that ended keeps its end through any other change (renamed, switched off).
func promoDatesErr(in PromoBody, now time.Time, end sql.NullInt64) error {
	if in.StartsAt != nil && in.EndsAt != nil && *in.StartsAt >= *in.EndsAt {
		return fieldErr("body.ends_at", "bad_dates")
	}
	kept := in.EndsAt != nil && end.Valid && *in.EndsAt == end.Int64
	if in.EndsAt != nil && !kept && *in.EndsAt <= now.Unix() {
		return fieldErr("body.ends_at", "ends_at_past")
	}
	return nil
}

// promoLimitsErr checks the limits, used being the uses the code has already counted.
func promoLimitsErr(in PromoBody, used int64) error {
	switch {
	case in.MaxUses != nil && *in.MaxUses < used:
		return fieldErr("body.max_uses", "max_uses_below_used")
	case in.Value < 1:
		return fieldErr("body.value", "bad_value")
	case in.PerUserLimit < 1:
		return fieldErr("body.per_user_limit", "bad_value")
	case in.DiscountTtl < 0 || in.DiscountTtl > promo.MaxDiscountTTL:
		return fieldErr("body.discount_ttl", "bad_value")
	case in.MinOrder < 0:
		return fieldErr("body.min_order", "bad_value")
	case in.MaxDiscount < 0:
		return fieldErr("body.max_discount", "bad_value")
	case in.PoolID != nil && (in.Type != "traffic" || *in.PoolID < 1):
		return fieldErr("body.pool_id", "bad_pool")
	case in.NewUsersOnly && (in.Type == "days" || in.Type == "traffic"):
		return fieldErr("body.new_users_only", "new_users_only_not_supported_for_bonus")
	case slices.ContainsFunc(in.TariffIDs, func(id int64) bool { return id <= 0 }):
		return fieldErr("body.tariff_ids", "bad_tariff_ids")
	}
	return nil
}

// promoReferencesErr checks, on q's transaction, that the group and the plans the code
// names exist, archived plans too; the group stays until the transaction ends. A missing
// one is its field's 422; a database that failed to answer is its own error (500).
func promoReferencesErr(ctx context.Context, q *db.Queries, in PromoBody) error {
	if in.PoolID != nil {
		found, err := q.LockTrafficPools(ctx, []int64{*in.PoolID})
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return fieldErr("body.pool_id", "pool_not_found")
		}
	}
	ids := slices.Compact(slices.Sorted(slices.Values(in.TariffIDs)))
	if len(ids) == 0 {
		return nil
	}
	found, err := q.ListTariffIDs(ctx, ids)
	if err != nil {
		return err
	}
	if len(found) != len(ids) {
		return fieldErr("body.tariff_ids", "bad_tariff_ids")
	}
	return nil
}

// promoParams is the row of a promo code as its checked body sets it.
func promoParams(in PromoBody, now time.Time, createdBy sql.NullInt64) db.CreatePromoCodeParams {
	if in.Type != "fixed" && in.Type != "percent" {
		in.Currency = ""
	}
	return db.CreatePromoCodeParams{Code: promo.Normalize(in.Code), Name: strings.TrimSpace(in.Name), Description: strings.TrimSpace(in.Description), Type: in.Type, Value: in.Value, Currency: in.Currency, StartsAt: domain.NullInt(in.StartsAt), EndsAt: domain.NullInt(in.EndsAt), MaxUses: domain.NullInt(in.MaxUses), PerUserLimit: in.PerUserLimit, DiscountTtl: in.DiscountTtl, MinOrder: in.MinOrder, MaxDiscount: in.MaxDiscount, TariffIds: promoTariffIDs(in.TariffIDs), PoolID: domain.NullInt(in.PoolID), FirstPurchaseOnly: domain.Flag(in.FirstPurchaseOnly), NewUsersOnly: domain.Flag(in.NewUsersOnly), Enabled: domain.Flag(in.Enabled), CreatedAt: now.Unix(), CreatedBy: createdBy}
}

// promoTariffIDs is the JSON array promo_codes.tariff_ids keeps: [] for a code of any plan.
func promoTariffIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// promoSaveErr is the answer to a promo code that failed to save: a code another one has
// is its field's 422; the rest is as it came (a refusal, a database error).
func promoSaveErr(err error) error {
	switch {
	case store.IsUnique(err):
		return fieldErr("body.code", "duplicate_code")
	case errors.Is(err, sql.ErrNoRows):
		return huma.Error404NotFound("not_found")
	}
	return err
}

// promoCodesPage reads the page: every code by offset for the admin, for an addon those its grant
// opens, with a cursor.
func (h *handlers) promoCodesPage(ctx context.Context, in *promoListInput) (promoCodesPage, error) {
	if opens, ok := v3auth.ListFilterOf(ctx); ok {
		return h.openPromocodes(ctx, in, opens)
	}
	if err := adminPage(in.Cursor); err != nil {
		return promoCodesPage{}, err
	}
	rows, err := h.d.Store.Q.ListPromoCodes(ctx, db.ListPromoCodesParams{Lim: in.Limit, RowOffset: in.Offset})
	if err != nil {
		return promoCodesPage{}, err
	}
	total, err := h.d.Store.Q.CountPromoCodes(ctx)
	return promoCodesPage{rows: rows, total: total}, err
}

func (h *handlers) listPromocodes(ctx context.Context, in *promoListInput) (*promoListOutput, error) {
	page, err := h.promoCodesPage(ctx, in)
	if err != nil {
		return nil, err
	}
	o := &promoListOutput{}
	o.Body.Total, o.Body.NextCursor = page.total, page.next
	// An empty list is [], not null: the page reads its length.
	o.Body.Items = make([]PromoCodeView, 0, len(page.rows))
	for _, p := range page.rows {
		o.Body.Items = append(o.Body.Items, promoView(p, h.d.Now()))
	}
	return o, nil
}
func (h *handlers) createPromocode(ctx context.Context, in *struct{ Body PromoBody }) (*promoOneOutput, error) {
	now := h.d.Now()
	if err := validatePromoBody(in.Body, now, db.PromoCode{}); err != nil {
		return nil, err
	}
	admin := sessionOf(ctx).AdminID
	// An addon's request has no admin (AdminID 0): the code is nobody's, not a missing admin's.
	p := promoParams(in.Body, now, sql.NullInt64{Int64: admin, Valid: admin != 0})
	var x db.PromoCode
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if err := promoReferencesErr(ctx, q, in.Body); err != nil {
			return err
		}
		if err := addonCodeWithinCaps(ctx, db.PromoCode{Type: p.Type, Value: p.Value, MaxUses: p.MaxUses}); err != nil {
			return err
		}
		var err error
		if x, err = q.CreatePromoCode(ctx, p); err != nil {
			return err
		}
		action.Created(ctx, v3auth.ResourcePromocode, x.ID)
		return nil
	})
	if err != nil {
		return nil, promoSaveErr(err)
	}
	h.audit(ctx, admin, "promocode.create", "promocode", strconv64(x.ID), map[string]any{"code": x.Code})
	return &promoOneOutput{Body: promoView(x, now)}, nil
}
func strconv64(v int64) string { return fmt.Sprintf("%d", v) }

// updatePromocode checks the change against the code as its transaction reads it: the uses
// counted meanwhile and the end it has cannot slip between the check and the write.
func (h *handlers) updatePromocode(ctx context.Context, in *struct {
	ID   int64 `path:"id"`
	Body PromoBody
}) (*promoOneOutput, error) {
	now := h.d.Now()
	var u db.PromoCode
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		old, err := q.GetPromoCode(ctx, in.ID)
		if err != nil {
			return err
		}
		if old.Deleted != 0 {
			return sql.ErrNoRows
		}
		if err := validatePromoBody(in.Body, now, old); err != nil {
			return err
		}
		if err := promoReferencesErr(ctx, q, in.Body); err != nil {
			return err
		}
		p := promoParams(in.Body, now, old.CreatedBy)
		if err := addonCodeWithinCaps(ctx, db.PromoCode{Type: p.Type, Value: p.Value, MaxUses: p.MaxUses}); err != nil {
			return err
		}
		u, err = q.UpdatePromoCode(ctx, db.UpdatePromoCodeParams{Code: p.Code, Name: p.Name, Description: p.Description, Type: p.Type, Value: p.Value, Currency: p.Currency, StartsAt: p.StartsAt, EndsAt: p.EndsAt, MaxUses: p.MaxUses, PerUserLimit: p.PerUserLimit, DiscountTtl: p.DiscountTtl, MinOrder: p.MinOrder, MaxDiscount: p.MaxDiscount, TariffIds: p.TariffIds, PoolID: p.PoolID, FirstPurchaseOnly: p.FirstPurchaseOnly, NewUsersOnly: p.NewUsersOnly, Enabled: p.Enabled, ID: in.ID})
		return err
	})
	if err != nil {
		return nil, promoSaveErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "promocode.update", "promocode", strconv64(in.ID), nil)
	return &promoOneOutput{Body: promoView(u, now)}, nil
}

// enablePromocode switches a code on or off. An addon switches a code on only within its
// caps, checked on the switch's own transaction (addonEnableWithinCaps).
func (h *handlers) enablePromocode(ctx context.Context, in *struct {
	ID   int64 `path:"id"`
	Body struct {
		Enabled bool `json:"enabled"`
	}
}) (*promoOneOutput, error) {
	var p db.PromoCode
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if in.Body.Enabled {
			if err := addonEnableWithinCaps(ctx, q, in.ID); err != nil {
				return err
			}
		}
		n, err := q.SetPromoEnabled(ctx, db.SetPromoEnabledParams{ID: in.ID, Enabled: domain.Flag(in.Body.Enabled)})
		if err != nil {
			return err
		}
		if n != 1 {
			return sql.ErrNoRows
		}
		p, err = q.GetPromoCode(ctx, in.ID)
		return err
	})
	if err != nil {
		return nil, promoSaveErr(err)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "promocode.enabled", "promocode", strconv64(in.ID), map[string]any{"enabled": in.Body.Enabled})
	return &promoOneOutput{Body: promoView(p, h.d.Now())}, nil
}
func (h *handlers) deletePromocode(ctx context.Context, in *struct {
	ID int64 `path:"id"`
}) (*struct{}, error) {
	if err := h.changeRow(ctx, func(q *db.Queries) (int64, error) { return q.DeletePromoCode(ctx, in.ID) }); err != nil {
		return nil, err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "promocode.delete", "promocode", strconv64(in.ID), nil)
	return &struct{}{}, nil
}

// redemptionsPage reads the page of the history q finds, as promoCodesPage.
func (h *handlers) redemptionsPage(ctx context.Context, in *promoRedemptionsInput, q string) (redemptionsPage, error) {
	if opens, ok := v3auth.ListFilterOf(ctx); ok {
		return h.openRedemptions(ctx, in, q, opens)
	}
	if err := adminPage(in.Cursor); err != nil {
		return redemptionsPage{}, err
	}
	rows, err := h.d.Store.Q.ListPromoRedemptionsWithCode(ctx, db.ListPromoRedemptionsWithCodeParams{Q: q, ByCode: true, Lim: in.Limit, RowOffset: in.Offset})
	if err != nil {
		return redemptionsPage{}, err
	}
	total, err := h.d.Store.Q.CountPromoRedemptions(ctx, db.CountPromoRedemptionsParams{Q: q, ByCode: true})
	return redemptionsPage{rows: rows, total: total}, err
}

func (h *handlers) listPromocodeRedemptions(ctx context.Context, in *promoRedemptionsInput) (*promoRedemptionsOutput, error) {
	// The search goes to the database: a filter of the loaded page alone found only part.
	q := strings.TrimSpace(in.Q)
	if err := addonRedemptionSearch(ctx, q); err != nil {
		return nil, err
	}
	page, err := h.redemptionsPage(ctx, in, q)
	if err != nil {
		return nil, err
	}
	o := &promoRedemptionsOutput{}
	o.Body.Total, o.Body.NextCursor = page.total, page.next
	o.Body.Items = make([]PromoRedemptionView, 0, len(page.rows))
	for _, row := range page.rows {
		r := row
		o.Body.Items = append(o.Body.Items, PromoRedemptionView{ID: r.ID, PromoID: r.PromoID, UserID: func() *int64 {
			if r.UserID.Valid {
				x := r.UserID.Int64
				return &x
			}
			return nil
		}(), TgID: r.TgID, PaymentID: func() *int64 {
			if r.PaymentID.Valid {
				x := r.PaymentID.Int64
				return &x
			}
			return nil
		}(), Status: r.Status, RedeemedAt: store.Time(r.RedeemedAt), ExpiresAt: store.TimePtr(r.ExpiresAt), Days: r.Days, Bytes: r.Bytes, DiscountAmount: r.DiscountAmount, OriginalAmount: r.OriginalAmount, FinalAmount: r.FinalAmount, Currency: r.Currency, Code: row.Code})
	}
	return o, nil
}
func (h *handlers) promocodeStats(ctx context.Context, _ *struct{}) (*promoStatsOutput, error) {
	if opens, ok := v3auth.ListFilterOf(ctx); ok && !opens.All {
		return h.ownPromoStats(ctx, opens.OwnIID)
	}
	st, e := h.d.Store.Q.PromoStats(ctx)
	if e != nil {
		return nil, e
	}
	n, e := h.d.Store.Q.CountPromoCodes(ctx)
	if e != nil {
		return nil, e
	}
	now := sql.NullInt64{Int64: h.d.Now().Unix(), Valid: true}
	active, e := h.d.Store.Q.CountActivePromoCodes(ctx, now)
	if e != nil {
		return nil, e
	}
	return &promoStatsOutput{Body: PromoStatsView{PromoCodes: n, Active: active, SuccessfulActivations: st.SuccessfulActivations, BonusDays: st.BonusDays, BonusBytes: st.BonusBytes, DiscountAmount: st.DiscountAmount, DiscountOrders: st.DiscountOrders}}, nil
}
