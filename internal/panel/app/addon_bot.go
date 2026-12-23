package app

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"mikan/internal/panel/addons/bot/chats"
	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/proxy"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
)

// addonUploadsDir is where the files an addon sends as the bot lie on their way to Telegram, in the data
// directory: /tmp of the container is small and in memory.
const addonUploadsDir = "addons/v3/uploads"

// botProxy wires the Bot API of the installation that holds the bot (§8.2), when addons v3 are on and
// there is a data directory. It is the last of them: it asks the gateway, the setup of the bot and the
// links of the subscriptions. The settings are read through a short cache, which sees at once what the
// panel itself writes: a message asks for some twenty of them.
func (w *wiring) botProxy() {
	p, st, set, gate := w.p, w.st, w.p.reload, w.deps.AddonGate
	if p.BotHolder == nil || w.o.DataDir == "" {
		return
	}
	uploads, err := proxy.NewParser(filepath.Join(w.o.DataDir, addonUploadsDir))
	if err != nil {
		w.o.Log.Error("addons v3: the bot's holder cannot call the Bot API", "err", err)
		return
	}
	uses := holder.NewUses(st.Q, w.o.Log, w.o.Now)
	p.addonV3Workers = append(p.addonV3Workers, uses.Run)
	policies := links.New(links.Deps{Q: st.Q, Settings: set, Bot: p.Telegram.Config, Chats: p.AddonChats, Now: w.o.Now})
	p.addonBot = proxy.New(proxy.Deps{
		Callers: gate, Holder: p.BotHolder, Telegram: p.Gateway, Contacts: st.Q, Grants: p.AddonChats, Parser: uploads, Log: w.o.Log, Now: w.o.Now,
		Links: func(ctx context.Context, who v3auth.Principal, chat links.Chat) (proxy.Policy, error) {
			return policies.For(ctx, who, chat)
		},
		Usage:    &proxy.Meter{Credits: p.BotHolder.Credits(), Limits: gate.Limits, Budgets: gate.Budgets, Q: st.Q, Exhausted: p.addonCallExhausted, Uses: uses, Now: w.o.Now},
		Values:   &values.Resolver{Subscriptions: st.Q, Links: w.subHandler, SubBase: subBaseOf(set, set.SubEndpoint), MiniApp: p.Telegram.MiniAppURL},
		Media:    echo.NewMedia(st.Q, w.o.Now),
		Redactor: echo.New(echo.Deps{Secrets: st.Q, Ledger: p.BotHolder.Ledger(), LinkCode: p.Gateway.SignedLinkCode}),
	})
}

// addonChats wires the chats the admin grants to the bot's holder (§8.9). The gateway, whose bot asks
// Telegram of them, is wired later and before any request comes.
func (w *wiring) addonChats() {
	p := w.p
	p.AddonChats = chats.New(chats.Deps{Store: w.st, Grants: p.AddonGrants, Settings: p.reload, Log: w.o.Log, Now: w.o.Now, Changed: w.p.wakeAddons,
		Telegram: func() (*tgapi.Client, int64, error) {
			client, bot := p.Gateway.Client(), p.Gateway.Status().Bot.ID
			if client == nil || bot == 0 {
				return nil, 0, tgate.ErrOff
			}
			return client, bot, nil
		}})
	if p.BotHolder != nil { // addons v3 are on
		p.addonV3Workers = append(p.addonV3Workers, p.AddonChats.Run)
	}
	w.deps.AddonChats, w.deps.BotHolder = p.AddonChats, p.BotHolder
}

// botWatch is the host of addons v3 with the bot looked after what may leave it to the wrong one: a build
// that came up, and one the host did not bring up or stopped.
type botWatch struct {
	toldHost
	holder *holder.Holder
}

func (w botWatch) Handshaken(inst v3auth.Install) {
	w.toldHost.Handshaken(inst)
	w.holder.Look()
}

func (w botWatch) Retract(ctx context.Context, iid string) error {
	defer w.holder.Look()
	return w.toldHost.Retract(ctx, iid)
}

// followBot has the bot go to whom it belongs by the grants and the states of the installations.
func (p *Panel) followBot(ctx context.Context) { p.BotHolder.Follow(ctx, p.AddonGrants, p.wakeAddons) }

// wakeAddons has the addons told at once of what changed for them.
func (p *Panel) wakeAddons() {
	if p.AddonControl != nil {
		p.AddonControl.Wake()
	}
}

// botPath: the path is of the Bot API of the bot's holder, a method or a file.
func botPath(path string) bool {
	return strings.HasPrefix(path, proxy.Prefix) || strings.HasPrefix(path, proxy.FilePrefix)
}

// addonRoutes is what the addon listener serves: the panel's API and, by its paths, the Bot API.
func (p *Panel) addonRoutes() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !botPath(r.URL.Path):
			p.addonsAPI.ServeHTTP(w, r)
		case p.addonBot != nil:
			p.addonBot.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}

// closeAddonPolls ends the polls of the addons, of the inbox and of the bot's updates: one waits longer
// than a stop of the panel gives.
func (p *Panel) closeAddonPolls() {
	p.AddonInbox.Close()
	if p.BotHolder != nil {
		p.BotHolder.Close()
	}
}
