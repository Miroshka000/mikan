package telegrambot

import (
	"context"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

// API is the panel as the screens ask it, a method an operation of the addon API. The context
// carries the interaction and the idempotency keys of the update (App.FromUpdate of the SDK); acc is
// the handle of the account, acc_…, and never a tg_id. A refusal is an *api.Error.
type API interface {
	Config(ctx context.Context) (BotConfig, error)
	Service(ctx context.Context) (Service, error)
	Shop(ctx context.Context) (api.Shop, error)

	// Account is the account with the sections of expand, a list with commas.
	Account(ctx context.Context, acc, expand string) (api.Account, error)
	// Membership with fresh asks Telegram past the panel's cache.
	Membership(ctx context.Context, acc string, fresh bool) (api.Membership, error)
	// Promocodes tells whether the Mini App takes the account's codes.
	Promocodes(ctx context.Context, acc string) (bool, error)
	// Offers of one kind: package, device, trial or free. "" are the tariffs, which expand has too.
	Offers(ctx context.Context, acc string, query api.ListAccountOffersQuery) ([]api.Offer, error)
	// BalanceHistory is the latest changes, the newest first.
	BalanceHistory(ctx context.Context, acc string, limit int64) ([]api.BalanceEntry, error)
	// TopupDraft is the top-up not sent yet, nil without one.
	TopupDraft(ctx context.Context, acc string) (*api.AccountTopup, error)
	UnbindState(ctx context.Context, user int64) (api.UnbindState, error)
	ReissueState(ctx context.Context, user int64) (api.ReissueState, error)

	SetMenu(ctx context.Context, acc string, message int64) error
	SetCurrent(ctx context.Context, acc string, user int64) error
	TagCampaign(ctx context.Context, acc, campaign string) error
	Unbind(ctx context.Context, acc string, user, device int64) error
	// Reissue gives the subscription a new link, which the panel sends itself.
	Reissue(ctx context.Context, acc string, user int64) error
	// Unlink asks the owner whether to take the subscription off the account: the panel puts the
	// question, and the call is back before the answer.
	Unlink(ctx context.Context, user int64) error

	Invoice(ctx context.Context, acc string, r InvoiceRequest) (Invoice, error)
	Trial(ctx context.Context, acc string) (Given, error)
	FreePlan(ctx context.Context, acc string) (Given, error)
	// StartTopup opens a top-up instead of the one there was; amount nil: not named yet.
	StartTopup(ctx context.Context, acc string, amount *api.Money) (api.AccountTopup, error)
	SetTopupAmount(ctx context.Context, acc string, topup int64, amount api.Money) (api.AccountTopup, error)
	CancelTopup(ctx context.Context, acc string, topup int64) error
	// SubmitTopup sends the top-up to the admin with the picture of the subscriber's message.
	SubmitTopup(ctx context.Context, acc string, topup, message int64) (api.AccountTopup, error)
}

// InvoiceRequest is what to buy and how to pay: an offer as the panel gave it and one of the
// methods of its prices.
type InvoiceRequest struct {
	Kind   string `json:"kind"`
	Offer  string `json:"offer"`
	User   int64  `json:"user,omitzero"` // 0 for a new subscription
	Method string `json:"method"`
}

// Invoice is an invoice of the panel. One paid from the balance is paid at once and has no PayURL.
type Invoice struct {
	Payment int64     `json:"payment"`
	Status  string    `json:"status"` // pending, paid
	Title   string    `json:"title"`
	Amount  api.Money `json:"amount"`
	PayURL  string    `json:"pay_url"`
}

// Given is a subscription given for nothing, Summary what it has in one line.
type Given struct {
	User    int64  `json:"user"`
	Summary string `json:"summary"`
}
