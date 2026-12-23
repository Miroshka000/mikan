package billing

import (
	"context"
	"errors"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3pay"
)

// The adapters of protocol v3, which are installations of the panel's own (v3pay): what they are
// comes from their signed manifests, so a silent one still says whether it gives money back.

// Methods are the payment adapters of protocol v3, as *v3pay.Service has them.
type Methods interface {
	Methods(ctx context.Context) ([]v3pay.Method, error)
	Method(ctx context.Context, iid string) (v3pay.Method, bool, error)
	Invoice(ctx context.Context, iid string, r v3pay.InvoiceRequest) (v3pay.Invoice, error)
	Status(ctx context.Context, iid, externalID string) (v3pay.Status, error)
	Webhook(ctx context.Context, iid string, n v3pay.Notification) (externalID string, err error)
	Refund(ctx context.Context, iid string, r v3pay.RefundRequest) error
}

// adapterV3 is an adapter installed by protocol v3, asked through the inbox it polls.
type adapterV3 struct {
	methods Methods
	id      string
}

func (a adapterV3) info(ctx context.Context) (adapterInfo, error) {
	m, ok, err := a.methods.Method(ctx, a.id)
	if err == nil && !ok {
		err = v3pay.ErrNoMethod
	}
	if err != nil {
		return adapterInfo{}, failureV3(err)
	}
	return infoV3(m), nil
}

func infoV3(m v3pay.Method) adapterInfo {
	return adapterInfo{name: addons.Text(m.Name).In, capabilities: m.Capabilities}
}

func (a adapterV3) invoice(ctx context.Context, o adapterOrder) (adapterInvoice, error) {
	inv, err := a.methods.Invoice(ctx, a.id, v3pay.InvoiceRequest(o))
	return adapterInvoice(inv), failureV3(err)
}

func (a adapterV3) status(ctx context.Context, externalID string) (adapterStatus, error) {
	st, err := a.methods.Status(ctx, a.id, externalID)
	return adapterStatus(st), failureV3(err)
}

func (a adapterV3) webhook(ctx context.Context, n adapterNotice) (string, error) {
	ext, err := a.methods.Webhook(ctx, a.id, v3pay.Notification(n))
	return ext, failureV3(err)
}

func (a adapterV3) refund(ctx context.Context, r adapterRefund) error {
	return failureV3(a.methods.Refund(ctx, a.id, v3pay.RefundRequest(r)))
}

// failureV3 is err of v3pay as billing reads it. An installation without a payment method in force
// (its consent waits) is one that does not answer yet, not one that cannot do what is asked.
func failureV3(err error) error {
	var failed *v3pay.Error
	switch {
	case errors.As(err, &failed):
		return &adapterError{Code: failed.Code, Retry: failed.Retry, Err: err}
	case errors.Is(err, v3pay.ErrNoMethod):
		return &adapterError{Code: v3pay.CodeUnavailable, Retry: true, Err: err}
	}
	return err
}
