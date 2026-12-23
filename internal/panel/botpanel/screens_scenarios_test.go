package botpanel

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
)

// What the snapshots have: each scenario is a file for each language. TestScreensCover says
// what is missing here.
func scenarios() []scenario {
	return []scenario{
		startScreens(), menuScreens(), customMenuScreens(), deviceScreens(), linkScreens(), removeScreens(), transferScreens(),
		renewScreens(), buyScreens(), emptyShopScreens(), trialScreens(), channelScreens(), packageScreens(), extraDeviceScreens(),
		balanceScreens(), currencyScreens(), noticeScreens(), textScreens(), refusalScreens(), dateScreens(),
	}
}

func tapped(name, from, data string) screenStep {
	return screenStep{Name: name, In: input{From: from, Press: data}}
}

func said(name, from, text string) screenStep {
	return screenStep{Name: name, In: input{From: from, Text: text}}
}

func paid(name, from string) screenStep {
	return screenStep{Name: name, In: input{From: from, Pay: true}}
}

func refunded(name, from, by string) screenStep {
	return screenStep{Name: name, In: input{From: from, Refund: by}}
}

func pictured(name, from string) screenStep {
	return screenStep{Name: name, In: input{From: from, Photo: true}}
}

func decided(name, from string, approve bool, reason string) screenStep {
	return screenStep{Name: name, In: input{From: from, Decide: &decision{Approve: approve, Reason: reason}}}
}

func notified(name string) screenStep { return screenStep{Name: name, In: input{Notify: true}} }

func happened(name, typ string, user, tg int64, data any) screenStep {
	raw, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	return screenStep{Name: name, In: input{Event: &fedEvent{Type: typ, UserID: user, TgID: tg, Data: raw}}}
}

// after is st once g has changed the panel.
func after(g given, st screenStep) screenStep {
	st.Given = &g
	return st
}

