package telegrambot

import (
	"context"
	"strings"

	"mikan/internal/tgapi"
)

// Screen is what a message shows: HTML and the buttons under it.
type Screen struct {
	HTML     string
	Keyboard *tgapi.Keyboard
}

// screen draws a screen; arg is what the button's data has behind the command. It is drawn once
// for a tap, but again with a bare turn when the panel refuses the admin's words in it: a screen
// that changes something (an invoice) has none of them.
type screen func(ctx context.Context, b *Bot, t *Turn, arg string) (Screen, error)

// action does what a tap changes. next is the data of the screen to draw after it, "" for the main
// menu, notice a line of plain text on top. An error is for the journal: the subscriber is told to
// try again.
type action func(ctx context.Context, b *Bot, t *Turn, arg string) (next, notice string, err error)

// The sections of an account (API.Account).
const (
	sectionSubscriptions = "subscriptions"
	sectionOffers        = "offers"
	sectionBalance       = "balance"
	sectionMembership    = "membership"
	sectionDevices       = "devices"
	sectionPools         = "pools"

	expandHome  = sectionSubscriptions + "," + sectionOffers + "," + sectionBalance
	expandOffer = sectionSubscriptions + "," + sectionOffers
	expandMoney = sectionSubscriptions + "," + sectionBalance
)

// route is what a command of a button does. One with an action does it first, and its screen, if it
// has any, is what the action may lead to.
type route struct {
	draw   screen
	act    action
	expand string // the sections of the account it reads
	shop   bool   // it reads the shop
	sub    bool   // it is about a subscription: an account without one gets the welcome
	// ungated: the channel never stands in front of it. Nobody is kept from paying for what they
	// hold, and a payment that has begun goes on.
	ungated bool
	// aside: its message is no menu, and says what it has to say without buttons.
	aside bool
}

// cmdMenu is the main menu, which an unknown command leads to as well.
const cmdMenu = "m"

// table is the grammar of the buttons, "<command>[:<argument>]". It is that of the bot of 2.x: the
// buttons under its messages work on.
func table() map[string]route {
	return map[string]route{
		cmdMenu: {draw: menuScreen, expand: expandHome},

		// The subscription shown: screen_*.go.
		"s":  {draw: subscriptionScreen, expand: sectionSubscriptions + "," + sectionPools, sub: true},
		"d":  {draw: devicesScreen, expand: sectionSubscriptions + "," + sectionDevices, sub: true},
		"dc": {draw: confirmUnbindScreen, expand: sectionSubscriptions + "," + sectionDevices, sub: true}, // :<device>
		"du": {act: unbindDevice, expand: sectionSubscriptions + "," + sectionDevices},                    // :<device>
		"c":  {draw: connectScreen, expand: sectionSubscriptions, sub: true},
		"rl": {draw: confirmReissueScreen, expand: sectionSubscriptions, sub: true},
		"rn": {act: reissueLink, expand: sectionSubscriptions},        // :<user>
		"rm": {act: removeSubscription, expand: sectionSubscriptions}, // the panel asks for the yes
		"rd": {act: removeSubscription, expand: sectionSubscriptions}, // :<user>, the yes of 2.x
		"w":  {draw: switchScreen, expand: expandOffer, sub: true},
		"u":  {act: switchSubscription, expand: sectionSubscriptions},     // :<user>
		"p":  {draw: pageScreen, expand: sectionSubscriptions, sub: true}, // :<button>

		// The shop: shop_*.go. <tariff> is its id, or <id>.<days> for a term.
		"b":  {draw: buyScreen, expand: expandOffer, shop: true},
		"tn": {draw: buyTariffScreen, expand: expandOffer, shop: true},                 // :<tariff>
		"pn": {draw: buyInvoiceScreen, expand: expandOffer, shop: true, ungated: true}, // :<tariff>:<method>
		"r":  {draw: renewScreen, expand: expandOffer, sub: true, ungated: true},
		"t":  {draw: renewTariffScreen, expand: expandOffer, sub: true, ungated: true},  // :<tariff>[:<user>]
		"py": {draw: renewInvoiceScreen, expand: expandOffer, sub: true, ungated: true}, // :<tariff>:<method>[:<user>]
		"ru": {act: showing("r"), expand: sectionSubscriptions},                         // :<user>, of a notice
		"x":  {draw: packagesScreen, expand: sectionSubscriptions, sub: true, ungated: true},
		"xk": {draw: packageScreen, expand: sectionSubscriptions, sub: true, ungated: true},        // :<package>[:<user>]
		"xp": {draw: packageInvoiceScreen, expand: sectionSubscriptions, sub: true, ungated: true}, // :<package>:<method>[:<user>]
		"xu": {act: showing("x"), expand: sectionSubscriptions},                                    // :<user>, of a notice
		"e":  {draw: deviceScreen, expand: sectionSubscriptions, sub: true, ungated: true},
		"ep": {draw: deviceInvoiceScreen, expand: sectionSubscriptions, sub: true, ungated: true}, // :<method>[:<user>]

		// The balance, the trial, the free plan and the channel.
		"bl": {draw: balanceScreen, expand: expandMoney, ungated: true},
		"bt": {act: startTopup, draw: topupScreen, expand: expandMoney, ungated: true},
		"ba": {act: nameTopupAmount, expand: expandMoney, ungated: true}, // :<minor units>
		"bx": {act: cancelTopup, expand: expandMoney, ungated: true},
		"tr": {draw: trialScreen, expand: sectionSubscriptions, shop: true},
		"tp": {draw: trialInvoiceScreen, expand: sectionSubscriptions, shop: true, ungated: true}, // :<method>
		"fp": {draw: freePlanScreen, expand: sectionSubscriptions, shop: true},
		"gc": {draw: channelCheckScreen, expand: expandHome, ungated: true}, // it asks the channel itself

		// The yes and the no of the bot of 2.x to moving a subscription: the panel asks now.
		"ta": {draw: staleScreen, aside: true, ungated: true},
		"tx": {draw: staleScreen, aside: true, ungated: true},
	}
}

// routeOf is the route of a button's data and the argument in it.
func (b *Bot) routeOf(data string) (route, string) {
	cmd, arg, _ := strings.Cut(data, ":")
	if r, ok := b.routes[cmd]; ok {
		return r, arg
	}
	return b.routes[cmdMenu], ""
}

// screen draws the screen of r on its turn.
func (b *Bot) screen(ctx context.Context, t *Turn, r route, arg string) (Screen, error) {
	switch {
	case !r.ungated && t.gated() && !inChannel(t.Account.Membership):
		return channelScreen(t), nil
	case r.draw == nil, r.sub && t.Current() == nil:
		return b.Home(ctx, t)
	}
	return r.draw(ctx, b, t, arg)
}

// staleScreen answers a question that is no longer open.
func staleScreen(_ context.Context, _ *Bot, t *Turn, _ string) (Screen, error) {
	return Screen{HTML: safe(t.W.TransferStale)}, nil
}
