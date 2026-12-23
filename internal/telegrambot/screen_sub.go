package telegrambot

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

// What a subscription may be bought more of (API.Offers).
const (
	moreTraffic = "package"
	moreDevices = "device"
)

// menuBack leads to the main menu.
func (t *Turn) menuBack() []tgapi.Button {
	return []tgapi.Button{{Text: t.W.Back, CallbackData: cmdMenu}}
}

// owned is the account's subscription a button names, nil for one that is not the account's.
func (t *Turn) owned(arg string) *api.AccountSubscription {
	user, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return nil
	}
	return t.Subscription(user)
}

// subscriptionScreen is "s": the subscription shown and what may be done with it.
func subscriptionScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	return b.details(ctx, t, b.reissueState(ctx, t.Current().User))
}

// details is the subscription's screen; link is what the subscriber may do about its link, nil
// when the panel does not say.
func (b *Bot) details(ctx context.Context, t *Turn, link *api.ReissueState) (Screen, error) {
	if err := b.Expand(ctx, t, sectionSubscriptions+","+sectionPools); err != nil {
		return Screen{}, err
	}
	s := t.Current()
	if s == nil {
		return b.Home(ctx, t)
	}
	w := t.W
	lines := []string{"<b>" + safe(fmt.Sprintf(w.SubTitle, t.NameOf(s))) + "</b>", safe(s.Vars["state"]), "",
		"📅 " + safe(s.Vars["term"]), "📦 " + safe(s.Vars["traffic"])}
	for _, p := range s.Pools {
		lines = append(lines, "📦 "+safe(t.poolLine(p)))
	}
	if reset := s.Vars["reset"]; reset != "" {
		lines = append(lines, safe(fmt.Sprintf(w.Resets, reset)))
	}
	lines = append(lines, "📱 "+safe(s.Vars["devices"]))

	var rows [][]tgapi.Button
	if b.sold(ctx, t, moreTraffic, s.User) {
		rows = append(rows, []tgapi.Button{{Text: w.BuyTraffic, CallbackData: "x"}})
	}
	if b.sold(ctx, t, moreDevices, s.User) {
		rows = append(rows, []tgapi.Button{{Text: w.BuyDevice, CallbackData: "e"}})
	}
	// Nothing about the link when only the admin gives a new one.
	if link != nil && link.Enabled {
		if link.NextAt != nil {
			lines = append(lines, safe(b.whyNoLink(t, link)))
		} else {
			rows = append(rows, []tgapi.Button{{Text: w.NewLink, CallbackData: "rl"}})
		}
	}
	rows = append(rows, []tgapi.Button{{Text: w.RemoveSub, CallbackData: "rm"}}, t.menuBack())
	return Screen{HTML: t.WithNotice(strings.Join(lines, "\n")), Keyboard: &tgapi.Keyboard{InlineKeyboard: rows}}, nil
}

// poolLine is a group of servers with its own traffic: "WL: 30 GB of 100 GB + packages 50 GB".
func (t *Turn) poolLine(p api.AccountPool) string {
	line := p.Name + ": " + fmt.Sprintf(t.W.TrafficOf, t.W.Bytes(p.Used), t.W.WithPackages(p.Limit, p.Packages))
	if p.Exhausted {
		line += " — " + t.W.PoolOut
	}
	return line
}

// sold: the subscription may be bought something of kind. The screen does without its button when
// the panel does not say.
func (b *Bot) sold(ctx context.Context, t *Turn, kind string, user int64) bool {
	offers, err := b.d.API.Offers(ctx, t.Acc, api.ListAccountOffersQuery{Kind: kind, User: &user})
	if err != nil {
		b.d.Log.Warn("the offers of a subscription", "kind", kind, "err", err)
	}
	return len(offers) > 0
}

// pageScreen is "p:<button>": a page of the admin's. One that is off or gone leads to the menu, and
// so does one whose text the panel refuses.
func pageScreen(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error) {
	i := slices.IndexFunc(t.Cfg.Menu, func(mb MenuButton) bool { return mb.On && mb.Action == "page" && mb.ID == arg })
	if i < 0 {
		return b.Home(ctx, t)
	}
	s := t.Current()
	page := t.Page(t.Cfg.Menu[i], s.User, t.Vars(s))
	if page == "" {
		return b.Home(ctx, t)
	}
	return Screen{HTML: t.WithNotice(page), Keyboard: &tgapi.Keyboard{InlineKeyboard: [][]tgapi.Button{t.menuBack()}}}, nil
}
