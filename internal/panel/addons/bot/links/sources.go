package links

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/bottext"
	"mikan/internal/hostname"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
	"mikan/internal/tgtext"
)

const (
	scopeHolder = "bot:holder"
	scopeChats  = "bot:chats"

	// invoiceAge is how long the address of an invoice may be sent after it was made.
	invoiceAge = 48 * time.Hour
	// openedMax bounds the installations whose hosts are remembered (Policies.opened): one that is
	// removed leaves its own behind, and past the bound all are worked out anew.
	openedMax = 64
)

// ChatNames knows the chats the admin granted to installations.
type ChatNames interface {
	// PublicNames are the names of those of iid that have one, without "@".
	PublicNames(ctx context.Context, iid string) ([]string, error)
}

// Deps is what the policy reads.
type Deps struct {
	Q        *db.Queries
	Settings *settings.Settings
	// Bot is the admin's setup of the bot (botpanel).
	Bot func(ctx context.Context) bottext.Config
	// Chats is nil while the panel grants none.
	Chats ChatNames
	Now   func() time.Time
}

// Policies makes the policy of each message.
type Policies struct {
	d        Deps
	installs *v3store.Settings
	shop     *v3store.LinkSources

	openedMu sync.Mutex
	opened   map[string]opened // by iid
}

// opened are the hosts an installation may link to by a build and the settings saved.
type opened struct {
	manifest string // the hex sha256
	saved    string // the values as the database has them
	hosts    []string
}

func New(d Deps) *Policies {
	return &Policies{d: d, installs: v3store.NewSettings(d.Q, d.Now), shop: v3store.NewLinkSources(d.Q), opened: map[string]opened{}}
}

// For is the policy of a message of p to chat, by what is in force now. v3auth.ErrNotFound: the
// installation is removed, or has no grant.
func (s *Policies) For(ctx context.Context, p v3auth.Principal, chat Chat) (*Policy, error) {
	hosts, err := s.hosts(ctx, p.IID)
	if err != nil {
		return nil, err
	}
	policy := &Policy{hosts: hosts, to: chat.recipient(), exact: map[string]string{}}
	if policy.panel, policy.closed, err = s.panelNames(ctx); err != nil {
		return nil, err
	}
	support, err := s.d.Settings.String(ctx, settings.KeySupportURL)
	if err != nil {
		return nil, fmt.Errorf("links: the support's address: %w", err)
	}
	support = strings.TrimSpace(support)
	policy.add(support)
	bot, _, err := settings.Get[tgapi.User](ctx, s.d.Settings, tgate.KeyBot)
	if err != nil {
		return nil, fmt.Errorf("links: the service's bot: %w", err)
	}
	policy.names = names{bot: strings.ToLower(bot.Username), support: telegramName(support)}
	if _, ok := p.Grant[scopeChats]; ok && s.d.Chats != nil {
		chats, err := s.d.Chats.PublicNames(ctx, p.IID)
		if err != nil {
			return nil, fmt.Errorf("links: the chats of %q: %w", p.IID, err)
		}
		for _, name := range chats {
			policy.names.chats = append(policy.names.chats, strings.ToLower(name))
		}
	}
	_, holder := p.Grant[scopeHolder]
	if holder {
		policy.more = append(policy.more, s.botLinks)
	}
	if holder || policy.to != 0 {
		policy.more = append(policy.more, func(ctx context.Context) ([]string, error) { return s.shopLinks(ctx, p.IID, policy.to, holder) })
	}
	return policy, nil
}

// panelNames are where the panel and the subscriptions are served, and the panel's names that are
// closed: the addons' domain, whose pages are the addons' own, and the names it had before.
func (s *Policies) panelNames(ctx context.Context) (at []settings.Endpoint, closed []string, err error) {
	for _, read := range []func(context.Context) (settings.Endpoint, error){s.d.Settings.Endpoint, s.d.Settings.SubEndpoint} {
		end, err := read(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("links: the panel's address: %w", err)
		}
		// A panel without a domain has an IP address, and that is no link.
		if name, err := manifest.NormalizeHost(end.Host); err == nil && end.Port > 0 {
			at = append(at, settings.Endpoint{Host: name, Port: end.Port})
		}
	}
	address, err := s.d.Settings.Address(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("links: the panel's address: %w", err)
	}
	if name := settings.FormerName(address.AddonsName()); name != "" {
		closed = append(closed, name)
	}
	formers, err := s.d.Settings.Formers(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("links: the panel's former names: %w", err)
	}
	for _, f := range formers {
		closed = append(closed, settings.FormerName(f.Name))
	}
	return at, closed, nil
}

