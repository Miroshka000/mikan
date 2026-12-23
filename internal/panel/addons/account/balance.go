package account

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/store/db"
)

// A field that may be null and holds an object is not required: the schema of an object says no null,
// and a client then takes the field for one that may be missing.

// AccountBalance is the internal balance of the account. While the admin keeps the balance off it
// says that alone.
type AccountBalance struct {
	Enabled  bool   `json:"enabled"`
	Amount   Money  `json:"amount" required:"false"`
	TopupMin *Money `json:"topup_min" required:"false" doc:"Не меньше этого за одно пополнение; null — границы нет"`
	TopupMax *Money `json:"topup_max" required:"false" doc:"Не больше этого за одно пополнение; null — границы нет"`
}

// MarshalJSON writes a balance that is off as {"enabled": false}.
func (b AccountBalance) MarshalJSON() ([]byte, error) {
	if !b.Enabled {
		return []byte(`{"enabled":false}`), nil
	}
	type fields AccountBalance
	return json.Marshal(fields(b))
}

// BalanceEntry is a change of the balance.
type BalanceEntry struct {
	ID     int64     `json:"id"`
	Kind   string    `json:"kind" enum:"topup,spend,refund,adjust" doc:"adjust — правка админа"`
	Amount Money     `json:"amount" doc:"У списания меньше нуля"`
	Note   string    `json:"note" doc:"Пометка для подписчика; пусто — её нет"`
	At     time.Time `json:"at"`
}

// AccountTopup is a top-up of the balance by a transfer.
type AccountTopup struct {
	Topup   int64  `json:"topup" doc:"id пополнения"`
	Status  string `json:"status" enum:"draft,pending,approved,rejected"`
	Amount  *Money `json:"amount" required:"false" doc:"null — сумму ещё не назвали"`
	Details string `json:"details" doc:"Реквизиты словами админа"`
}

// balanceConfig is the admin's setup of the balance; false while it is off. Settings that do not
// read are an error here, not a balance that is off.
func (s *Service) balanceConfig(ctx context.Context) (billing.BalanceConfig, bool, error) {
	cfg, err := s.d.Billing.LoadConfig(ctx)
	return cfg.Balance, err == nil && cfg.Balance.On(), err
}

// Balance is the balance of the account tgID.
func (s *Service) Balance(ctx context.Context, tgID int64) (AccountBalance, error) {
	cfg, on, err := s.balanceConfig(ctx)
	if err != nil || !on {
		return AccountBalance{}, err
	}
	amount, err := s.d.Billing.BalanceOf(ctx, tgID)
	if err != nil {
		return AccountBalance{}, err
	}
	bound := func(minor int64) *Money {
		if minor == 0 {
			return nil
		}
		m := MoneyOf(minor, cfg.Currency)
		return &m
	}
	return AccountBalance{Enabled: true, Amount: MoneyOf(amount, cfg.Currency), TopupMin: bound(cfg.Min), TopupMax: bound(cfg.Max)}, nil
}

// History is a page of the changes of the balance of tgID, the newest first: up to limit older than
// the one with the id before, 0 for the first page. next is before of the following page, 0 after the
// last one. It is empty while the balance is off.
func (s *Service) History(ctx context.Context, tgID, before int64, limit int32) (page []BalanceEntry, next int64, err error) {
	cfg, on, err := s.balanceConfig(ctx)
	if err != nil || !on {
		return []BalanceEntry{}, 0, err
	}
	ops, err := s.d.Store.Q.ListAccountBalanceOps(ctx, db.ListAccountBalanceOpsParams{TgID: tgID, Before: before, Lim: limit + 1})
	if err != nil {
		return nil, 0, err
	}
	if len(ops) > int(limit) {
		ops = ops[:limit]
		next = ops[limit-1].ID
	}
	page = make([]BalanceEntry, 0, len(ops))
	for _, op := range ops {
		page = append(page, BalanceEntry{ID: op.ID, Kind: op.Kind, Amount: MoneyOf(op.Amount, cfg.Currency), Note: op.Note, At: time.Unix(op.CreatedAt, 0).UTC()})
	}
	return page, next, nil
}

// Draft is the top-up of tgID that waits for its amount or for the picture of the transfer; nil when
// there is none or the balance is off.
func (s *Service) Draft(ctx context.Context, tgID int64) (*AccountTopup, error) {
	cfg, on, err := s.balanceConfig(ctx)
	if err != nil || !on {
		return nil, err
	}
	t, err := s.d.Store.Q.DraftTopupOf(ctx, tgID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := topupOf(t, cfg.Details)
	return &out, nil
}

// topupOf is t with details, how to pay it.
func topupOf(t db.Topup, details string) AccountTopup {
	out := AccountTopup{Topup: t.ID, Status: t.Status, Details: details}
	if t.Amount != 0 {
		m := MoneyOf(t.Amount, t.Currency)
		out.Amount = &m
	}
	return out
}
