package telegrambot

import (
	"context"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

const cmdTrial = "tr"

// trialScreen is "tr": it gives the free trial, or shows the ways to pay for a priced one.
func trialScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	if !t.trialPriced() {
		return b.takeTrial(ctx, t), nil
	}
	offer, err := b.trialOffer(ctx, t)
	if err != nil {
		return Screen{}, err
	}
	if offer == nil {
		return t.said(t.W.TrialUsed, cmdMenu), nil
	}
	text := strings.Join([]string{bold(t.W.TrialTitle), safe(offer.Summary), "", safe(t.W.PayHow)}, "\n")
	return Screen{HTML: text, Keyboard: &tgapi.Keyboard{InlineKeyboard: append(payRows(t.W, "tp:", "", offer.Prices), t.backRow(cmdMenu))}}, nil
}

// takeTrial takes the trial for nothing. The panel is asked where the shop has no trial too: it
// tells one that is off from one whose price nobody takes now.
func (b *Bot) takeTrial(ctx context.Context, t *Turn) Screen {
	given, err := b.d.API.Trial(ctx, t.Acc)
	if err == nil {
		return t.given(t.W.TrialDone, given)
	}
	switch refusedFor(err) {
	case "trial_used":
		return t.said(t.W.TrialUsed, cmdMenu)
	case "trial_off":
		return t.said(t.W.TrialOff, cmdMenu)
	case "trial_paid":
		return t.said(t.W.PayUnavailable, cmdMenu)
	}
	b.d.Log.Warn("the trial is not given", "err", err)
	return t.said(t.W.TrialFail, cmdMenu)
}

// trialInvoiceScreen is "tp:<method>": the invoice of the trial.
func trialInvoiceScreen(ctx context.Context, b *Bot, t *Turn, code string) (Screen, error) {
	if !t.trialPriced() {
		return t.said(t.W.TrialOff, cmdMenu), nil
	}
	offer, err := b.trialOffer(ctx, t)
	if err != nil {
		return Screen{}, err
	}
	if offer == nil {
		return t.said(t.W.TrialUsed, cmdMenu), nil
	}
	return b.pay(ctx, t, purchase{offer: *offer, title: t.W.TrialTitle + " · " + offer.Title, done: t.W.PayNew,
		gone: t.W.TrialOff, code: code, back: cmdTrial}), nil
}

// trialPriced: there is a trial, and it is bought.
func (t *Turn) trialPriced() bool { return t.Shop.Trial != nil && t.Shop.Trial.Paid }

// trialOffer is the trial the account may buy, nil when it had one or is a customer already.
func (b *Bot) trialOffer(ctx context.Context, t *Turn) (*api.Offer, error) {
	offers, err := b.d.API.Offers(ctx, t.Acc, api.ListAccountOffersQuery{Kind: offerTrial})
	if err != nil || len(offers) == 0 {
		return nil, err
	}
	return &offers[0], nil
}