// hosts are those the admin approved for the links of iid: what is saved in the settings he
// approved as he saved it, or with the version whose form came to open it (§4.8). They are worked
// out once for a build and a save: a manifest and the patterns of its author take a while to read.
func (s *Policies) hosts(ctx context.Context, iid string) ([]string, error) {
	running, err := s.installs.Running(ctx, iid)
	if err != nil {
		return nil, err
	}
	s.openedMu.Lock()
	was, ok := s.opened[iid]
	s.openedMu.Unlock()
	if ok && was.manifest == running.ManifestSHA256 && was.saved == running.Values {
		return was.hosts, nil
	}
	body, err := s.installs.Manifest(ctx, running.ManifestSHA256)
	if err != nil {
		return nil, err
	}
	values, err := v3store.FormValues([]byte(running.Values))
	if err != nil {
		return nil, fmt.Errorf("links: the settings of %q: %w", iid, err)
	}
	hosts := linkHosts(body, values)
	s.openedMu.Lock()
	defer s.openedMu.Unlock()
	if len(s.opened) >= openedMax {
		clear(s.opened)
	}
	s.opened[iid] = opened{manifest: running.ManifestSHA256, saved: running.Values, hosts: hosts}
	return hosts, nil
}

// linkHosts are the hosts a manifest and the values of its form open to links. A manifest this
// panel no longer reads, as its rules are stricter than those of the panel that took it, opens none.
func linkHosts(body []byte, values map[string]any) []string {
	m, err := manifest.Parse(body)
	if err != nil {
		return nil
	}
	var named []string
	if m.Contributes.Bot != nil {
		named = append(named, m.Contributes.Bot.Links...)
	}
	for _, h := range m.Settings.OpenedHosts(values) {
		if h.Links {
			named = append(named, h.Host)
		}
	}
	var hosts []string
	for _, name := range named {
		// Telegram's own are never opened as a whole: which chat a link leads to is what matters.
		if host, err := manifest.NormalizeHost(name); err == nil && hostname.Public(host) && !onTelegram(host) {
			hosts = append(hosts, host)
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// botLinks are the addresses the admin put into the bot's setup: the buttons and the channel, and
// what a message with one of his texts has.
func (s *Policies) botLinks(ctx context.Context) ([]string, error) {
	cfg := s.d.Bot(ctx)
	out := bottext.LinksOf(cfg)
	for _, text := range bottext.ShownTexts(cfg) {
		// A text that does not parse is in no message.
		if t, err := tgtext.Parse(tgtext.HTML, bottext.Template(text)); err == nil {
			out = append(out, linksIn(t)...)
		}
	}
	return out, nil
}

// shopLinks are the addresses of the invoices iid made for the account to, and with texts those the
// admin wrote where the bot shows them: the tariffs, how to top up the balance, why a top-up was
// rejected, the name of the service. An addon that may edit tariffs may put no address into one
// (the check of the catalog's operations), or it would open links to itself here.
func (s *Policies) shopLinks(ctx context.Context, iid string, to int64, texts bool) ([]string, error) {
	shop, err := s.shop.Shop(ctx, iid, to, s.d.Now().Add(-invoiceAge), texts)
	if err != nil || !texts {
		return shop.Invoices, err
	}
	brand, err := s.d.Settings.String(ctx, settings.KeyBrand)
	if err != nil {
		return nil, fmt.Errorf("links: the brand: %w", err)
	}
	pay, err := billing.LoadConfig(ctx, s.d.Settings)
	if err != nil {
		return nil, fmt.Errorf("links: how to top up: %w", err)
	}
	out := shop.Invoices
	for _, text := range append(shop.Texts, brand, pay.Balance.Details) {
		if t, err := tgtext.Parse(tgtext.Plain, text); err == nil {
			out = append(out, linksIn(t)...)
		}
	}
	return out, nil
}

// linksIn are the addresses of t the way a check of a message gives them. An @name or an e-mail in an
// address is left out: on another site that is not the admin's name at Telegram, and anybody may take
// it there. In that address it passes (Policy.CheckLink).
func linksIn(t tgtext.Text) []string {
	var out []string
	end := 0 // of the addresses so far
	for _, l := range tgtext.Links(t) {
		author := l.Kind == tgtext.LinkText || l.Kind == tgtext.LinkAccount
		if author || l.Kind == tgtext.LinkScheme || l.Start >= end {
			out = append(out, l.URL)
		}
		if !author {
			end = max(end, l.End)
		}
	}
	return out
}
