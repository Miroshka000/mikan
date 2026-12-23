package billing

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/store/db"
)

// Payments through marketplace adapters (internal/panel/addons): a provider is
// "addon:<id>". The panel keeps the settings and trusts only the invoice status it asks
// for itself, compared with the payment it created, never a webhook alone.

// AddonPrefix starts the provider name of a payment made through an adapter.
const AddonPrefix = model.AddonPrefix

// availableAddons are the adapters that take rubles now: running, switched on, with all they
// require; outside Telegram (the web shop), not the ones that need the buyer's
// Telegram account.
func (s *Service) availableAddons(ctx context.Context, inTelegram bool) []string {
	var out []string
	for id, info := range s.readyAdapters(ctx) {
		if inTelegram || !info.can(telegramBuyer) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// AddonName is the adapter's own name for buyers in lang; its id while it does not answer.
func (s *Service) AddonName(ctx context.Context, id, lang string) string {
	return s.AddonCheckouts(ctx, []string{id}, lang)[0].Name
}

// AddonCheckout is a payment adapter as a buyer sees it at the checkout.
type AddonCheckout struct {
	ID, Name     string
	ReceiptEmail bool // it takes an address to send the receipt to
}

// AddonCheckouts are the adapters ids for buyers in lang, in the order of ids. One that did not
// say its name goes by its id.
func (s *Service) AddonCheckouts(ctx context.Context, ids []string, lang string) []AddonCheckout {
	infos := s.describe(ctx, ids)
	out := make([]AddonCheckout, len(ids))
	for i, id := range ids {
		out[i] = AddonCheckout{ID: id, Name: id}
		if info, ok := infos[id]; ok {
			out[i].Name, out[i].ReceiptEmail = cmp.Or(info.name(lang), id), info.can(capReceiptEmail)
		}
	}
	return out
}

// AddonWebhookURL is where the provider sends its notifications for an adapter: the admin
// enters it in the provider's dashboard, as for the built-in providers.
func (s *Service) AddonWebhookURL(ctx context.Context, id, subBase string) string {
	return s.AddonWebhookURLs(ctx, subBase)(id)
}

// AddonWebhookURLs is AddonWebhookURL for any number of adapters by one read of the settings.
func (s *Service) AddonWebhookURLs(ctx context.Context, subBase string) func(id string) string {
	if s.d.SubBase != nil {
		subBase = s.d.SubBase(ctx)
	}
	tok, err := s.WebhookToken(ctx)
	return func(id string) string {
		if err != nil || subBase == "" {
			return ""
		}
		return subBase + "/pay/addon/" + id + "/" + tok
	}
}

func (s *Service) openAddonInvoice(ctx context.Context, p db.Payment, description, returnURL, email string) (sql.NullString, string, error) {
	id := model.AddonID(p.Provider)
	a, err := s.adapter(ctx, id)
	if err != nil {
		return sql.NullString{}, "", err
	}
	returnTo := returnURL
	if returnTo == "" {
		// Telegram invoices return to the bot if it is running.
		returnTo = "https://t.me"
		if tg := s.telegram(); tg != nil {
			if u := tg.BotURL(ctx); u != "" {
				returnTo = u
			}
		}
	}
	sub := ""
	if s.d.SubBase != nil {
		sub = s.d.SubBase(ctx)
	}
	info, _ := a.info(ctx)
	browserCheckout := false
	if returnURL != "" {
		browserCheckout = info.can(capBrowserCheckout)
		if !info.can(capReceiptEmail) {
			email = ""
		}
	}
	var tgID int64
	if info.can(telegramBuyer) {
		// The provider takes the payment from this account only: a payment of the web shop
		// has none (the shop does not offer such an adapter there).
		if p.TgID == 0 {
			return sql.NullString{}, "", ErrProviderOff
		}
		tgID = p.TgID
	}
	inv, err := a.invoice(ctx, adapterOrder{PaymentID: p.ID, Key: "mikan-" + strconv.FormatInt(p.ID, 10),
		Amount: p.Amount, Currency: p.Currency, Description: description, ReturnURL: returnTo, ReceiptEmail: email, BrowserCheckout: browserCheckout, TgID: tgID,
		WebhookURL: s.AddonWebhookURL(ctx, id, sub)})
	if err != nil {
		return sql.NullString{}, "", err
	}
	return sql.NullString{String: inv.ExternalID, Valid: true}, inv.PayURL, nil
}

// addonWebhook hands the provider's notification to its adapter, then checks the invoice
// itself. A 200 goes back only once the payment is recorded: until then the provider is told to
// send it again (sendAgain), also when the adapter is there but does not take it now, or has its fill
// of them (notices). 404 is for an id that is nobody's.
func (s *Service) addonWebhook(ctx context.Context, w http.ResponseWriter, r *http.Request, id string, body []byte) {
	var (
		ext     string
		refusal *adapterError
		refused bool
	)
	a, err := s.adapter(ctx, id)
	if _, laned := a.(adapterV3); laned {
		done, ok := s.notices.take(id, s.clientIP(r), s.d.Now())
		if !ok {
			sendAgain(w)
			return
		}
		defer func() { done(refused) }()
	}
	if err == nil {
		ext, err = a.webhook(ctx, adapterNotice{RemoteIP: s.clientIP(r), Header: r.Header, Body: body})
	}
	refusal, refused = adapterRefusal(err)
	switch {
	case errors.Is(err, errAddonOff) && !s.knownAddon(ctx, id):
		http.NotFound(w, r)
		return
	case errors.Is(err, v3pay.ErrTooManyHeaders):
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	case refused:
		s.d.Log.Warn("billing: adapter refused a webhook", "addon", id, "code", refusal.Code, "ip", s.clientIP(r))
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	case err != nil:
		sendAgain(w)
		return
	}
	if ext != "" {
		if err := s.checkAddon(ctx, AddonPrefix+id, ext); err != nil && !errors.Is(err, ErrBadPayment) {
			sendAgain(w)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

// knownAddon: there is, was or will be a payment adapter id, though none takes a notification now.
// One the panel cannot tell of counts: a payment is not to be lost for that.
func (s *Service) knownAddon(ctx context.Context, id string) bool {
	if s.d.Known == nil {
		return false
	}
	known, err := s.d.Known(ctx, id)
	if err != nil {
		s.d.Log.Warn("billing: whose webhook it is could not be read", "addon", id, "err", err)
		return true
	}
	return known
}

// checkAddon asks the adapter about an invoice and records what it says: the currency must
// match the payment and the amount must cover it. More is the provider's fee charged to the
// buyer on top (Platega adds it once a method is picked); the invoice is ours, so it is paid.
// Only an invoice we do not have is ErrBadPayment: a database that failed to answer is
// returned as it is, so the webhook answers 503 and the provider sends it again.
func (s *Service) checkAddon(ctx context.Context, provider, ext string) error {
	pay, err := s.d.Store.Q.GetPaymentByExternal(ctx, db.GetPaymentByExternalParams{Provider: provider, ExternalID: sql.NullString{String: ext, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBadPayment
	}
	if err != nil {
		return err
	}
	return s.checkAddonPayment(ctx, pay)
}

// checkAddonPayment is checkAddon for a payment already loaded.
func (s *Service) checkAddonPayment(ctx context.Context, pay db.Payment) error {
	provider, ext := pay.Provider, pay.ExternalID.String
	a, err := s.adapter(ctx, model.AddonID(provider))
	if err != nil {
		return err
	}
	st, err := a.status(ctx, ext)
	if err != nil {
		return err
	}
	switch st.Status {
	case "paid":
		if st.Amount < pay.Amount || st.Currency != pay.Currency {
			s.d.Log.Error("billing: adapter amount differs", "payment", pay.ID, "provider", provider, "amount", st.Amount, "currency", st.Currency)
			return ErrBadPayment
		}
		if st.Amount > pay.Amount {
			s.d.Log.Info("billing: the buyer paid the provider's fee", "payment", pay.ID, "provider", provider, "amount", st.Amount, "invoice", pay.Amount)
		}
		if s.d.Promo != nil {
			r, redemptionErr := s.d.Promo.GetPaymentRedemption(ctx, pay.ID)
			late := redemptionErr == nil && promo.PaidLate(r, paymentTime(pay, s.d.Now().Unix()))
			if late {
				// The invoice already holds the discounted amount; the stable key makes the
				// adapter's retries idempotent.
				handled, err := s.refundLatePromoPayment(ctx, pay.ID, ext)
				if err != nil {
					return fmt.Errorf("refund expired promo payment %d: %w", pay.ID, err)
				}
				if handled {
					return nil
				}
			}
			if redemptionErr != nil && !errors.Is(redemptionErr, sql.ErrNoRows) {
				return redemptionErr
			}
		}
		return s.paid(ctx, pay, ext)
	case "refunded":
		// The money went back at the provider: what the payment gave goes with it, once.
		if pay.Status == PaymentPaid || pay.Status == PaymentApplied {
			_, err := s.refunded(ctx, pay.ID, false)
			return err
		}
		return nil
	case "canceled":
		if _, err := s.markFailed(ctx, pay.ID, events.FailedCanceled); err != nil {
			return err
		}
		if s.d.Promo != nil && (pay.Status == PaymentPending || pay.Status == PaymentExpired || pay.Status == PaymentFailed) {
			return s.d.Promo.ReleasePayment(ctx, pay.ID)
		}
		return nil
	}
	return nil
}
