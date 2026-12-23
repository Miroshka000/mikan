package billing

import (
	"context"
	"errors"
	"testing"

	"mikan/internal/panel/action"
	"mikan/internal/panel/settings"
)

// A credit goes on the balance with the addon's name in the history and tells the budget its sum in
// the same transaction; a balance that is off or kept in another currency takes none.
func TestCreditBalance(t *testing.T) {
	e := balanceEnv(t)
	ledger := new(action.Ledger)
	ctx := action.With(context.Background(), action.Call{Actor: action.Addon, Ledger: ledger})
	credit := Credit{TgID: 555, Amount: 700, Currency: "USD", From: "Cashback"}
	must(t, e.s.CreditBalance(ctx, credit))
	if spent := ledger.Spent()[action.Money]; spent != 700 {
		t.Errorf("told %d of the budget, want 700", spent)
	}
	other := credit
	other.Currency = "RUB"
	if err := e.s.CreditBalance(ctx, other); !errors.Is(err, ErrCreditCurrency) {
		t.Errorf("another currency: %v", err)
	}
	c := e.s.Config(ctx)
	c.Balance.Enabled = false
	must(t, settings.Set(ctx, settings.New(e.st.Q), KeyConfig, c))
	if err := e.s.CreditBalance(ctx, credit); !errors.Is(err, ErrBalanceOff) {
		t.Errorf("the balance is off: %v", err)
	}
	ops, err := e.s.BalanceHistory(ctx, 555, 10)
	must(t, err)
	if len(ops) != 1 || ops[0].Kind != OpTopup || ops[0].Amount != 700 || ops[0].Note != "Cashback" || ops[0].TopupID.Valid || ops[0].AdminID.Valid {
		t.Errorf("the history: %+v", ops)
	}
	if n, err := e.s.BalanceOf(ctx, 555); err != nil || n != 700 {
		t.Errorf("the balance: %d, %v", n, err)
	}
}
