package billing

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
)

// A payment adapter as billing sees it, whatever protocol it speaks: what it is asked (adapter)
// and how its failure is read (adapterError). The adapters of protocol v1 are in adapter_v1.go,
// those of v3 in adapter_v3.go; which of the two an id speaks is said here (adapter).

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
	// refund gives money of an invoice back, once per key however often it is asked.
	refund(ctx context.Context, r adapterRefund) error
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

// adapterRefund is money of an invoice to give back.
type adapterRefund struct {
	PaymentID  int64
	ExternalID string
	Amount     int64
	Currency   string
	Key        string // the idempotency key, the same at every attempt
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

// adapter is the payment adapter id, whether it runs or not; errAddonOff when no protocol has it.
// One installed by protocol v3 is asked by it alone, silent or not: the container of v1 may still
// run under the same name with a live key.
func (s *Service) adapter(ctx context.Context, id string) (adapter, error) {
	moved, err := s.onV3(ctx, id)
	if err != nil {
		return nil, err
	}
	if moved[id] {
		return adapterV3{methods: s.d.Methods, id: id}, nil
	}
	if s.d.Addons == nil {
		return nil, errAddonOff
	}
	return adapterV1{s: s, id: id}, nil
}

// adapterInfo is how the payment adapter id describes itself.
func (s *Service) adapterInfo(ctx context.Context, id string) (adapterInfo, error) {
	a, err := s.adapter(ctx, id)
	if err != nil {
		return adapterInfo{}, err
	}
	return a.info(ctx)
}

// onV3 are those of ids that protocol v3 has, in one query; none while it is off in the panel.
func (s *Service) onV3(ctx context.Context, ids ...string) (map[string]bool, error) {
	if s.d.Methods == nil || len(ids) == 0 {
		return nil, nil
	}
	installed, err := s.d.Store.Q.ListAddonsOnV3(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("the protocol of the payment adapters: %w", err)
	}
	moved := make(map[string]bool, len(installed))
	for _, id := range installed {
		moved[id] = true
	}
	return moved, nil
}

// readyAdapters are the adapters of both protocols that take rubles now, by id. What cannot be
// read is not offered.
func (s *Service) readyAdapters(ctx context.Context) map[string]adapterInfo {
	ready := s.readyV1(ctx)
	if s.d.Methods == nil {
		return ready
	}
	moved, err := s.onV3(ctx, slices.Collect(maps.Keys(ready))...)
	if err != nil {
		s.warnUnread(ctx, err)
		return nil
	}
	methods, err := s.d.Methods.Methods(ctx)
	if err != nil {
		s.warnUnread(ctx, err)
	}
	out := make(map[string]adapterInfo, len(ready)+len(methods))
	for id, info := range ready {
		if !moved[id] {
			out[id] = info
		}
	}
	for _, m := range methods {
		if m.Ready("RUB") {
			out[m.IID] = infoV3(m)
		}
	}
	return out
}

// describe is how the adapters ids describe themselves, by id, without one that did not say. The
// ones of protocol v3 are read at once.
func (s *Service) describe(ctx context.Context, ids []string) map[string]adapterInfo {
	infos := make(map[string]adapterInfo, len(ids))
	if len(ids) == 0 {
		return infos
	}
	moved, err := s.onV3(ctx, ids...)
	if err != nil {
		s.warnUnread(ctx, err)
		return infos
	}
	if len(moved) > 0 {
		methods, err := s.d.Methods.Methods(ctx)
		if err != nil {
			s.warnUnread(ctx, err)
		}
		for _, m := range methods {
			if moved[m.IID] {
				infos[m.IID] = infoV3(m)
			}
		}
	}
	if s.d.Addons == nil {
		return infos
	}
	for _, id := range ids {
		if moved[id] {
			continue
		}
		// The marketplace keeps the description of a build once it has it.
		if info, err := (adapterV1{s: s, id: id}).info(ctx); err == nil {
			infos[id] = info
		}
	}
	return infos
}

// warnUnread logs that the payment methods could not be read, unless the caller just left.
func (s *Service) warnUnread(ctx context.Context, err error) {
	if ctx.Err() == nil {
		s.d.Log.Warn("billing: payment methods unreadable", "err", err)
	}
}
