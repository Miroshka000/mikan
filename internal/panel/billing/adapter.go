package billing

import (
	"context"
	"errors"
	"net/http"
	"slices"
)

// A payment adapter as billing sees it, whatever protocol it speaks: what it is asked (adapter)
// and how its failure is read (adapterError). The adapters of protocol v1 are in adapter_v1.go.

// adapter is what billing asks a payment adapter. An error is an adapterError when the adapter
// or its provider failed; any other is an answer the panel cannot read, or a failure of the
// panel's own.
type adapter interface {
	// info is how the adapter describes itself. It takes none of the adapter's settings.
	info(ctx context.Context) (adapterInfo, error)
	// invoice opens an invoice at the provider.
	invoice(ctx context.Context, o adapterOrder) (adapterInvoice, error)
	// status is what the provider says of an invoice now.
	status(ctx context.Context, externalID string) (adapterStatus, error)
	// webhook hands over the provider's notification and gets the invoice it is about, "" for
	// one to ignore; the invoice's status is asked before anything is trusted. errAddonOff: the
	// adapter is not there to take it.
	webhook(ctx context.Context, n adapterNotice) (externalID string, err error)
	// refund gives amount back for an invoice, once per key however often it is asked.
	refund(ctx context.Context, externalID string, amount int64, key string) error
}

// adapterInfo is how an adapter describes itself.
type adapterInfo struct {
	name         func(lang string) string // for buyers; "" when it has none
	capabilities []string
}

func (i adapterInfo) can(capability string) bool { return slices.Contains(i.capabilities, capability) }

// What an adapter may be able to do (adapterInfo.can).
const (
	capRefund          = "refund"           // give a payment's money back
	capReceiptEmail    = "receipt_email"    // send the receipt to the buyer's address
	capBrowserCheckout = "browser_checkout" // open the payment in a browser without Telegram

	// telegramBuyer: the provider takes a payment from the payer's Telegram account (Tribute).
	// Every invoice carries the buyer's Telegram id, so the adapter is offered only to a buyer
	// who has one, in the bot and the Mini App.
	telegramBuyer = "telegram_buyer"
)

// adapterOrder is an invoice an adapter is asked to open.
type adapterOrder struct {
	PaymentID       int64
	Key             string // the idempotency key, the same at every attempt
	Amount          int64
	Currency        string
	Description     string
	ReturnURL       string // where the buyer comes back to
	WebhookURL      string // where the provider sends its notifications
	ReceiptEmail    string // with capReceiptEmail only
	BrowserCheckout bool   // with capBrowserCheckout only
	TgID            int64  // the buyer's Telegram account, with telegramBuyer only
}

// adapterInvoice is an invoice opened at the provider.
type adapterInvoice struct {
	ExternalID string
	PayURL     string
}

// adapterStatus is an invoice at the provider: pending, paid, canceled or refunded (the money
// went back, from the dashboard or by a chargeback), with what was paid.
type adapterStatus struct {
	Status   string
	Amount   int64
	Currency string
}

// adapterNotice is a provider's notification as it came, with the address it came from.
type adapterNotice struct {
	RemoteIP string
	Header   http.Header
	Body     []byte
}

// adapterError is a failure of an adapter or of its provider.
type adapterError struct {
	Code  string // short and free of secrets: the payment keeps it for the admin (errCode)
	Retry bool   // the adapter or its provider is down; false: it refused, and would again
	Err   error  // the failure in the protocol's own words, for the log
}

func (e *adapterError) Error() string { return e.Err.Error() }

func (e *adapterError) Unwrap() error { return e.Err }

// adapterRefusal is the refusal of an adapter in err; ok is false for any other failure, which
// may pass.
func adapterRefusal(err error) (e *adapterError, ok bool) {
	ok = errors.As(err, &e) && !e.Retry
	return e, ok
}

// errAddonOff: there is no adapter to ask.
var errAddonOff = errors.New("addon_off")

// adapter is the payment adapter id, whether it runs or not; errAddonOff in a panel without the
// marketplace.
func (s *Service) adapter(id string) (adapter, error) {
	if s.d.Addons == nil {
		return nil, errAddonOff
	}
	return adapterV1{s: s, id: id}, nil
}

// adapterInfo is how the payment adapter id describes itself.
func (s *Service) adapterInfo(ctx context.Context, id string) (adapterInfo, error) {
	a, err := s.adapter(id)
	if err != nil {
		return adapterInfo{}, err
	}
	return a.info(ctx)
}
