package account

import (
	"context"
	"log/slog"
	"time"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store"
	"mikan/internal/panel/subpage"
)

// ErrNotFound: the account has no such subscription, or there is no such offer.
var ErrNotFound = model.ErrNotFound

// Deps are what the answers are made of.
type Deps struct {
	Store   *store.Store
	Billing *billing.Service
	Users   *domain.Users
	Devices *domain.Devices
	Pages   *subpage.Service
	// Lang is the bot's language, "ru" or "en".
	Lang func(ctx context.Context) string
	Log  *slog.Logger
	Now  func() time.Time
	// Channel is the bot's; nil without a bot.
	Channel Channel
	// Rechecks outlive the Service: they are the panel's.
	Rechecks *Rechecks
}

// Service answers for the accounts.
type Service struct {
	d         Deps
	noBalance bool
}

// New is the service over d.
func New(d Deps) *Service { return &Service{d: d} }

// WithoutBalance is s that offers no payment from the balance: for an installation that may not
// spend it (§16.6). What only the balance pays for is not offered then at all.
func (s *Service) WithoutBalance() *Service {
	out := *s
	out.noBalance = true
	return &out
}

// PromoCodes says whether the Mini App takes promo codes of the account tgID, by the rule of its own
// promo requests: the page of one of its subscriptions shows the block, or the panel's page while it
// has none. A page that does not read counts as it is shown, and is logged.
func (s *Service) PromoCodes(ctx context.Context, tgID int64) (bool, error) {
	users, err := s.d.Store.Q.ListTgLinksOf(ctx, tgID)
	if err != nil {
		return false, err
	}
	on, err := s.d.Pages.ShowsBlock(ctx, users, "promo")
	if err != nil {
		s.d.Log.Warn("addon accounts: whether the Mini App takes promo codes was not told by every page", "err", err)
	}
	return on, nil
}
