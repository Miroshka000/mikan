package tgbot

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
)

// promoPanel answers whether the Mini App takes the account's promo codes.
type promoPanel struct {
	Backend
	on  bool
	err error
}

func (p promoPanel) PromoCodes(context.Context, int64) (bool, error) { return p.on, p.err }

// The menu's «Promo codes» button follows the panel's answer; a panel that cannot answer (one
// older than the question, a failure) leaves the button there, as before it was asked.
func TestPromoCodesButton(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, c := range []struct {
		panel promoPanel
		want  bool
	}{
		{promoPanel{on: true}, true},
		{promoPanel{on: false}, false},
		{promoPanel{err: errors.New("no method PromoCodes")}, true},
	} {
		b := &Bot{d: Deps{Backend: c.panel, Log: log}}
		if got := b.promoCodes(context.Background(), 555); got != c.want {
			t.Errorf("%+v: the button %v, want %v", c.panel, got, c.want)
		}
	}
}
