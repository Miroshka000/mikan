package telegrambot

import (
	"context"
	"net/http"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

// money are the calls that buy, give and top up. The panel's client has no operations of them yet: each
// is refused as by a payment provider that does not answer, and the screens say so.
type money struct{}

func unavailable() error {
	return &api.Error{Code: string(addonauth.CodePaymentUnavailable), Status: http.StatusServiceUnavailable}
}

func (money) Invoice(context.Context, string, InvoiceRequest) (Invoice, error) {
	return Invoice{}, unavailable()
}

func (money) Trial(context.Context, string) (Given, error) { return Given{}, unavailable() }

func (money) FreePlan(context.Context, string) (Given, error) { return Given{}, unavailable() }

func (money) StartTopup(context.Context, string, *api.Money) (api.AccountTopup, error) {
	return api.AccountTopup{}, unavailable()
}

func (money) SetTopupAmount(context.Context, string, int64, api.Money) (api.AccountTopup, error) {
	return api.AccountTopup{}, unavailable()
}

func (money) CancelTopup(context.Context, string, int64) error { return unavailable() }

func (money) SubmitTopup(context.Context, string, int64, int64) (api.AccountTopup, error) {
	return api.AccountTopup{}, unavailable()
}
