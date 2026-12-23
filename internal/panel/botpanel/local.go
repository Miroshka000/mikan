// Package botpanel is the panel's side of the Telegram bot: Local answers the bot addon's calls
// from the panel's store, settings and billing in the bot's model (served over the Panel API by
// RPCHandler), and Panel sends the admin's broadcasts. The bot's screens are the addon's (tgbot).
package botpanel

import (
	"context"
	"errors"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tgbot"
	"mikan/internal/panel/tglink"
)

// Backend is tgbot.Backend and what only the panel's side of the bot reads: the broadcasts'
// targets. The addon never asks for them, so tgbot.Remote does not have them and the Panel API
// does not open them: a list of every subscriber's account is not the addon's to read.
type Backend interface {
	tgbot.Backend
	// BroadcastTargets are the accounts a broadcast goes to.
	BroadcastTargets(ctx context.Context) ([]int64, error)
}

// Local is the bot's Backend inside the panel's process: its store, settings, users, devices
// and billing. It is the only part of the bot that touches them; the bot addon reaches it over
// the Panel API (RPCHandler), and the panel's side of the bot (Panel) calls it directly.
type Local struct {
	Store    *store.Store
	Settings *settings.Settings
	// Binder unbinds devices at their subscriber's request.
	Binder *domain.Devices
	// Users reissues a subscription's link at its subscriber's request.
	Users *domain.Users
	// Billing sells tariffs in the menu.
	Billing *billing.Service
	// Gateway reads the link codes it signed and asks who is in the channel.
	Gateway *tgate.Gateway
	// SubBase is https://host:port/<sub path>, "" while the panel has no public address.
	SubBase func(ctx context.Context) string
	// MiniApp: the panel's certificate is one Telegram apps accept (not self-signed).
	MiniApp func() bool
	Now     func() time.Time
}

var _ Backend = (*Local)(nil)

func (l *Local) TagCampaign(ctx context.Context, tgID int64, code string) (bool, error) {
	return domain.NewCampaigns(l.Store, l.Now).Tag(ctx, tgID, code)
}

func (l *Local) Config(ctx context.Context) bottext.Config {
	// A setup saved before an option existed gets that option's default. A saved menu
	// replaces the default one whole.
	cfg, lang, saved := tgate.ReadSetup(ctx, l.Settings, func(lang string) bottext.Config {
		def := bottext.Default(lang)
		def.Buttons = nil
		return def
	})
	if !saved {
		return bottext.Default(lang)
	}
	_ = cfg.Validate()
	return cfg
}

// Member is the channel check, for the bot's own channel only: the screens cannot probe
// other chats or reset what the gateway knows about members.
func (l *Local) Member(ctx context.Context, chat string, tgID int64, fresh bool) (bool, error) {
	if ch := l.Gateway.ChannelConfig(ctx).Chat; ch == "" || chat != ch {
		return false, model.ErrNotChannel
	}
	return l.Gateway.Member(ctx, chat, tgID, fresh)
}

func (l *Local) Brand(ctx context.Context) string {
	s, _ := l.Settings.String(ctx, settings.KeyBrand)
	return s
}

func (l *Local) SupportURL(ctx context.Context) string {
	s, _ := l.Settings.String(ctx, settings.KeySupportURL)
	return s
}

func (l *Local) SubURL(ctx context.Context, u model.User) string {
	if base := l.SubBase(ctx); base != "" {
		return base + "/" + u.SubToken
	}
	return ""
}

func (l *Local) MiniAppURL(ctx context.Context) string {
	base := l.SubBase(ctx)
	if base == "" || l.MiniApp == nil || !l.MiniApp() {
		return ""
	}
	return base + "/tg"
}

// PromoCodes follows the rule of the Mini App's own promo requests (subsrc): the subscriptions
// of the account as the Mini App gets them, and the pages they see.
func (l *Local) PromoCodes(ctx context.Context, tgID int64) (bool, error) {
	users, err := l.Store.Q.ListTgLinksOf(ctx, tgID)
	if err != nil {
		return false, err
	}
	return subpage.NewService(l.Store.Q).ShowsBlock(ctx, users, "promo")
}

func (l *Local) Context(ctx context.Context, tgID int64) (tgbot.Account, error) {
	list, err := l.Store.Q.ListTgLinksOf(ctx, tgID)
	if err != nil {
		return tgbot.Account{}, err
	}
	acc := tgbot.Account{Links: model.Each(list, func(u db.User) model.User { return model.User(u) })}
	if ch, err := l.Store.Q.GetTgChat(ctx, tgID); err == nil {
		acc.Chat, acc.HasChat = model.TgChat(ch), true
	}
	return acc, nil
}

func (l *Local) Chat(ctx context.Context, tgID int64) (model.TgChat, error) {
	ch, err := l.Store.Q.GetTgChat(ctx, tgID)
	return model.TgChat(ch), err
}

func (l *Local) SetMenu(ctx context.Context, tgID, msgID int64) error {
	return l.Store.Q.SetTgMenu(ctx, db.SetTgMenuParams{MenuMsgID: msgID, TgID: tgID})
}

func (l *Local) SetCurrent(ctx context.Context, tgID, userID int64) error {
	return l.Store.Q.SetTgCurrent(ctx, db.SetTgCurrentParams{Current: userID, TgID: tgID})
}

func (l *Local) UserOfCode(ctx context.Context, code string) (int64, error) {
	return l.Gateway.UserOfCode(ctx, code)
}

