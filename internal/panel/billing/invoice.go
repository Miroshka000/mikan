package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// How an invoice is made: the offer checked, its price with the discount, one open invoice per
// buyer and offer, and the payment row made before the buyer pays.

// InvoiceRequest: who buys which tariff for which term with what. UserID 0 buys a new
// subscription.
type InvoiceRequest struct {
	TgID      int64
	UserID    int64
	TariffID  int64
	TermDays  *int64 // the term's days; nil: the tariff's first term
	Provider  string
	PromoCode string
}

// Invoice opens a payment and returns it with the URL to pay at. An open invoice for the
// same purchase made in the last minutes is returned again instead of a new one.
func (s *Service) Invoice(ctx context.Context, req InvoiceRequest) (db.Payment, error) {
	if err := s.promoGuard(ctx, req.Provider, req.PromoCode); err != nil {
		return db.Payment{}, err
	}
	t, term, amount, currency, kept, err := s.tariffOrder(ctx, req.UserID, req.TariffID, req.TermDays, req.Provider, s.Available(ctx))
	if err != nil {
		return db.Payment{}, err
	}
	termDays := sql.NullInt64{Int64: term.Days, Valid: true}
	kind, err := s.checkBuyer(ctx, req)
	if err != nil {
		return db.Payment{}, err
	}
	unlock, err := s.lockBuyer(ctx, req.TgID)
	if err != nil {
		return db.Payment{}, err
	}
	defer unlock()
	now := s.d.Now()
	userID := sql.NullInt64{Int64: req.UserID, Valid: req.UserID != 0}
	tariffID := sql.NullInt64{Int64: t.ID, Valid: true}
	p, open, err := s.newPayment(ctx, req.TgID, now,
		func(q *db.Queries) ([]db.Payment, error) {
			return q.FindOpenPayments(ctx, db.FindOpenPaymentsParams{TgID: req.TgID, TariffID: tariffID, Provider: req.Provider, Kind: kind,
				UserID: req.UserID, Since: now.Add(-invoiceReuse).Unix(), RepeatSince: now.Add(-balanceRepeat).Unix()})
		},
		func(q *db.Queries, existing db.Payment) (bool, error) {
			if existing.TermDays != termDays || existing.KeptDevices != kept {
				return false, nil
			}
			return s.matchesOpenPayment(ctx, q, existing, amount, req.PromoCode)
		},
		func(q *db.Queries) (db.Payment, error) {
			p, err := q.CreatePayment(ctx, db.CreatePaymentParams{Provider: req.Provider, Payload: secure.Token(32), TgID: req.TgID, Kind: kind, UserID: userID,
				TariffID: tariffID, TariffName: t.Name, Amount: amount, Currency: currency, CreatedAt: now.Unix(), TermDays: termDays, KeptDevices: kept})
			if err != nil {
				return db.Payment{}, err
			}
			if err := s.discount(ctx, q, &p, req.UserID, t.ID, req.PromoCode); err != nil {
				return db.Payment{}, err
			}
			return p, nil
		})
	if err != nil {
		return p, err
	}
	if open {
		return p, nil
	}
	lang, _ := s.d.Settings.Lang(ctx)
	return s.openPayment(ctx, p, t.Name, model.Describe(model.Tariff(t), term.Days, lang))
}

// checkBuyer refuses a new subscription while new buyers are not let in (ErrNewOff) or the
// account holds MaxLinks of them already (ErrTooManySubs), and a renewal of a subscription
// that is not the account's own (ErrNotYours). Otherwise it says what req buys: KindNew or
// KindRenew.
func (s *Service) checkBuyer(ctx context.Context, req InvoiceRequest) (string, error) {
	q := s.d.Store.Q
	if req.UserID != 0 {
		if link, err := q.GetTgLink(ctx, req.UserID); err != nil || link.TgID != req.TgID {
			return "", ErrNotYours
		}
		return KindRenew, nil
	}
	if !s.Config(ctx).AllowNew {
		return "", ErrNewOff
	}
	n, err := q.CountTgLinksOf(ctx, req.TgID)
	if err != nil {
		return "", err
	}
	if n >= s.d.MaxLinks {
		return "", ErrTooManySubs
	}
	return KindNew, nil
}