// refusing is st while the panel refuses the bot's next call of method.
func refusing(method, code string, st screenStep) screenStep {
	return after(given{Refuse: map[string]string{method: code}}, st)
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

const (
	balanceOn = `{"balance": {"enabled": true}}`
	day       = "24h"
)

func startScreens() scenario {
	return scenario{Name: "start", About: "The first message, linking a subscription by its page's code and by its address, and what goes wrong there", Steps: []screenStep{
		{Name: "the bot starts", In: input{Started: true}},
		said("a stranger writes", "guest", "hello"),
		said("/start with nothing", "guest", "/start"),
		said("/start from an ad", "nameless", "/start c_ad-2027"),
		said("a stranger without a name", "quiet", "hi"),
		said("a code that is no code", "guest", "/start nonsense"),
		said("the code of a subscription's page", "guest", "/start {{link_code:9}}"),
		said("the same code again", "guest", "/start {{link_code:9}}"),
		said("a subscription's address in a message", "guest", "here: {{mikan:sub_link:12}}."),
		said("the address of nothing", "guest", "https://vpn.example.com:21355/sub/nothing"),
		said("an address without a path", "guest", "https://example.com"),
		after(given{Link: map[string][]int64{"guest": {1, 2, 3}}}, said("more subscriptions than an account may have", "guest", "{{mikan:sub_link:13}}")),
		after(given{Bot: raw(`{"clean_chat": false}`)}, said("the chat is not kept clean", "guest", "hello")),
		after(given{Blocked: map[string]bool{"guest": true}}, said("the bot is blocked", "guest", "hello")),
		after(given{Bot: raw(`{"mini_app": false}`)}, screenStep{Name: "the bot starts without the Mini App", In: input{Started: true}}),
	}}
}

func menuScreens() scenario {
	steps := []screenStep{}
	for _, who := range []struct{ account, state string }{{"anna", "active"}, {"boris", "ends in two days"}, {"vera", "ends today, no traffic limit"}, {"gleb", "ended"},
		{"dina", "90% of the traffic used"}, {"egor", "out of traffic, its group too"}, {"zoya", "no end, a limit of devices online"}, {"ivan", "switched off"}} {
		steps = append(steps, said(who.state+": the menu", who.account, "/start"), tapped(who.state+": the subscription", who.account, "s"),
			tapped(who.state+": back to the menu", who.account, "m"))
	}
	steps = append(steps,
		tapped("how to connect", "anna", "c"),
		said("two subscriptions: the menu", "lev", "menu"),
		tapped("which one to show", "lev", "w"),
		tapped("the other one", "lev", "u:11"),
		tapped("the other one's screen", "lev", "s"),
		tapped("somebody else's subscription", "lev", "u:1"),
		tapped("a button this bot never had", "lev", "zz:1"),
	)
	return scenario{Name: "menu", About: "The main menu and the subscription's screen in every state a subscription has, the list of subscriptions and how to connect", Steps: steps}
}

func customMenuScreens() scenario {
	const bot = `{"mini_app": true, "promo_button": false, "buttons": [
		{"id": "sub", "action": "sub", "label": "My plan", "on": true, "icon": "5368324170671202286"},
		{"id": "c2", "action": "url", "label": "Site", "on": true, "row": true, "url": "https://example.com/?a=1&b=2"},
		{"id": "c3", "action": "page", "label": "Rules & <terms>", "on": true, "row": true, "text": "# Rules of {brand}\n\nHello, **{name}**: _{left}_ left.\n[The site](https://example.com/rules)"},
		{"id": "c4", "action": "page", "label": "Fourth in a row", "on": true, "row": true, "text": "Plain"},
		{"id": "devices", "action": "devices", "label": "Hidden", "on": false},
		{"id": "renew", "action": "renew", "label": "Pay", "on": true, "icon": "5379748062124056162"},
		{"id": "support", "action": "support", "label": "Help", "on": true, "row": true, "icon": "5379748062124056162"},
		{"id": "app", "action": "app", "label": "My page", "on": true, "icon": "5368324170671202286"}]}`
	return scenario{Name: "custom-menu", About: "The menu as an admin set it up: labels, icons, rows, links and pages of their own", Steps: []screenStep{
		after(given{Bot: raw(bot)}, said("the menu", "anna", "/start")),
		tapped("a page", "anna", "p:c3"),
		tapped("a page that is gone", "anna", "p:c9"),
		tapped("renewing with the support's own label", "anna", "r"),
		said("a stranger sees the support's own label", "guest", "/start"),
		after(given{State: map[int64]subscriptionState{1: {Expires: "-1h"}}}, notified("a notice's button is the menu's")),
		{Name: "a new link's button is the menu's", In: input{Reissued: 1}},
		after(given{Settings: map[string]json.RawMessage{"support_url": raw(`"javascript:alert(1)"`), "brand": raw(`""`)}}, tapped("no brand and no address of the support", "anna", "m")),
		tapped("no address of the support, renewing", "anna", "r"),
		after(given{Bot: raw(`{"mini_app": false}`)}, said("without the Mini App", "anna", "menu")),
		tapped("how to connect without the Mini App", "anna", "c"),
	}}
}

func deviceScreens() scenario {
	rules := func(rule string) given {
		return given{Settings: map[string]json.RawMessage{"device_unbind": raw(rule)}}
	}
	return scenario{Name: "devices", About: "The devices of a subscription and unbinding them under every rule of the admin's", Steps: []screenStep{
		said("the menu", "anna", "/start"),
		tapped("three devices", "anna", "d"),
		tapped("unbinding asks", "anna", "dc:2"),
		tapped("and may be cancelled", "anna", "d"),
		tapped("a place shared by the apps without an id", "anna", "dc:3"),
		refusing("Unbind", "error", tapped("the panel fails to unbind", "anna", "du:3")),
		tapped("the phone is asked about", "anna", "dc:1"),
		tapped("the phone is unbound", "anna", "du:1"),
		tapped("a confirmation past the limit", "anna", "dc:2"),
		tapped("an unbind past the limit", "anna", "du:2"),
		tapped("the list past the limit", "anna", "d"),
		tapped("a device that is not there", "anna", "du:99"),
		after(rules(`{"limit": 3, "days": 7, "return_hours": -1}`), tapped("a week's limit, no return without the admin", "anna", "m")),
		tapped("its list", "anna", "d"),
		tapped("its question", "anna", "dc:2"),
		after(rules(`{"limit": 5, "days": 30, "return_hours": 5}`), tapped("a month's limit, five hours to return", "anna", "d")),
		tapped("its question then", "anna", "dc:2"),
		after(rules(`{"limit": 5, "days": 10, "return_hours": 0}`), tapped("ten days' limit, a return at once", "anna", "d")),
		tapped("its question at last", "anna", "dc:2"),
		after(rules(`{"limit": 0, "days": 1, "return_hours": 24}`), tapped("no limit", "anna", "d")),
		after(rules(`{"off": true, "limit": 1, "days": 1}`), tapped("only the admin unbinds", "anna", "m")),
		tapped("its list has no buttons", "anna", "d"),
		tapped("a tap that is late", "anna", "du:2"),
		said("the limit counts the devices online: the menu", "zoya", "/start"),
		tapped("the limit counts the devices online", "zoya", "d"),
		said("no devices yet: the menu", "boris", "/start"),
		tapped("no devices yet", "boris", "d"),
		after(given{Settings: map[string]json.RawMessage{"device_binding": raw(`false`)}}, tapped("devices are not bound", "boris", "m")),
		tapped("the limit is of addresses", "boris", "d"),
	}}
}

func linkScreens() scenario {
	rules := func(rule string) given {
		return given{Settings: map[string]json.RawMessage{"link_reissue": raw(rule)}}
	}
	return scenario{Name: "new-link", About: "The subscriber's own new link: the question, the link, the limit and the switch", Steps: []screenStep{
		said("the menu", "anna", "/start"),
		tapped("the subscription", "anna", "s"),
		tapped("a new link asks", "anna", "rl"),
		refusing("Reissue", "error", tapped("the panel fails", "anna", "rn:1")),
		tapped("asked again", "anna", "rl"),
		refusing("Reissue", "reissue_cooldown", tapped("the panel says only that the limit is reached", "anna", "rn:1")),
		tapped("asked once more", "anna", "rl"),
		tapped("the new link", "anna", "rn:1"),
		tapped("the menu after it", "anna", "m"),
		tapped("the limit is on the subscription's screen", "anna", "s"),
		tapped("a question that is late", "anna", "rl"),
		tapped("a tap that is late", "anna", "rn:1"),
		after(given{Clock: "20h30m"}, tapped("a few hours left", "anna", "s")),
		after(rules(`{"off": true, "limit": 1, "days": 1}`), tapped("only the admin gives a link", "anna", "m")),
		tapped("the screen without the button", "anna", "s"),
		tapped("the question when it is off", "anna", "rl"),
		tapped("the tap when it is off", "anna", "rn:1"),
		tapped("somebody else's subscription", "anna", "rn:2"),
		{Name: "the admin gives a link and tells of it", In: input{Reissued: 1}},
		after(given{Clock: "18h"}, screenStep{Name: "at night it comes without a sound", In: input{Reissued: 1}}),
	}}
}

func removeScreens() scenario {
	return scenario{Name: "remove", About: "Taking a subscription off the account and bringing it back", Steps: []screenStep{
		said("the menu", "lev", "/start"),
		tapped("the subscription", "lev", "s"),
		tapped("removing asks", "lev", "rm"),
		tapped("and may be cancelled", "lev", "s"),
		tapped("removing asks again", "lev", "rm"),
		tapped("removed, the next one shows", "lev", "rd:10"),
		tapped("removed already", "lev", "rd:10"),
		tapped("somebody else's", "lev", "rd:1"),
		tapped("the last one", "lev", "s"),
		tapped("the last one asks", "lev", "rm"),
		tapped("the last one is removed", "lev", "rd:11"),
		said("brought back by its address", "lev", "{{mikan:sub_link:10}}"),
	}}
}

func transferScreens() scenario {
	const ask = "{{mikan:sub_link:1}}"
	return scenario{Name: "transfer", About: "A subscription of another account: its owner is asked", Steps: []screenStep{
		said("the owner's menu", "anna", "/start"),
		said("somebody has the link: the owner is asked", "guest", ask),
		said("asked already", "guest", ask),
		said("a third one waits", "nameless", ask),
		tapped("the owner refuses", "anna", "tx:1:600"),
		said("refused: not asked again for a day", "guest", ask),
		said("one without a username asks", "nameless", ask),
		after(given{Clock: "61m"}, tapped("the owner is late", "anna", "ta:1:601")),
		said("one without any name asks", "quiet", ask),
		tapped("the owner allows", "anna", "ta:1:602"),
		tapped("the question is spent", "anna", "ta:1:602"),
		said("the new owner is asked", "anna", ask),
		after(given{Link: map[string][]int64{"anna": {2, 3, 4, 5, 6}}}, tapped("allowed, but the account is full", "quiet", "ta:1:555")),
		after(given{Clock: day, Blocked: map[string]bool{"quiet": true}}, said("an owner who blocked the bot is not in the way", "guest", ask)),
	}}
}

func renewScreens() scenario {
	return scenario{Name: "renew", About: "Renewing: the tariffs, their terms, the ways to pay, the invoices and the payment", Steps: []screenStep{
		said("the menu", "anna", "/start"),
		tapped("the tariffs", "anna", "r"),
		tapped("a tariff of several terms", "anna", "t:2"),
		tapped("a term", "anna", "t:2.90"),
		tapped("an invoice in Stars", "anna", "py:2.90:s"),
		paid("paid", "anna"),
		refunded("Telegram gives the Stars back", "anna", "telegram"),
		tapped("the tariffs again", "anna", "r"),
		tapped("another tariff: the days are recounted", "anna", "t:3"),
		tapped("an invoice by card", "anna", "py:3:y"),
		tapped("back to the ways to pay", "anna", "t:3"),
		tapped("an invoice in crypto", "anna", "py:3:c"),
		tapped("back again", "anna", "t:3"),
		tapped("an invoice of another adapter", "anna", "py:3:a-platega"),
		tapped("back once more", "anna", "t:3"),
		tapped("back to the tariffs", "anna", "r"),
		tapped("terms by the calendar", "anna", "t:4"),
		tapped("a term of months", "anna", "t:4.90"),
		tapped("back to its terms", "anna", "t:4"),
		tapped("a term without an end", "anna", "t:4.0"),
		tapped("its invoice", "anna", "py:4.0:y"),
		tapped("a tariff off sale", "anna", "t:6"),
		tapped("a term the tariff has not", "anna", "t:2.14"),
		tapped("the invoice of the first term by an old button", "anna", "py:2:s"),
		tapped("a way to pay that never was", "anna", "py:2:zz"),
		tapped("an adapter that is gone", "anna", "py:2:a-gone"),
		after(given{Billing: raw(balanceOn), Balance: map[string]int64{"anna": 20000}}, tapped("with the balance", "anna", "t:2.30")),
		tapped("paid from the balance", "anna", "py:2.30:b"),
		tapped("no money for the next one", "anna", "py:2.90:b"),
		refunded("the admin gives the money back", "anna", "admin"),
		after(given{Billing: raw(`{"stars": false, "enabled": true}`), State: map[int64]subscriptionState{7: {Forever: true}}}, said("a subscription without an end: the menu", "zoya", "/start")),
		tapped("rubles alone", "zoya", "r"),
		tapped("one term: its ways to pay at once", "zoya", "t:3"),
	}}
}

func buyScreens() scenario {
	long := strings.Repeat("A long description of the tariff, a line of it. ", 60)
	return scenario{Name: "buy", About: "Buying a new subscription from the welcome to the refund", Steps: []screenStep{
		said("the welcome", "guest", "/start"),
		tapped("the tariffs", "guest", "b"),
		tapped("a tariff", "guest", "tn:2"),
		tapped("a term", "guest", "tn:2.365"),
		tapped("an invoice in Stars", "guest", "pn:2.365:s"),
		paid("paid", "guest"),
		tapped("another one is bought from the list", "guest", "w"),
		tapped("the tariffs for one more", "guest", "b"),
		tapped("one term", "guest", "tn:3"),
		tapped("its invoice", "guest", "pn:3:s"),
		paid("paid too", "guest"),
		refunded("Telegram gives the Stars back: it is switched off", "guest", "telegram"),
		tapped("a tariff off sale", "guest", "tn:6"),
		tapped("an old button of the first term", "guest", "pn:2:y"),
		after(given{Describe: map[int64]string{2: long, 3: long}}, tapped("descriptions too long for one message", "guest", "b")),
	}}
}

func emptyShopScreens() scenario {
	return scenario{Name: "empty-shop", About: "Nothing to sell: selling off, no new buyers, every tariff off sale", Steps: []screenStep{
		after(given{Billing: raw(`{"enabled": false}`)}, said("selling is off: the welcome", "guest", "/start")),
		tapped("selling is off: an old button", "guest", "b"),
		tapped("selling is off: an old invoice", "guest", "pn:2:s"),
		said("selling is off: the menu", "anna", "/start"),
		tapped("selling is off: the subscription", "anna", "s"),
		tapped("selling is off: renewing", "anna", "r"),
		tapped("selling is off: a tariff", "anna", "t:2"),
		tapped("selling is off: packages", "anna", "x"),
		tapped("selling is off: a device", "anna", "e"),
		after(given{Billing: raw(`{"allow_new": false}`)}, said("renewals alone: the welcome", "guest", "/start")),
		tapped("renewals alone: an old button", "guest", "tn:2"),
		said("renewals alone: the menu", "anna", "/start"),
		after(given{Billing: raw(`{}`), OffSale: []int64{2, 3, 4}, NoPackage: []int64{1, 2, 3}}, said("nothing on sale: the welcome", "guest", "/start")),
		tapped("nothing on sale: an old button", "guest", "b"),
		said("nothing on sale: the menu", "anna", "/start"),
		tapped("nothing on sale: renewing", "anna", "r"),
		tapped("nothing on sale: packages", "anna", "x"),
		tapped("nothing on sale: an old package", "anna", "xk:1"),
	}}
}

func trialScreens() scenario {
	const free = `{"trial_tariff_id": 1}`
	return scenario{Name: "trial", About: "The trial, free and at a price", Steps: []screenStep{
		after(given{Billing: raw(free)}, said("offered to a stranger", "guest", "/start")),
		refusing("Shop.Trial", "error", tapped("the panel fails", "guest", "tr")),
		tapped("back to the welcome", "guest", "m"),
		tapped("given", "guest", "tr"),
		tapped("the subscription opens", "guest", "m"),
		tapped("given once", "guest", "tr"),
		after(given{Billing: raw(`{}`)}, tapped("off", "guest", "tr")),
		after(given{Billing: raw(`{"trial_tariff_id": 1, "trial_stars": 5, "trial_rub": 1050}`)}, said("at a price", "nameless", "/start")),
		tapped("the ways to pay", "nameless", "tr"),
		tapped("an invoice by card", "nameless", "tp:y"),
		tapped("back to the ways to pay", "nameless", "tr"),
		tapped("an invoice in Stars", "nameless", "tp:s"),
		tapped("a way to pay that never was", "nameless", "tp:zz"),
		tapped("the invoice again", "nameless", "tp:s"),
		paid("paid", "nameless"),
		tapped("sold once: the ways to pay", "nameless", "tr"),
		tapped("sold once: an invoice", "nameless", "tp:s"),
		after(given{Billing: raw(`{"trial_tariff_id": 6, "trial_stars": 5, "enabled": false}`)}, said("nobody takes the price: the welcome", "quiet", "/start")),
		tapped("nobody takes the price", "quiet", "tr"),
		after(given{Billing: raw(`{"trial_stars": 5}`)}, tapped("at a price, off", "quiet", "tr")),
		tapped("at a price, off: an invoice", "quiet", "tp:s"),
		after(given{Billing: raw(`{"trial_tariff_id": 1, "trial_rub": 1000, "balance": {"enabled": true}}`), Balance: map[string]int64{"quiet": 1000}}, tapped("with the balance", "quiet", "m")),
		tapped("the balance among the ways to pay", "quiet", "tr"),
		tapped("paid from the balance", "quiet", "tp:b"),
		happened("a trial paid twice, the money comes back by hand", events.TrialNotGiven, 0, 601,
			events.NotGiven{PaymentID: 7, Provider: "addon:platega", Amount: 1050, Currency: "RUB", TariffID: 1, Reason: events.TrialUsed, Refund: events.RefundedManually}),
	}}
}

func channelScreens() scenario {
	const (
		required = `{"channel": {"required": true, "chat": "@mikan_news"}}`
		plan     = `{"free_tariff_id": 5, "free_condition": "channel"}`
	)
	return scenario{Name: "channel", About: "The channel a subscriber must join, and the free plan that may ask for it", Steps: []screenStep{
		after(given{Bot: raw(required)}, said("a stranger is not in the channel", "guest", "/start")),
		tapped("not seen in it yet", "guest", "gc"),
		said("a link is taken all the same", "guest", "/start {{link_code:9}}"),
		after(given{Channel: map[string]string{"guest": "member"}}, tapped("in it", "guest", "gc")),
		said("a subscriber is not in the channel", "anna", "/start"),
		tapped("paying is not stood in front of", "anna", "r"),
		after(given{Bot: raw(`{"channel": {"required": true, "chat": "-1001234567890", "url": "https://t.me/+invite"}}`)}, said("a private channel", "boris", "/start")),
		after(given{Bot: raw(`{"channel": {"chat": "@mikan_news"}}`), Billing: raw(plan)}, said("the free plan is offered", "nameless", "/start")),
		tapped("the free plan asks for the channel", "nameless", "fp"),
		after(given{Channel: map[string]string{"nameless": "member"}}, tapped("the free plan is given", "nameless", "fp")),
		tapped("one at a time", "nameless", "fp"),
		after(given{State: map[int64]subscriptionState{14: {Expires: "-1h"}}}, said("offered again once it ended", "nameless", "menu")),
		after(given{Billing: raw(`{"free_tariff_id": 5}`)}, said("without the channel", "quiet", "/start")),
		refusing("Shop.FreePlan", "error", tapped("the panel fails", "quiet", "fp")),
		after(given{Link: map[string][]int64{"quiet": {2, 3, 4, 5, 6}}}, tapped("an account that is full", "quiet", "fp")),
		after(given{Billing: raw(`{}`)}, tapped("off", "quiet", "fp")),
	}}
}

func packageScreens() scenario {
	return scenario{Name: "packages", About: "Traffic packages: the list, the invoice, what is bought and given back", Steps: []screenStep{
		said("the menu", "anna", "/start"),
		tapped("the subscription", "anna", "s"),
		tapped("the packages", "anna", "x"),
		tapped("a package of a group", "anna", "xk:2"),
		tapped("back", "anna", "x"),
		tapped("a package for days", "anna", "xk:3"),
		tapped("back again", "anna", "x"),
		tapped("a package", "anna", "xk:1"),
		tapped("an invoice by card", "anna", "xp:1:y"),
		tapped("back to the ways to pay", "anna", "xk:1"),
		tapped("an invoice in Stars", "anna", "xp:1:s"),
		paid("paid", "anna"),
		tapped("the traffic with the package", "anna", "s"),
		tapped("the packages once more", "anna", "x"),
		tapped("the group's package", "anna", "xk:2"),
		tapped("its invoice", "anna", "xp:2:s"),
		paid("paid too", "anna"),
		tapped("the group's traffic with the package", "anna", "s"),
		refunded("Telegram gives the Stars back", "anna", "telegram"),
		tapped("a package there is not", "anna", "xk:99"),
		tapped("an invoice for a package there is not", "anna", "xp:99:s"),
		tapped("a way to pay that never was", "anna", "xp:1:zz"),
		after(given{Billing: raw(balanceOn), Balance: map[string]int64{"anna": 9900}}, tapped("with the balance", "anna", "xk:1")),
		tapped("paid from the balance", "anna", "xp:1:b"),
		tapped("no money for the next one", "anna", "xp:3:b"),
		said("no limit, no packages for it: the menu", "vera", "/start"),
		tapped("no limit, no packages for it", "vera", "x"),
		tapped("somebody else's subscription by a notice's button", "vera", "xu:1"),
	}}
}

func extraDeviceScreens() scenario {
	return scenario{Name: "extra-device", About: "One more device for a subscription", Steps: []screenStep{
		said("the menu", "anna", "/start"),
		tapped("the subscription", "anna", "s"),
		tapped("the offer", "anna", "e"),
		tapped("an invoice by card", "anna", "ep:y"),
		tapped("back to the offer", "anna", "e"),
		tapped("an invoice in Stars", "anna", "ep:s"),
		paid("paid", "anna"),
		tapped("one more is left", "anna", "e"),
		refunded("Telegram gives the Stars back", "anna", "telegram"),
		tapped("a way to pay that never was", "anna", "ep:zz"),
		after(given{Billing: raw(`{"extra_devices_keep": true, "balance": {"enabled": true}}`), Balance: map[string]int64{"anna": 4900}}, tapped("it stays with renewals", "anna", "e")),
		tapped("an invoice for a device that stays", "anna", "ep:s"),
		tapped("back to the offer again", "anna", "e"),
		tapped("paid from the balance", "anna", "ep:b"),
		tapped("a renewal costs more with it", "anna", "t:2.30"),
		tapped("a second tap at once is the same purchase", "anna", "ep:b"),
		after(given{Clock: "3m"}, tapped("no money for the next one", "anna", "ep:b")),
		said("no end: the menu", "zoya", "/start"),
		tapped("no end: the offer", "zoya", "e"),
		said("an ended subscription: the menu", "gleb", "/start"),
		tapped("an ended subscription buys no device", "gleb", "e"),
		tapped("an ended subscription: an old invoice", "gleb", "ep:s"),
	}}
}

func balanceScreens() scenario {
	return scenario{Name: "balance", About: "The balance and its top-ups by hand", Steps: []screenStep{
		said("off: the menu", "guest", "/start"),
		pictured("off: a picture is a message like any other", "guest"),
		tapped("off: an old button", "guest", "bl"),
		tapped("off: an old top-up", "guest", "bt"),
		after(given{Billing: raw(balanceOn)}, said("a stranger has it too", "guest", "/start")),
		pictured("a picture before a top-up", "guest"),
		tapped("a top-up asks for the amount", "guest", "bt"),
		said("less than the least", "guest", "50"),
		tapped("back to the amount", "guest", "bt"),
		said("a message that is no amount", "guest", "how do I pay?"),
		tapped("the amount once more", "guest", "bt"),
		said("the amount in a message", "guest", "750,5"),
		said("a message instead of the picture", "guest", "done"),
		pictured("the picture", "guest"),
		decided("the admin takes it", "guest", true, ""),
		tapped("the history", "guest", "bl"),
		tapped("another top-up", "guest", "bt"),
		tapped("the amount by a button", "guest", "ba:30000"),
		tapped("dropped", "guest", "bx"),
		tapped("an amount without a top-up starts one", "guest", "ba:50000"),
		pictured("its picture", "guest"),
		decided("the admin turns it down", "guest", false, "The picture is of another transfer <again>"),
		tapped("an amount over the most", "guest", "ba:900000"),
		tapped("one waits", "guest", "ba:10000"),
		pictured("one waits: its picture", "guest"),
		tapped("two wait", "guest", "ba:20000"),
		pictured("two wait: its picture", "guest"),
		tapped("three wait", "guest", "ba:30000"),
		pictured("three wait: its picture", "guest"),
		tapped("no fourth", "guest", "bt"),
		after(given{Balance: map[string]int64{"guest": -1000}}, tapped("the admin's hand in the history", "guest", "bl")),
		tapped("a subscription from the balance: the ways to pay", "guest", "tn:2.30"),
		tapped("paid", "guest", "pn:2.30:b"),
		refunded("given back", "guest", "admin"),
		tapped("all of it in the history", "guest", "bl"),
		after(given{Billing: raw(`{"balance": {"enabled": true, "max": 0}}`)}, said("no most: the menu", "anna", "/start")),
		tapped("no most: the balance", "anna", "bl"),
		tapped("no most", "anna", "bt"),
		after(given{Billing: raw(`{"balance": {"enabled": true, "min": 0}}`)}, tapped("no least", "anna", "bt")),
		after(given{Billing: raw(`{"balance": {"enabled": true, "min": 0, "max": 0}}`)}, tapped("no bounds", "anna", "bt")),
		after(given{Billing: raw(`{"balance": {"enabled": true, "min": 200000, "max": 250000}}`)}, tapped("no button fits the bounds", "anna", "bt")),
	}}
}

func currencyScreens() scenario {
	steps := []screenStep{said("the menu", "anna", "/start")}
	for _, c := range model.BalanceCurrencies {
		steps = append(steps, after(given{Billing: raw(`{"balance": {"enabled": true, "rate": 90.5, "currency": "` + c + `"}}`), Balance: map[string]int64{"anna": 1005}},
			tapped("the balance in "+c, "anna", "bl")), tapped("a price in "+c, "anna", "t:2.30"))
	}
	return scenario{Name: "currencies", About: "The balance in every currency it may be kept in", Steps: steps}
}

func noticeScreens() scenario {
	payment := func(kind string) events.Payment {
		return events.Payment{PaymentID: 9, Kind: kind, Provider: "stars", Amount: 50, Currency: "XTR", TariffID: 2, TariffName: "Standard <old>"}
	}
	return scenario{Name: "notices", About: "What the bot says by itself: the term, the traffic, payments, the admin's broadcast", Steps: []screenStep{
		notified("the panel's round: each state its notice"),
		tapped("the packages from a notice", "dina", "xu:5"),
		tapped("renewing from a notice", "gleb", "r"),
		after(given{Clock: "14h", State: map[int64]subscriptionState{1: {Expires: "+60h"}}}, notified("at night without a sound")),
		after(given{Bot: raw(`{"quiet_night": false}`), State: map[int64]subscriptionState{10: {Expires: "+12h"}}}, notified("at night with one, when the admin wants it")),
		after(given{NoPackage: []int64{1, 2, 3}, State: map[int64]subscriptionState{1: {Expires: "+480h", DownGB: 200}, 11: {Expires: "+500h", DownGB: 1.4}}}, notified("traffic ran out and there is nothing to buy")),
		happened("a payment of a subscription that is gone since is given back", events.PaymentRefunded, 0, 555, payment("new")),
		happened("a renewal by an adapter", events.PaymentPaid, 1, 555, payment("renew")),
		happened("a renewal of a subscription without an end", events.PaymentPaid, 7, 561, payment("renew")),
		happened("a renewal given back, no end", events.PaymentRefunded, 7, 561, payment("renew")),
		{Name: "a broadcast", In: input{Broadcast: "**Works** in {brand} tonight & tomorrow: <b>no tags</b>, [the site](https://example.com)"}},
	}}
}

// adminTexts are the ten texts an admin may write, each with the words adminText looks for.
func adminTexts() string {
	texts := map[string]string{}
	for _, name := range textNames() {
		texts[name] = adminText(name) + ": **{brand}** _{name}_ {until} {days} {used} {left} {limit} {devices} {reset} {link} & <b>"
	}
	texts["free_button"] = adminText("free_button")
	bot, err := json.Marshal(map[string]any{"texts": texts, "channel": map[string]any{"required": true, "chat": "@mikan_news"}})
	if err != nil {
		panic(err)
	}
	return string(bot)
}

func adminText(name string) string { return "Admin's " + strings.ReplaceAll(name, "_", " ") }

func textScreens() scenario {
	return scenario{Name: "texts", About: "Every text an admin may write, with its variables, in its place", Steps: []screenStep{
		after(given{Bot: raw(adminTexts()), Billing: raw(`{"enabled": false, "free_tariff_id": 5}`)}, said("channel", "guest", "/start")),
		after(given{Channel: map[string]string{"guest": "member", "anna": "member", "lev": "member"}}, tapped("welcome and free_button", "guest", "gc")),
		said("main", "anna", "/start"),
		tapped("renew", "anna", "r"),
		notified("expiring, expired, traffic_90 and traffic_end"),
		{Name: "reissued", In: input{Reissued: 1}},
		after(given{Bot: raw(`{"texts": {"reissued": "No link in these words, {name}", "main": "{link}"}}`)}, screenStep{Name: "reissued without the link in it", In: input{Reissued: 1}}),
		said("the link alone", "anna", "menu"),
	}}
}

// refusalScreens are the refusals the panel answers a tap with when things changed since the
// button was drawn: those the other scenarios do not come to by themselves.
func refusalScreens() scenario {
	steps := []screenStep{
		after(given{Billing: raw(`{"trial_tariff_id": 1, "trial_stars": 5, "free_tariff_id": 5, "balance": {"enabled": true}}`)}, said("a stranger", "guest", "/start")),
		said("a subscriber", "anna", "/start"),
	}
	for _, r := range []struct {
		method, from, data string
		codes              []string
	}{
		// Every refusal there is, where a new subscription is bought.
		{"Shop.Invoice", "guest", "pn:2.30:s", refusalCodes()},
		{"Shop.Invoice", "anna", "py:2.30:s", []string{"not_for_sale", "not_yours", "too_many", "balance_low", "provider_off", "error"}},
		{"Shop.PackageInvoice", "anna", "xp:1:s", []string{"not_for_sale", "not_yours", "too_many", "balance_low", "provider_off", "error"}},
		{"Shop.DeviceInvoice", "anna", "ep:s", []string{"not_for_sale", "devices_max", "devices_unlimited", "not_yours", "too_many", "provider_off", "error"}},
		{"Shop.TrialInvoice", "guest", "tp:s", []string{"trial_used", "trial_off", "too_many", "provider_off", "error"}},
		{"Shop.FreePlan", "guest", "fp", []string{"free_off", "free_active", "free_channel", "too_many_subs", "error"}},
		{"Shop.StartTopup", "guest", "bt", []string{"balance_off", "topup_many", "error"}},
		{"Shop.PackageOffers", "anna", "xk:1", []string{"error"}},
		{"Shop.Offers", "anna", "r", []string{"error"}},
	} {
		for _, code := range r.codes {
			steps = append(steps, refusing(r.method, code, tapped(r.method+": "+code, r.from, r.data)))
		}
	}
	steps = append(steps, tapped("a top-up", "guest", "bt"))
	for _, code := range []string{"topup_none", "topup_amount", "balance_off", "error"} {
		steps = append(steps, refusing("Shop.SetTopupAmount", code, tapped("Shop.SetTopupAmount: "+code, "guest", "ba:30000")))
	}
	steps = append(steps, tapped("its amount", "guest", "ba:30000"))
	for _, code := range []string{"topup_none", "topup_many", "error"} {
		steps = append(steps, refusing("Shop.SubmitTopup", code, pictured("Shop.SubmitTopup: "+code, "guest")))
	}
	for _, code := range []string{"link_invalid", "link_expired"} {
		steps = append(steps, refusing("UserOfCode", code, said("UserOfCode: "+code, "guest", "/start code")))
	}
	return scenario{Name: "refusals", About: "What the panel refuses at the last moment, told in the bot's words", Steps: steps}
}

func dateScreens() scenario {
	steps := []screenStep{}
	for m := time.January; m <= time.December; m++ {
		at := time.Date(2027, m, 17, 12, 0, 0, 0, time.UTC)
		expires := at.Sub(time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)).String()
		steps = append(steps, after(given{State: map[int64]subscriptionState{1: {Expires: expires}}}, said(fmt.Sprintf("a term until %s", m), "anna", "/start")))
	}
	return scenario{Name: "dates", About: "The date of the term's end in every month", Steps: steps}
}
