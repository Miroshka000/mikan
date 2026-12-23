package v3pay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/addons/inbox"
)

// The lane of the payment adapters and its kinds (inbox.yaml).
const (
	lane = "payments"
	// point is what an adapter gets the items by: it is no permission, and what it reads of personal data
	// is counted under it.
	point = "payment.provider"

	kindCheck   = "payment.check"
	kindInvoice = "payment.invoice"
	kindStatus  = "payment.status"
	kindWebhook = "payment.webhook"
	kindRefund  = "payment.refund"
)

// What an adapter may do with an invoice, in capabilities of its manifest.
const (
	capReceiptEmail    = "receipt_email"
	capBrowserCheckout = "browser_checkout"
	capTelegramBuyer   = "telegram_buyer"
)

// item is what goes into the lane.
type item struct {
	id, kind string
	body     any
	// personal: body has a value in a field of class pii (points.yaml).
	personal bool
}

// itemID names an item of a payment, 0 for one of none: no other item ever has the name.
func itemID(kind string, payment int64) string {
	b := make([]byte, 8)
	// crypto/rand.Read does not return an error since Go 1.24: it crashes the program instead.
	_, _ = rand.Read(b)
	return "pay_" + strings.TrimPrefix(kind, "payment.") + "_" + strconv.FormatInt(payment, 10) + "_" + hex.EncodeToString(b)
}

// itemBody is what every item of the lane has.
type itemBody struct {
	Settings map[string]any `json:"settings"`
	// Secrets are the names of those with a value. The values never leave the panel (§8.14).
	Secrets []string `json:"secrets"`
}

// Check asks the adapter whether its provider takes the settings of p, saved or not, in place of
// configure and check (§8.14). The caller offers the secrets entered with them under the item's id
// (v3secrets.Service.Offer). A verdict without OK is a refusal, whether or not it has problems.
func (s *Service) Check(ctx context.Context, iid string, p inbox.Proposal) (inbox.Verdict, error) {
	id := p.ItemID
	if id == "" {
		id = itemID(kindCheck, 0)
	}
	body := itemBody{Settings: p.Values, Secrets: p.SecretsSet}
	if body.Settings == nil {
		body.Settings = map[string]any{}
	}
	if body.Secrets == nil {
		body.Secrets = []string{}
	}
	return ask(ctx, s, iid, item{id: id, kind: kindCheck, body: body}, func(result json.RawMessage) (inbox.Verdict, error) {
		verdict, err := inbox.VerdictOf(result)
		if err != nil {
			// The cause is what an answer no lane takes is of configure, so the settings read both alike.
			return inbox.Verdict{}, &Error{Code: CodeBadAnswer, Retry: true, cause: &inbox.AnswerError{Code: CodeBadAnswer, Retry: true}}
		}
		return verdict, nil
	})
}

// InvoiceRequest is an invoice to open. What only some adapters may have goes to them alone: the
// caller fills in what there is.
type InvoiceRequest struct {
	PaymentID int64
	// Key is the idempotency key, the same at every attempt.
	Key         string
	Amount      int64 // in hundredths
	Currency    string
	Description string
	ReturnURL   string // where the buyer comes back to
	WebhookURL  string // where the provider sends its notifications
	// ReceiptEmail and BrowserCheckout are of an order made on the website, TgID of a buyer in
	// Telegram.
	ReceiptEmail    string
	BrowserCheckout bool
	TgID            int64
}

type invoiceBody struct {
	itemBody
	PaymentID       int64  `json:"payment_id"`
	Key             string `json:"idempotency_key"`
	Amount          money  `json:"amount"`
	Description     string `json:"description"`
	ReturnURL       string `json:"return_url"`
	WebhookURL      string `json:"webhook_url"`
	ReceiptEmail    string `json:"receipt_email,omitempty"`
	BrowserCheckout bool   `json:"browser_checkout,omitempty"`
	TgID            int64  `json:"tg_id,omitempty"`
}

// Invoice opens an invoice at the provider. Whether the method may be offered now is the caller's to
// check (Method.Ready).
func (s *Service) Invoice(ctx context.Context, iid string, r InvoiceRequest) (Invoice, error) {
	a, err := s.adapter(ctx, iid)
	if err != nil {
		return Invoice{}, err
	}
	body := invoiceBody{itemBody: a.item(), PaymentID: r.PaymentID, Key: r.Key, Amount: money{r.Amount, r.Currency, moneyExp},
		Description: r.Description, ReturnURL: r.ReturnURL, WebhookURL: r.WebhookURL}
	if a.can(capReceiptEmail) {
		body.ReceiptEmail = r.ReceiptEmail
	}
	if a.can(capBrowserCheckout) {
		body.BrowserCheckout = r.BrowserCheckout
	}
	if a.can(capTelegramBuyer) {
		body.TgID = r.TgID
	}
	return ask(ctx, s, iid, item{id: itemID(kindInvoice, r.PaymentID), kind: kindInvoice, body: body, personal: body.ReceiptEmail != "" || body.TgID != 0},
		func(result json.RawMessage) (Invoice, error) { return invoiceOf(result, a.build.hosts) })
}

