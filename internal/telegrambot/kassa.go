package telegrambot

import (
	"context"
	"errors"
	"time"
)

const (
	// kassaCalls is how many invoices wait for a payment addon at once. It may take the panel 40 seconds
	// to give up on one, and the panel works on three calls of an addon at a time (calls_at_once): the
	// third is left to everybody who is not paying.
	kassaCalls = 2
	// kassaWait is how long another buyer waits for a place: one that answers frees it in a second.
	kassaWait = 5 * time.Second
)

var errKassaBusy = errors.New("the payment addons do not answer the invoices before this one")

// invoice opens the invoice of r. One of a payment addon takes its turn among them.
func (b *Bot) invoice(ctx context.Context, acc string, r InvoiceRequest) (Invoice, error) {
	if r.Method == methodStars || r.Method == methodBalance {
		return b.d.API.Invoice(ctx, acc, r)
	}
	late := time.NewTimer(kassaWait)
	defer late.Stop()
	select {
	case b.kassa <- struct{}{}:
		defer func() { <-b.kassa }()
		return b.d.API.Invoice(ctx, acc, r)
	case <-late.C:
		return Invoice{}, errKassaBusy
	case <-ctx.Done():
		return Invoice{}, ctx.Err()
	}
}