// tariffOrder prices tariffID for the term of days (nil: its first) through provider: the tariff,
// the term, and the sum in the provider's currency. A renewal of subscription userID (0: a new one)
// adds the bought devices it keeps, and kept says how many those are, as its invoice keeps them
// (renewalOutgrown); unset for a new subscription.
func (s *Service) tariffOrder(ctx context.Context, userID, tariffID int64, days *int64, provider string, av Available) (db.Tariff, domain.Term, int64, string, sql.NullInt64, error) {
	q := s.d.Store.Q
	var kept sql.NullInt64
	t, err := q.GetTariff(ctx, tariffID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (t.Archived != 0 || t.OnSale == 0) {
		return db.Tariff{}, domain.Term{}, 0, "", kept, ErrNotForSale
	}
	if err != nil {
		return db.Tariff{}, domain.Term{}, 0, "", kept, err
	}
	terms, err := domain.TermsOf(ctx, q, t)
	if err != nil {
		return db.Tariff{}, domain.Term{}, 0, "", kept, err
	}
	term := terms[0]
	if days != nil {
		var found bool
		if term, found = domain.FindTerm(terms, *days); !found {
			return db.Tariff{}, domain.Term{}, 0, "", kept, ErrNotForSale
		}
	}
	stars, rub := term.PriceStars, term.PriceRub
	// Devices bought that stay with renewals are paid for with each of them.
	if userID != 0 {
		u, err := q.GetUser(ctx, userID)
		if errors.Is(err, sql.ErrNoRows) {
			return db.Tariff{}, domain.Term{}, 0, "", kept, ErrNotYours
		}
		if err != nil {
			return db.Tariff{}, domain.Term{}, 0, "", kept, err
		}
		cfg := s.Config(ctx).Model()
		moreStars, moreRub := model.RenewalExtras(cfg, model.User(u), model.Tariff(t), term.Days)
		stars, rub = plus(stars, moreStars), plus(rub, moreRub)
		kept = sql.NullInt64{Int64: model.KeptDevices(cfg, model.User(u), t.ID), Valid: true}
	}
	amount, currency, ok := av.price(provider, stars, rub)
	if !ok {
		return db.Tariff{}, domain.Term{}, 0, "", kept, ErrProviderOff
	}
	return t, term, amount, currency, kept, nil
}

// promoGuard refuses a promo code before anything is opened: codes are off, or the
// provider takes none. A discounted payment can arrive after its promo reservation expired:
// only a method that gives money back takes a code, so the panel can return the money without
// issuing service for a discount that is no longer reserved. Invoice and PackageInvoice both
// ask it.
func (s *Service) promoGuard(ctx context.Context, provider, code string) error {
	if strings.TrimSpace(code) == "" {
		return nil
	}
	if s.d.Promo == nil {
		return promo.ErrUnavailable
	}
	can, err := s.method(provider).refunds(ctx)
	if err == nil && !can {
		err = promo.ErrRefundUnsupported
	}
	return err
}

// discount reserves a promo code's discount for the payment p just created, in the same
// transaction, and sets the amount to pay to what is left: for a tariff, or for a package
// of the subscription on tariffID. Without a code it does nothing.
func (s *Service) discount(ctx context.Context, q *db.Queries, p *db.Payment, userID, tariffID int64, code string) error {
	if s.d.Promo == nil || strings.TrimSpace(code) == "" {
		return nil
	}
	d, err := s.d.Promo.ReserveDiscount(ctx, q, p.TgID, userID, tariffID, p.Amount, p.Currency, code, p.ID)
	if err != nil {
		return err
	}
	if _, err := q.SetPaymentAmount(ctx, db.SetPaymentAmountParams{Amount: d.Final, ID: p.ID}); err != nil {
		return err
	}
	p.Amount = d.Final
	return nil
}

// lockBuyer lets one invoice of a Telegram account be opened at a time, the provider's
// answer included: a second tap waits and gets the first invoice again instead of a new
// one. It gives up when ctx ends.
func (s *Service) lockBuyer(ctx context.Context, tgID int64) (unlock func(), err error) {
	return s.buyers.lock(ctx, tgID)
}

// keyedLock is a lock per key (a buyer, a payment), there only while it is held or
// waited for.
type keyedLock struct {
	mu   sync.Mutex
	keys map[int64]*keyTurn
}

// keyTurn is one key's turn.
type keyTurn struct {
	turn    chan struct{}
	waiting int // holder and waiters: the key goes when none is left
}

// lock waits for key's turn, or gives up when ctx ends.
func (k *keyedLock) lock(ctx context.Context, key int64) (unlock func(), err error) {
	k.mu.Lock()
	if k.keys == nil {
		k.keys = map[int64]*keyTurn{}
	}
	t := k.keys[key]
	if t == nil {
		t = &keyTurn{turn: make(chan struct{}, 1)}
		k.keys[key] = t
	}
	t.waiting++
	k.mu.Unlock()
	leave := func() {
		k.mu.Lock()
		if t.waiting--; t.waiting == 0 {
			delete(k.keys, key)
		}
		k.mu.Unlock()
	}
	select {
	case t.turn <- struct{}{}:
		return func() { <-t.turn; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

// newPayment returns an open invoice matching the purchase (open true), or makes one with
// create while the account is under its hourly limit. The check
// and the insert are one transaction under a lock per account in the database, so taps at
// once cannot pass the limit together. READ COMMITTED: after the lock each statement sees
// what the previous holder committed (a serializable snapshot would be taken before the
// lock is granted). The provider is asked after the commit, outside the transaction.
func (s *Service) newPayment(ctx context.Context, tgID int64, now time.Time,
	find func(q *db.Queries) ([]db.Payment, error), matches func(q *db.Queries, p db.Payment) (bool, error),
	create func(q *db.Queries) (db.Payment, error)) (p db.Payment, open bool, err error) {
	err = s.d.Store.TxRC(ctx, func(q *db.Queries) error {
		p, open = db.Payment{}, false
		if err := q.LockBuyerInvoices(ctx, tgID); err != nil {
			return err
		}
		found, err := find(q)
		if err != nil {
			return err
		}
		for _, candidate := range found {
			matched, err := matches(q, candidate)
			if err != nil {
				return err
			}
			if matched {
				action.Created(ctx, objectPayment, candidate.ID) // the buyer's order, given again
				p, open = candidate, true
				return nil
			}
		}
		if err := underHourlyLimit(ctx, q, tgID, now); err != nil {
			return err
		}
		if p, err = create(q); err != nil {
			return err
		}
		return emitCreated(ctx, q, now, p)
	})
	if err == nil && !open {
		s.d.Events.Kick()
	}
	return p, open, err
}

// underHourlyLimit is ErrTooMany for an account that opened as many invoices in the last hour as it may.
func underHourlyLimit(ctx context.Context, q *db.Queries, tgID int64, now time.Time) error {
	n, err := q.CountRecentInvoices(ctx, db.CountRecentInvoicesParams{TgID: tgID, CreatedAt: now.Add(-time.Hour).Unix()})
	if err == nil && n >= maxPerHour {
		err = ErrTooMany
	}
	return err
}

func (s *Service) matchesOpenPayment(ctx context.Context, q *db.Queries, existing db.Payment, amount int64, code string) (bool, error) {
	// A balance payment of the same purchase made just now (the finders give them for
	// balanceRepeat): a second tap or a retry of the screen, which gets it again.
	if existing.Provider == Balance && existing.Status != PaymentPending {
		return true, nil
	}
	if strings.TrimSpace(code) == "" {
		if existing.Amount != amount {
			return false, nil
		}
		if s.d.Promo == nil {
			return true, nil
		}
		r, err := q.GetPromoRedemptionByPayment(ctx, sql.NullInt64{Int64: existing.ID, Valid: true})
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		return r.Status != promo.RedemptionReserved, nil
	}
	if s.d.Promo == nil {
		return false, nil
	}
	r, err := q.GetPromoRedemptionByPayment(ctx, sql.NullInt64{Int64: existing.ID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if r.Status != promo.RedemptionReserved || existing.Amount != r.FinalAmount || r.OriginalAmount != amount || r.Currency != existing.Currency || r.ExpiresAt.Valid && s.d.Now().Unix() >= r.ExpiresAt.Int64 {
		return false, nil
	}
	pc, err := q.GetPromoCode(ctx, r.PromoID)
	return err == nil && pc.Code == promo.Normalize(code), err
}

// openPayment opens the provider's invoice for a payment just made and returns it with the
// URL to pay at; a provider that fails marks the payment failed.
func (s *Service) openPayment(ctx context.Context, p db.Payment, title, desc string) (db.Payment, error) {
	q := s.d.Store.Q
	// The balance has no invoice: it pays at once, or the payment fails for want of money.
	if p.Provider == Balance {
		charged, err := s.chargeBalance(ctx, p)
		if !charged {
			// Nothing was taken (too little money, or the charge failed): the payment fails,
			// and the buyer is not told it is paid.
			s.failPayment(ctx, p.ID, err)
			if !errors.Is(err, ErrBalanceLow) {
				s.d.Log.Warn("billing: charge a balance payment", "payment", p.ID, "err", err)
			}
			return db.Payment{}, err
		}
		if err != nil {
			// Paid but not applied: Reconcile applies it, the buyer sees it paid.
			s.d.Log.Warn("billing: apply a balance payment", "payment", p.ID, "err", err)
		}
		return q.GetPayment(ctx, p.ID)
	}
	ext, url, err := s.method(p.Provider).open(ctx, p, title, desc)
	return s.recordInvoice(ctx, p, ext, url, err)
}

// failPayment fails a payment that was never paid: the status, its promo code's use given
// back, why for the admin's Payments page. Each step runs even when the request went away; a
// step that fails is logged, and the payment's own error stands.
func (s *Service) failPayment(ctx context.Context, id int64, cause error) {
	ctx = context.WithoutCancel(ctx)
	failed, err := s.markFailed(ctx, id, failReason(cause))
	if err != nil {
		s.d.Log.Warn("billing: payment not marked failed", "payment", id, "err", err)
	}
	if failed {
		action.Undone(ctx)
	}
	if s.d.Promo != nil {
		if err := s.d.Promo.ReleasePayment(ctx, id); err != nil {
			s.d.Log.Warn("billing: promo code use not given back", "payment", id, "err", err)
		}
	}
	s.keepPaymentError(ctx, id, cause)
}

// markFailed moves a pending payment to failed and tells of it with reason, on one transaction;
// failed is false when it was not pending any more.
func (s *Service) markFailed(ctx context.Context, id int64, reason string) (failed bool, err error) {
	err = s.d.Store.Tx(ctx, func(q *db.Queries) error {
		n, err := q.SetPaymentStatus(ctx, db.SetPaymentStatusParams{NewStatus: PaymentFailed, ID: id, OldStatus: PaymentPending})
		if failed = n == 1; err != nil || !failed {
			return err
		}
		p, err := q.GetPayment(ctx, id)
		if err != nil {
			return err
		}
		return emitFailed(ctx, q, s.d.Now(), p, reason)
	})
	if err != nil {
		return false, err
	}
	if failed {
		s.d.Events.Kick()
	}
	return failed, nil
}

// keepPaymentError keeps why a payment failed for the admin's Payments page; one that is not
// kept is logged.
func (s *Service) keepPaymentError(ctx context.Context, id int64, cause error) {
	if err := s.d.Store.Q.SetPaymentError(ctx, db.SetPaymentErrorParams{Error: errCode(cause), ID: id}); err != nil {
		s.d.Log.Warn("billing: payment error not saved", "payment", id, "err", err)
	}
}

func (s *Service) recordInvoice(ctx context.Context, p db.Payment, ext sql.NullString, url string, err error) (db.Payment, error) {
	q := s.d.Store.Q
	if err != nil {
		s.failPayment(ctx, p.ID, err)
		s.d.Log.Warn("billing: invoice", "provider", p.Provider, "payment", p.ID, "err", err)
		return db.Payment{}, fmt.Errorf("%w: %s", ErrProviderOff, errCode(err))
	}
	if err := q.SetPaymentInvoice(ctx, db.SetPaymentInvoiceParams{ExternalID: ext, PayUrl: url, ID: p.ID}); err != nil {
		return db.Payment{}, err
	}
	p.ExternalID, p.PayUrl = ext, url
	return p, nil
}