type statusBody struct {
	itemBody
	ExternalID string `json:"external_id"`
}

// Status asks what the provider says of an invoice now. It is the only word on a payment the panel
// believes.
func (s *Service) Status(ctx context.Context, iid, externalID string) (Status, error) {
	a, err := s.adapter(ctx, iid)
	if err != nil {
		return Status{}, err
	}
	body := statusBody{itemBody: a.item(), ExternalID: externalID}
	return ask(ctx, s, iid, item{id: itemID(kindStatus, 0), kind: kindStatus, body: body}, statusOf)
}

// RefundRequest gives back money of an invoice.
type RefundRequest struct {
	PaymentID  int64 // for the item's name alone; 0 is none
	ExternalID string
	Amount     int64 // in hundredths
	Currency   string
	// Key is the idempotency key: the money goes back once per key however often it is asked.
	Key string
}

type refundBody struct {
	itemBody
	ExternalID string `json:"external_id"`
	Amount     money  `json:"amount"`
	Key        string `json:"idempotency_key"`
}

// Refund gives money of an invoice back. No error: the provider took the refund.
func (s *Service) Refund(ctx context.Context, iid string, r RefundRequest) error {
	a, err := s.adapter(ctx, iid)
	if err != nil {
		return err
	}
	body := refundBody{itemBody: a.item(), ExternalID: r.ExternalID, Amount: money{r.Amount, r.Currency, moneyExp}, Key: r.Key}
	_, err = ask(ctx, s, iid, item{id: itemID(kindRefund, r.PaymentID), kind: kindRefund, body: body},
		func(json.RawMessage) (struct{}, error) { return struct{}{}, nil })
	return err
}

// ask puts x into the lane of iid and gives the result of the answer as read has it. A method that
// failed it, or did not answer, is an *Error, which the method's card then shows; an error of ctx is
// the caller's that stopped waiting.
func ask[T any](ctx context.Context, s *Service, iid string, x item, read func(result json.RawMessage) (T, error)) (T, error) {
	out, err := call(ctx, s, iid, x, read)
	var failed *Error
	if errors.As(err, &failed) {
		s.note(iid, failed)
	}
	return out, err
}

func call[T any](ctx context.Context, s *Service, iid string, x item, read func(result json.RawMessage) (T, error)) (T, error) {
	var none T
	if err := ctx.Err(); err != nil {
		return none, err // whoever asks waits no more: it says nothing of the adapter
	}
	body, err := json.Marshal(x.body)
	if err != nil {
		return none, fmt.Errorf("v3pay: %s for %q: %w", x.kind, iid, err)
	}
	// The dispatcher's own check of the answer is left alone: an answer it refuses would hold the buyer
	// until the deadline.
	r := inbox.Request{ID: x.id, Lane: lane, Kind: x.kind, Deadline: deadlineOf(ctx), Body: body}
	if x.personal {
		r.Delivered = func() { s.d.Reads.Read(iid, point, "", 1) }
	}
	a, err := s.d.Inbox.Call(ctx, iid, r)
	switch {
	case errors.Is(err, inbox.ErrUnavailable):
		return none, &Error{Code: CodeUnavailable, Retry: true, cause: err}
	case errors.Is(err, inbox.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return none, &Error{Code: CodeTimeout, Retry: true, cause: err}
	case err != nil:
		return none, err
	case !a.OK:
		return none, &Error{Code: a.Error.Code, Retry: a.Error.Retry, cause: a.Error}
	}
	return read(a.Result)
}

// deadlineOf is how long an item may take: no longer than ctx lets its caller wait, and 0, the kind's
// own, when it says nothing.
func deadlineOf(ctx context.Context) time.Duration {
	at, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	return max(time.Until(at), time.Millisecond)
}

// can: the adapter has a capability.
func (a *adapter) can(capability string) bool {
	return slices.Contains(a.build.capabilities, capability)
}

// item is what every item of the adapter has.
func (a *adapter) item() itemBody { return itemBody{Settings: a.values, Secrets: a.set} }
