package telegrambot

import (
	"context"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

// The kinds of offers the core asks for (API.Offers) or looks for among the account's.
const (
	offerNew   = "new"
	offerTrial = "trial"
	offerFree  = "free"
)

// welcomeScreen is what an account without a subscription sees: what it may take and buy.
func (b *Bot) welcomeScreen(ctx context.Context, t *Turn) Screen {
	rows := b.trialRow(ctx, t)
	if b.offered(ctx, t, offerFree) != nil {
		rows = append(rows, t.freeRow())
	}
	if t.CanBuyNew() {
		rows = append(rows, []tgapi.Button{{Text: t.W.Buy, CallbackData: "b"}})
	}
	rows = append(rows, t.balanceRow()...)
	if btn, ok := t.SupportButton(); ok {
		rows = append(rows, []tgapi.Button{btn})
	}
	s := Screen{HTML: t.WithNotice(t.Text(TextWelcome, 0, map[string]string{"brand": t.Service.Brand}))}
	if rows != nil {
		s.Keyboard = &tgapi.Keyboard{InlineKeyboard: rows}
	}
	return s
}

// trialRow is the button of the trial, nothing when the account may not have it.
func (b *Bot) trialRow(ctx context.Context, t *Turn) [][]tgapi.Button {
	trial := b.offered(ctx, t, offerTrial)
	if trial == nil {
		return nil
	}
	label := t.W.Trial
	if price := cheapest(t.W, []api.Offer{*trial}); price != "" {
		label = fmt.Sprintf(t.W.TrialPaid, price)
	}
	return [][]tgapi.Button{{{Text: label, CallbackData: cmdTrial}}}
}

// offered is the offer of kind, the trial or the free plan, nil when the account may not have it.
// The menu does without its button when the panel does not say.
func (b *Bot) offered(ctx context.Context, t *Turn, kind string) *api.Offer {
	offers, err := b.d.API.Offers(ctx, t.Acc, api.ListAccountOffersQuery{Kind: kind})
	if err != nil {
		b.d.Log.Warn("the offers of the menu", "kind", kind, "err", err)
		return nil
	}
	if len(offers) == 0 {
		return nil
	}
	return &offers[0]
}
