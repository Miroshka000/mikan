// Package billing sells tariffs and traffic packages: the bot and the Mini App offer what
// is on sale, a payment through Telegram Stars or a marketplace adapter (addon.go)
// creates or renews the buyer's subscription, and the buyer gets the link.
//
// A payment row is made before the buyer pays, with an unguessable payload. Money is
// trusted only from the provider itself: Telegram's successful_payment on the bot's own
// long poll, or the invoice's status the panel asks the adapter for, compared with the
// payment it made (a webhook only makes it ask). The provider's payment id is unique per
// provider and a payment moves from paid to applied once, on the same transaction that
// changes the subscription, so a repeated or concurrent notification never pays out twice.
package billing

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/panel/promo"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/textutil"
)

// Stars is Telegram's own currency; every other provider is a marketplace adapter,
// "addon:<id>".
const Stars = model.Stars

// Settings keys.
const (
	KeyConfig       = "pay_config"
	KeyWebhookToken = "pay_webhook_token" // the secret part of the webhook URLs
	invoiceReuse    = 10 * time.Minute    // an open invoice for the same purchase is shown again
	balanceRepeat   = 2 * time.Minute     // a balance payment of the same purchase this recent is a second tap, not a second purchase
	pendingTTL      = 24 * time.Hour      // unpaid invoices expire
	reconcileEvery  = time.Minute
	maxPerHour      = 20 // invoices one Telegram account may open in an hour
)

// Telegram is the Telegram gateway's part (tgate.Gateway): Stars invoices and refunds, the
// bot's link and its channel. It stays in the panel whatever runs the bot's screens.
type Telegram interface {
	// InvoiceLink makes a Stars invoice link (createInvoiceLink); "" when the bot is off.
	InvoiceLink(ctx context.Context, title, description, payload string, stars int64) (string, error)
	RefundStars(ctx context.Context, tgID int64, chargeID string) error
	// BotURL is https://t.me/<bot>, "" while the bot is off.
	BotURL(ctx context.Context) string
	// Channel is the link to join the bot's channel (the one its mandatory subscription
	// asks for); ok is false while no channel is set up.
	Channel(ctx context.Context) (url string, ok bool)
	// Subscribed: the account is a member of the bot's channel. An error when the bot
	// cannot ask: it is off, or it is not an admin of the channel.
	Subscribed(ctx context.Context, tgID int64) (bool, error)
}

type Deps struct {
	// TopupWaiting tells the admin a top-up waits for them (its screenshot came); nil: nobody
	// is told, the Payments page shows it anyway.
	TopupWaiting func(ctx context.Context, t db.Topup)
	Store        *store.Store
	Settings     *settings.Settings
	Users        *domain.Users
	Log          *slog.Logger
	Now          func() time.Time
	// TrustProxy reads the client's IP from X-Forwarded-For: adapters check where a
	// webhook came from (YooKassa's addresses).
	TrustProxy bool
	MaxLinks   int64 // subscriptions one Telegram account may hold (model.MaxLinks)
	// Addons are the marketplace's payment adapters, of protocol v1; nil: none.
	Addons *addons.Manager
	// Methods are the payment adapters of protocol v3 (*v3pay.Service); nil: the protocol is off,
	// and nothing is asked by it.
	Methods Methods
	// Known tells a payment adapter that may take a provider's notification later, by whatever
	// protocol, from an id that is nobody's; nil: every id is.
	Known func(ctx context.Context, id string) (bool, error)
	// SubBase is https://host:port/<sub path>, where the webhooks are; "" without an address.
	SubBase func(ctx context.Context) string
	// CheckoutBase is the public subscription address that buyers return to.
	CheckoutBase func(ctx context.Context) string
	Promo        *promo.Service
	// Events wakes the addons reading the feed after a payment, a trial or a refund; nil: no
	// one waits (the events are written all the same).
	Events *events.Hub
}

type Service struct {
	d            Deps
	mu           sync.Mutex
	promoRefunds keyedLock // by payment: one late-promo refund of it at a time
	tg           Telegram
	buyers       keyedLock // by Telegram account: one invoice opened at a time
	trialRefunds keyedLock // by payment: one refund of a trial that may not be given at a time
	notices      noticesInHand
}

func New(d Deps) *Service {
	return &Service{d: d}
}

// SetTelegram connects the bot; until then Stars are off.
func (s *Service) SetTelegram(tg Telegram) {
	s.mu.Lock()
	s.tg = tg
	s.mu.Unlock()
}

func (s *Service) telegram() Telegram {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tg
}

// Errors the bot and the Mini App show to buyers.
var (
	ErrNotForSale   = model.ErrNotForSale
	ErrProviderOff  = model.ErrProviderOff
	ErrNotYours     = model.ErrNotYours
	ErrNewOff       = model.ErrNewOff
	ErrTooManySubs  = model.ErrTooManySubs
	ErrTooMany      = model.ErrTooMany
	ErrBadPayment   = errors.New("bad_payment")
	ErrNotRefunable = errors.New("not_refundable")
	// ErrRefundNotApplied: Telegram returned the Stars, but taking back what the payment
	// gave failed; refunding again finishes it.
	ErrRefundNotApplied = errors.New("refund_not_applied")
	// ErrRecorded: the payment is saved with its charge, only applying it failed; the
	// reconcile pass finishes it, so the report of the payment need not come again.
	ErrRecorded = errors.New("payment_recorded")
)

// webhookTokenLen is the length of the webhook URLs' secret part.
const webhookTokenLen = 32

// WebhookToken is the secret path part of the webhook URLs, made once. Callers that find
// none at the same moment (two pages of the panel, a webhook) agree on one: it is made in
// a serializable transaction, and the one that would write second fails to serialize and,
// run again, reads the first one's.
func (s *Service) WebhookToken(ctx context.Context) (string, error) {
	tok, err := s.d.Settings.String(ctx, KeyWebhookToken)
	if err != nil || len(tok) == webhookTokenLen {
		return tok, err
	}
	err = s.d.Store.Tx(ctx, func(q *db.Queries) error {
		set := settings.New(q)
		saved, err := set.String(ctx, KeyWebhookToken)
		if err != nil {
			return err
		}
		if len(saved) == webhookTokenLen {
			tok = saved
			return nil
		}
		tok = secure.Token(webhookTokenLen)
		return settings.Set(ctx, set, KeyWebhookToken, tok)
	})
	if err != nil {
		return "", err
	}
	return tok, nil
}

// errCode keeps provider errors short and free of secrets for the payments list.
func errCode(err error) string {
	var ae *adapterError
	switch {
	case errors.As(err, &ae):
		return ae.Code
	case errors.Is(err, domain.ErrNoSlots):
		return "no_slots"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	// A cut rune would make the row unwritable, and the reason would be lost.
	return textutil.Clip(err.Error(), 120)
}