// links is what links subscriptions to accounts.
func (l *Local) links() *tglink.Service {
	return tglink.New(tglink.Deps{Store: l.Store, Settings: l.Settings, Users: l.Users, Now: l.Now})
}

func (l *Local) UserOfAddress(ctx context.Context, urlPath string) (int64, bool) {
	id, ok, err := l.links().UserOfAddress(ctx, urlPath)
	return id, ok && err == nil
}

// Link is told as one by the address: the bot of protocol 2 does not say that it had a code.
func (l *Local) Link(ctx context.Context, tgID, userID int64) (tgbot.Linked, error) {
	done, err := l.links().Link(ctx, tgID, userID, events.LinkedByLink)
	if err != nil {
		return tgbot.Linked{}, err
	}
	out := tgbot.Linked{User: done.User}
	switch done.Status {
	case tglink.Already:
		out.Status = tgbot.LinkAlready
	case tglink.Limit:
		out.Status = tgbot.LinkLimit
	case tglink.Taken:
		out.Status, out.Owner = tgbot.LinkTaken, done.Owner
	default:
		out.Status = tgbot.LinkDone
	}
	return out, nil
}

func (l *Local) Owner(ctx context.Context, userID int64) (int64, error) {
	link, err := l.Store.Q.GetTgLink(ctx, userID)
	return link.TgID, err
}

// Transfer takes the subscription from whoever owns it: the bot of protocol 2 does not say whose
// yes it has.
func (l *Local) Transfer(ctx context.Context, userID, to int64) error {
	from, err := l.links().Owner(ctx, userID)
	if err != nil {
		return err
	}
	err = l.links().Transfer(ctx, userID, from, to)
	if errors.Is(err, domain.ErrLinkLimit) {
		return model.ErrLinkLimit
	}
	return err
}

// Unlink takes the subscription from its account; ErrNotFound for one no account owns.
func (l *Local) Unlink(ctx context.Context, userID int64) error {
	from, err := l.links().Owner(ctx, userID)
	if err != nil {
		return err
	}
	if from == 0 {
		return model.ErrNotFound
	}
	return l.links().Unlink(ctx, userID, from)
}

func (l *Local) User(ctx context.Context, id int64) (model.User, error) {
	u, err := l.Store.Q.GetUser(ctx, id)
	return model.User(u), err
}

// GrantsLeft is what is left of the subscription's traffic packages, of the main traffic and
// of each group.
func (l *Local) GrantsLeft(ctx context.Context, userID int64, now time.Time) (model.GrantsLeft, error) {
	g, err := domain.UserGrantsLeft(ctx, l.Store.Q, userID, now)
	if err != nil {
		return model.GrantsLeft{}, err
	}
	out := model.GrantsLeft{Main: g.Main(userID)}
	for k, left := range g {
		if k[0] != userID || k[1] == 0 {
			continue
		}
		if out.Pools == nil {
			out.Pools = map[int64]int64{}
		}
		out.Pools[k[1]] = left
	}
	return out, nil
}

// Pools are the user's groups of their own limit (account.Pools).
func (l *Local) Pools(ctx context.Context, userID int64, now time.Time) ([]tgbot.Pool, error) {
	u, err := l.Store.Q.GetUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	pools, err := account.Pools(ctx, l.Store.Q, []db.User{u}, now)
	return model.Each(pools[userID], func(p account.AccountPool) tgbot.Pool {
		return tgbot.Pool{Name: p.Name, Used: p.Used, Limit: p.Limit, Extra: p.Packages, Exhausted: p.Exhausted}
	}), err
}

func (l *Local) DeviceBinding(ctx context.Context) bool {
	on, _ := l.Settings.On(ctx, settings.DeviceBinding)
	return on
}

func (l *Local) DeviceCount(ctx context.Context, userID int64) (int64, error) {
	return l.Store.Q.CountBoundDevices(ctx, userID)
}

func (l *Local) Devices(ctx context.Context, userID int64) ([]model.BoundDevice, error) {
	list, err := l.Store.Q.ListBoundDevices(ctx, userID)
	return model.Each(list, func(d db.BoundDevice) model.BoundDevice { return model.BoundDevice(d) }), err
}

func (l *Local) DeviceTraffic(ctx context.Context, userID int64) (map[int64]int64, error) {
	rows, err := l.Store.Q.ListBoundDeviceTraffic(ctx, userID)
	if err != nil {
		return nil, err
	}
	used := map[int64]int64{}
	for _, r := range rows {
		used[r.DeviceID] = r.Up + r.Down
	}
	return used, nil
}

func (l *Local) UnbindState(ctx context.Context, userID int64) (model.UnbindState, error) {
	s, err := l.Binder.UnbindState(ctx, userID)
	return s.Model(), err
}

func (l *Local) Unbind(ctx context.Context, userID, deviceID int64) error {
	return l.Binder.Unbind(ctx, userID, deviceID, true)
}

func (l *Local) ReissueState(ctx context.Context, userID int64) (model.ReissueState, error) {
	s, err := l.Users.ReissueState(ctx, userID)
	return s.Model(), err
}

func (l *Local) Reissue(ctx context.Context, userID int64) error {
	_, err := l.Users.ReissueByOwner(ctx, userID, "bot")
	return err
}

func (l *Local) BroadcastTargets(ctx context.Context) ([]int64, error) {
	return l.Store.Q.BroadcastTargets(ctx)
}

func (l *Local) Shop() tgbot.Shop { return shop{l.Billing} }

func (l *Local) Tariff(ctx context.Context, id int64) (model.Tariff, error) {
	t, err := l.Store.Q.GetTariff(ctx, id)
	return model.Tariff(t), err
}
