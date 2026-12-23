package telegrambot

import (
	"context"
	"fmt"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
	"mikan/internal/tgapi"
)

// historyShown is how many of the latest changes the balance's screen lists.
const historyShown = 5

// The kinds of a change of the balance; any other is the admin's hand.
const (
	entryTopup  = "topup"
	entrySpend  = "spend"
	entryRefund = "refund"
)

// balanceScreen is "bl": what is on the balance and its latest changes.
func balanceScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	on := t.onBalance()
	if on == nil {
		return t.said(t.W.BalanceOff, cmdMenu), nil
	}
	lines := []string{bold(fmt.Sprintf(t.W.BalanceTitle, t.price(*on))), ""}
	history, err := b.d.API.BalanceHistory(ctx, t.Acc, historyShown)
	if err != nil {
		b.d.Log.Warn("the history of a balance", "err", err)
	}
	for _, entry := range history {
		lines = append(lines, safe(balanceLine(t.W, entry)))
	}
	if len(history) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, safe(t.W.BalanceHint))
	return Screen{HTML: t.WithNotice(strings.Join(lines, "\n")), Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{
		{{Text: t.W.TopupButton, CallbackData: cmdTopup}}, t.backRow(cmdMenu)}}}, nil
}

// balanceLine is one change of the balance as its screen lists it.
func balanceLine(w *bottext.WordTable, entry api.BalanceEntry) string {
	sign, amount := "+", entry.Amount.Minor
	if amount < 0 {
		sign, amount = "−", -amount
	}
	line := sign + w.Price(amount, entry.Amount.Currency) + " · " + entryKind(w, entry.Kind)
	if entry.Note != "" {
		line += " · " + entry.Note
	}
	return line
}

func entryKind(w *bottext.WordTable, kind string) string {
	switch kind {
	case entryTopup:
		return w.OpTopup
	case entrySpend:
		return w.OpSpend
	case entryRefund:
		return w.OpRefund
	}
	return w.OpAdjust
}

// onBalance is what the account has on its balance, nil while the admin keeps the balance off.
func (t *Turn) onBalance() *api.Money {
	if t.Account.Balance == nil || !t.Account.Balance.Enabled {
		return nil
	}
	return t.Account.Balance.Amount
}

func (t *Turn) price(m api.Money) string { return t.W.Price(m.Minor, m.Currency) }

func bold(text string) string { return "<b>" + safe(text) + "</b>" }
