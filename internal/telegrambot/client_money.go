package telegrambot

import (
	"context"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

// The operations that buy, give and top up, each under the key of the update that asks for it: a tap
// that comes twice opens one invoice, and two taps ask with two keys.

func (p *client) Invoice(ctx context.Context, acc string, r InvoiceRequest) (Invoice, error) {
	body := api.AddonInvoiceInputBody{Kind: r.Kind, Offer: r.Offer, Method: r.Method}
	if r.User != 0 {
		body.User = &r.User
	}
	out, err := valueOf(p.c.Accounts.CreateAccountInvoice(ctx, acc, body))
	inv := Invoice{Status: out.Status, Title: out.Title, Amount: out.Amount}
	if out.Payment != nil {
		inv.Payment = *out.Payment
	}
	if out.PayURL != nil {
		inv.PayURL = *out.PayURL
	}
	return inv, err
}

func (p *client) Trial(ctx context.Context, acc string) (Given, error) {
	out, err := valueOf(p.c.Accounts.StartAccountTrial(ctx, acc))
	return Given{User: out.User, Summary: out.Summary}, err
}

func (p *client) FreePlan(ctx context.Context, acc string) (Given, error) {
	out, err := valueOf(p.c.Accounts.TakeAccountFreePlan(ctx, acc))
	return Given{User: out.User, Summary: out.Summary}, err
}

func (p *client) StartTopup(ctx context.Context, acc string, amount *api.Money) (api.AccountTopup, error) {
	var body api.AddonTopupInputBody
	if amount != nil {
		named := api.BalanceAmount(*amount)
		body.Amount = &named
	}
	return valueOf(p.c.Accounts.CreateAccountTopup(ctx, acc, body))
}

func (p *client) SetTopupAmount(ctx context.Context, acc string, topup int64, amount api.Money) (api.AccountTopup, error) {
	return valueOf(p.c.Accounts.UpdateAccountTopup(ctx, acc, topup, api.AddonTopupAmountInputBody{Amount: api.BalanceAmount(amount)}))
}

func (p *client) CancelTopup(ctx context.Context, acc string, topup int64) error {
	return p.c.Accounts.CancelAccountTopup(ctx, acc, topup)
}

func (p *client) SubmitTopup(ctx context.Context, acc string, topup, message int64) (api.AccountTopup, error) {
	return valueOf(p.c.Accounts.SubmitAccountTopup(ctx, acc, topup, api.AddonTopupPictureInputBody{MessageID: message}))
}
