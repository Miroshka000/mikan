package telegrambot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
	"mikan/internal/tgtext"
	"mikan/test/fakes/telegram"
)

// till is the panel of a test that sells: what an invoice needs over panel.
type till struct {
	*panel
	shop    api.Shop
	refuse  error // what the next invoices get
	asked   []InvoiceRequest
	current int64
}

func (p *till) Shop(context.Context) (api.Shop, error) { return p.shop, nil }

func (p *till) SetCurrent(_ context.Context, _ string, user int64) error {
	p.current = user
	return nil
}

func (p *till) Invoice(_ context.Context, _ string, r InvoiceRequest) (Invoice, error) {
	p.asked = append(p.asked, r)
	if p.refuse != nil {
		return Invoice{}, p.refuse
	}
	for _, o := range slices.Concat(p.account.Offers, p.offers[offerPackage], p.offers[offerDevice]) {
		if o.ID != r.Offer || o.Kind != r.Kind {
			continue
		}
		for _, price := range o.Prices {
			switch {
			case price.Method != r.Method:
			case r.Method == methodBalance:
				return Invoice{Status: invoicePaid, Amount: price.Amount}, nil
			default:
				return Invoice{Status: "pending", Amount: price.Amount, PayURL: "{{pay_url:" + r.Method + "}}"}, nil
			}
		}
		return Invoice{}, refusedBy("provider_off")
	}
	return Invoice{}, refusedBy("not_for_sale")
}

// prices are those of something for so many Stars and kopecks, 0 for none, in an order that is not
// that of the buttons.
func prices(stars, rub int64, balance bool) []api.OfferPrice {
	var out []api.OfferPrice
	if rub > 0 {
		amount := api.Money{Minor: rub, Currency: currencyRub, Exp: 2}
		for _, m := range [][2]string{{"cryptobot", "CryptoBot"}, {"platega", "Платега"}, {"yookassa", "ЮKassa"}} {
			out = append(out, api.OfferPrice{Method: m[0], Title: m[1], Amount: amount})
		}
		if balance {
			out = append(out, api.OfferPrice{Method: methodBalance, Title: "С баланса", Amount: amount})
		}
	}
	if stars > 0 {
		out = append(out, api.OfferPrice{Method: methodStars, Title: "Telegram Stars", Amount: api.Money{Minor: stars, Currency: currencyStars}})
	}
	return out
}

type testTerm struct {
	days       int64
	label      string
	stars, rub int64
}

// worldOffers are the tariffs of testdata/addons-v3/bot-golden/world.json as the panel offers them:
// new ones, and renewals of subscription 1 of tariff 2.
func worldOffers(balance bool) []api.Offer {
	note := "For the phone & the laptop <3\nTwo lines of the admin's words"
	var out []api.Offer
	for _, kind := range []string{offerRenew, offerNew} {
		for _, tariff := range []struct {
			id            int64
			title, limits string
			contents      []string
			note          *string
			terms         []testTerm
		}{
			{2, "Standard", "150 ГБ · устройств: 3", []string{"Premium & fast: не входит", "WL: 50 ГБ отдельно", "В подарок: 20 ГБ · WL · до конца периода"}, &note,
				[]testTerm{{30, "30 дн.", 150, 19900}, {90, "90 дн.", 400, 49900}, {365, "365 дн.", 1500, 0}}},
			{3, "Unlimited <online>", "трафик без лимита · устройств одновременно: 5 · до 100 Мбит/с", []string{"Premium & fast: без лимита", "WL: входит"}, nil,
				[]testTerm{{30, "30 дн.", 300, 39950}}},
			{4, "By the calendar", "1,5 ГБ · устройств: 1", []string{"Premium & fast: входит", "WL: входит"}, nil,
				[]testTerm{{30, "1 мес.", 0, 9900}, {90, "3 мес.", 0, 25000}, {0, "бессрочно", 0, 990000}}},
		} {
			for i, term := range tariff.terms {
				first, changes, user := i == 0, kind == offerRenew && tariff.id != 2, int64(1)
				o := api.Offer{ID: "t_" + strconv.FormatInt(tariff.id, 10) + "_" + strconv.FormatInt(term.days, 10), Kind: kind,
					TariffID: &tariff.id, TermDays: &term.days, FirstTerm: &first, ChangesTariff: &changes, Title: tariff.title,
					Summary: term.label + " · " + tariff.limits, Contents: tariff.contents, Description: tariff.note, Prices: prices(term.stars, term.rub, balance)}
				if kind == offerRenew {
					o.User = &user
				}
				out = append(out, o)
			}
		}
	}
	return out
}

func worldPackages(balance bool) []api.Offer {
	return []api.Offer{
		{ID: "p_1", Kind: offerPackage, Title: "+50 GB", Summary: "50 ГБ · основной трафик · пока не израсходован", Prices: prices(75, 9900, balance)},
		{ID: "p_2", Kind: offerPackage, Title: "+20 GB WL <period>", Summary: "20 ГБ · WL · до конца периода", Prices: prices(30, 0, balance)},
		{ID: "p_3", Kind: offerPackage, Title: "+1.5 GB", Summary: "1,5 ГБ · основной трафик · на 7 дн.", Prices: prices(0, 1950, balance)},
	}
}

func worldDevice(kept, balance bool) []api.Offer {
	until := time.Date(2027, 2, 4, 8, 0, 0, 0, time.UTC)
	return []api.Offer{{ID: "d", Kind: offerDevice, Title: "+1 устройство", Prices: prices(40, 4900, balance),
		Device: &api.OfferDevice{Limit: 3, Max: 2, Kept: kept, Until: &until}}}
}

// newShop is a bot with the shop of the world, nothing of it sent to a Telegram.
func newShop(t *testing.T) (*Bot, *till) {
	t.Helper()
	s := heldStage(t)
	p := &till{panel: s.panel, shop: api.Shop{Selling: true, NewSubscriptions: true}}
	p.account.Offers = worldOffers(false)
	p.offers[offerPackage], p.offers[offerDevice] = worldPackages(false), worldDevice(false, false)
	s.bot.d.API = p
	return s.bot, p
}

// tap draws the screen of a button.
func tap(t *testing.T, b *Bot, data string) (*Turn, Screen) {
	t.Helper()
	r, arg := b.routeOf(data)
	turn, err := b.turn(t.Context(), asker{acc: testAcc, chat: anna.ID}, r, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := b.screen(t.Context(), turn, r, arg)
	if err != nil {
		t.Fatal(err)
	}
	return turn, s
}

func keys(t *testing.T, s Screen) string {
	t.Helper()
	return buttons(t, telegram.Call{Body: map[string]any{"reply_markup": s.Keyboard}})
}

// edited is a step of the bot of 2.x that draws a screen in place of the one pressed.
type edited struct{ name, press, text, keyboard, method, refusal string }

func editedSteps(t *testing.T, file string) []edited {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/addons-v3/bot-golden/ru/" + file + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var scenario struct {
		Steps []struct {
			Name  string
			In    struct{ Press string }
			Given struct{ Refuse map[string]string }
			Calls []struct {
				Method, Text string
				Keyboard     [][]tgapi.Button
			}
		}
	}
	if err := json.Unmarshal(raw, &scenario); err != nil {
		t.Fatal(err)
	}
	var out []edited
	for _, s := range scenario.Steps {
		for _, c := range s.Calls {
			if s.In.Press == "" || c.Method != "editMessageText" {
				continue
			}
			e := edited{name: s.Name, press: s.In.Press, text: c.Text, keyboard: keys(t, Screen{Keyboard: &tgapi.Keyboard{InlineKeyboard: c.Keyboard}})}
			for e.method, e.refusal = range s.Given.Refuse {
			}
			out = append(out, e)
		}
	}
	return out
}

func compare(t *testing.T, got Screen, want edited) {
	t.Helper()
	if got.HTML != want.text {
		t.Errorf("the text is\n%s\nwant\n%s", got.HTML, want.text)
	}
	if k := keys(t, got); k != want.keyboard {
		t.Errorf("the buttons are\n%s\nwant\n%s", k, want.keyboard)
	}
}

// The screens of the shop are those of the bot of 2.x, by the buttons under its messages too.
func TestShopAsBefore(t *testing.T) {
	withBalance := func(p *till) {
		p.account.Offers, p.offers[offerPackage], p.offers[offerDevice] = worldOffers(true), worldPackages(true), worldDevice(true, true)
	}
	noOffers := func(p *till) {
		p.account.Offers, p.offers[offerPackage], p.offers[offerDevice] = nil, nil, nil
	}
	for _, c := range []struct {
		file  string
		given func(*till)
		steps string // their names
	}{
		{"buy", nil, `the tariffs; a tariff; a term; an invoice in Stars; one term; its invoice; a tariff off sale; an old button of the first term`},
		{"buy", func(p *till) {
			long := strings.Repeat("A long description of the tariff, a line of it. ", 100)
			for i := range p.account.Offers {
				p.account.Offers[i].Description = &long
			}
		}, `descriptions too long for one message`},
		{"renew", nil, `the tariffs; a tariff of several terms; a term; an invoice in Stars; another tariff: the days are recounted; an invoice by card;
			an invoice in crypto; an invoice of another adapter; terms by the calendar; a term of months; a term without an end; its invoice; a tariff off sale;
			a term the tariff has not; the invoice of the first term by an old button; a way to pay that never was; an adapter that is gone`},
		{"renew", withBalance, `with the balance; paid from the balance`},
		{"packages", nil, `the packages; a package of a group; an invoice in Stars; its invoice; a package there is not; an invoice for a package there is not;
			a way to pay that never was`},
		{"packages", withBalance, `with the balance; paid from the balance`},
		{"extra-device", nil, `the offer; an invoice by card; an invoice in Stars; a way to pay that never was`},
		{"extra-device", withBalance, `it stays with renewals; paid from the balance`},
		{"extra-device", noOffers, `an ended subscription buys no device; an ended subscription: an old invoice`},
		{"empty-shop", noOffers, `selling is off: renewing; selling is off: a tariff; selling is off: packages; selling is off: a device; nothing on sale: an old package`},
	} {
		steps := editedSteps(t, c.file)
		for name := range strings.SplitSeq(c.steps, ";") {
			name = strings.TrimSpace(name)
			t.Run(c.file+"/"+name, func(t *testing.T) {
				i := slices.IndexFunc(steps, func(s edited) bool { return s.name == name })
				if i < 0 {
					t.Fatal("there is no such step")
				}
				b, p := newShop(t)
				if c.given != nil {
					c.given(p)
				}
				_, got := tap(t, b, steps[i].press)
				compare(t, got, steps[i])
			})
		}
	}
}

// renamed are the reasons the addon API has another name for.
var renamed = map[string]string{"too_many": "too_many_invoices"}

// Every refusal of a purchase is told in the words of the bot of 2.x; one it does not know, and a
// payment provider that did not answer, as "unavailable".
func TestRefusedPurchase(t *testing.T) {
	seen := 0
	for _, step := range editedSteps(t, "refusals") {
		if !slices.Contains([]string{"Shop.Invoice", "Shop.PackageInvoice", "Shop.DeviceInvoice"}, step.method) {
			continue
		}
		seen++
		t.Run(step.name+" "+step.press, func(t *testing.T) {
			b, p := newShop(t)
			reason := step.refusal
			if to, ok := renamed[reason]; ok {
				reason = to
			}
			p.refuse = refusedBy(reason)
			if reason == "error" {
				p.refuse = &api.Error{Code: string(addonauth.CodePaymentUnavailable), Status: 503}
			}
			_, got := tap(t, b, step.press)
			compare(t, got, step)
			if len(p.asked) != 1 {
				t.Errorf("the panel is asked for %d invoices", len(p.asked))
			}
		})
	}
	if seen == 0 {
		t.Fatal("no refusals in the snapshots")
	}
	b, p := newShop(t)
	for _, err := range []error{refusedBy("a_reason_of_3_9"), &api.Error{Code: string(addonauth.CodeAccountRefused)}, errors.New("no route")} {
		p.refuse = err
		if turn, got := tap(t, b, "py:2:s"); got.HTML != turn.W.PayUnavailable {
			t.Errorf("%v: %s", err, got.HTML)
		}
	}
}

// An answer that is lost once the balance may have paid is no refusal: he would pay again.
func TestLostAnswerOfTheBalance(t *testing.T) {
	b, p := newShop(t)
	for _, c := range []struct {
		err    error
		button string
		lost   bool
	}{
		{&api.Error{Code: string(addonauth.CodeIdempotencyAnswerLost), Status: http.StatusConflict}, "py:3:b", true},
		{errors.New("no answer of the panel"), "py:3:b", true},
		{&api.Error{Status: http.StatusBadGateway}, "py:3:b", true},
		{fmt.Errorf("create-account-invoice: %w", api.ErrScope), "py:3:b", false},
		{errors.New("no answer of the panel"), "py:3:s", false},
	} {
		p.refuse = c.err
		turn, got := tap(t, b, c.button)
		if want := turn.W.PayUnknown; (got.HTML == want) != c.lost {
			t.Errorf("%v by %s: %s", c.err, c.button, got.HTML)
		}
	}
}

// What a button asks the panel for: the offer by the tariff, the term and the package of its data.
func TestInvoiceRequests(t *testing.T) {
	for data, want := range map[string]InvoiceRequest{
		"py:3:y":            {Kind: "renew", Offer: "t_3_30", User: 1, Method: "yookassa"},
		"py:3:c":            {Kind: "renew", Offer: "t_3_30", User: 1, Method: "cryptobot"},
		"pn:4.90:a-platega": {Kind: "new", Offer: "t_4_90", Method: "platega"},
		"pn:4.0:b":          {Kind: "new", Offer: "t_4_0", Method: "balance"},
		"xp:3:y":            {Kind: "package", Offer: "p_3", User: 1, Method: "yookassa"},
		"ep:s":              {Kind: "device", Offer: "d", User: 1, Method: "stars"},
	} {
		b, p := newShop(t)
		tap(t, b, data)
		if len(p.asked) != 1 || p.asked[0] != want {
			t.Errorf("%s asks for %+v, want %+v", data, p.asked, want)
		}
	}
	// Off sale since the button was drawn: no invoice is asked for.
	b, p := newShop(t)
	for _, data := range []string{"py:6:s", "pn:2.14:s", "pn:x:s", "xp:9:s"} {
		tap(t, b, data)
	}
	if len(p.asked) != 0 {
		t.Errorf("the panel is asked for %+v", p.asked)
	}
}

// Nothing new is sold to an account: the menu, and at the limit of subscriptions the reason.
func TestNoNewSubscription(t *testing.T) {
	b, p := newShop(t)
	p.account.Offers = nil
	for _, data := range []string{"b", "tn:2", "pn:2:s"} {
		if _, got := tap(t, b, data); !strings.HasPrefix(got.HTML, "Mikan VPN · Anna") {
			t.Errorf("%s: %s", data, got.HTML)
		}
	}
	p.service.SubscriptionsMax = 1
	if _, got := tap(t, b, "pn:2:s"); !strings.Contains(got.HTML, "не больше 1 подписок") || keys(t, got) != "⬅️ Назад > m" {
		t.Errorf("at the limit: %s", got.HTML)
	}
}

// Telegram takes 64 bytes of a button's data, and refuses the message for one that has more.
func TestPayButtonsFit(t *testing.T) {
	const id = "9223372036854775807" // 19 digits
	b, p := newShop(t)
	turn, _ := tap(t, b, "b")
	adapter := strings.Repeat("a", 32)
	ways := []api.OfferPrice{{Method: adapter}, {Method: adapter + "/too-long"}, {Method: methodStars}}
	rows := payRows(turn.W, "py:"+id+".3650:", "", ways)
	if len(rows) != 2 || rows[0][0].CallbackData != "py:"+id+".3650:s" || rows[1][0].CallbackData != "py:"+id+".3650:a-"+adapter {
		t.Errorf("the buttons are %v", rows)
	}
	if method, ok := methodOf("a-" + adapter); !ok || method != adapter {
		t.Errorf("the method is %q", method)
	}
	// A list longer than a message keeps the button of every tariff.
	p.account.Offers = nil
	for i := range int64(80) {
		p.account.Offers = append(p.account.Offers, api.Offer{Kind: offerNew, TariffID: &i, Title: strings.Repeat("🍊", 40), Summary: "30 дн. · 1 ГБ", Prices: prices(1, 0, false)})
	}
	_, got := tap(t, b, "b")
	if !fits(got.HTML) || !strings.Contains(got.HTML, "🍊") || len(got.Keyboard.InlineKeyboard) != 81 {
		t.Errorf("%d buttons under %s", len(got.Keyboard.InlineKeyboard), got.HTML)
	}
}

// The admin's description is text: a tag in it is none, an address stays, and a refusal of the
// panel draws the screen without it. One too long for its screen is left out.
func TestTariffDescription(t *testing.T) {
	b, p := newShop(t)
	describe := func(s string) {
		for i := range p.account.Offers {
			p.account.Offers[i].Description = &s
		}
	}
	describe("<script>x</script> https://example.com {{mikan:sub_link}}")
	for _, data := range []string{"r", "b", "t:3", "tn:2", "t:2.90"} {
		turn, got := tap(t, b, data)
		if !strings.Contains(got.HTML, "&lt;script&gt;x&lt;/script&gt; https://example.com") || strings.Contains(got.HTML, "{{") {
			t.Errorf("%s: %s", data, got.HTML)
		}
		if _, err := tgtext.Parse(tgtext.HTML, got.HTML); err != nil {
			t.Errorf("%s: %v", data, err)
		}
		if err := b.withoutWords(turn, "text", errors.New("refused")); err != nil {
			t.Errorf("%s: the description is not at fault: %v", data, err)
		}
		r, arg := b.routeOf(data)
		if bare, err := b.screen(t.Context(), turn, r, arg); err != nil || strings.Contains(bare.HTML, "script") || keys(t, bare) != keys(t, got) {
			t.Errorf("%s without it: %s, %v", data, bare.HTML, err)
		}
	}
	describe(strings.Repeat("🍊", 2100))
	for _, data := range []string{"r", "t:3"} {
		if turn, got := tap(t, b, data); strings.Contains(got.HTML, "🍊") || len(turn.used) != 0 {
			t.Errorf("%s: %s, words %v", data, got.HTML, turn.used)
		}
	}
}

// With several subscriptions a button to pay is of the one its message shows, whichever is shown by the
// time it is pressed. One that names none asks again, and one of a subscription that is gone pays for none.
func TestPayForTheOneOnTheButton(t *testing.T) {
	b, p := newShop(t)
	for _, o := range worldOffers(false) {
		if o.Kind == offerRenew {
			o.User = new(int64(2))
			p.account.Offers = append(p.account.Offers, o)
		}
	}
	p.account.Subscriptions = append(p.account.Subscriptions, api.AccountSubscription{User: 2, Name: new("The other one")})
	for _, c := range []struct {
		screens []string // each leads to the next
		last    string   // the button of the last one that pays
		bare    string   // the same of a message that names no subscription
		kind    string
	}{
		{[]string{"r", "t:3:1"}, "py:3:y:1", "py:3:y", offerRenew},
		{[]string{"r", "t:2:1", "t:2.90:1"}, "py:2.90:s:1", "py:2.90:s", offerRenew},
		{[]string{"x", "xk:1:1"}, "xp:1:y:1", "xp:1:y", offerPackage},
		{[]string{"e"}, "ep:s:1", "ep:s", offerDevice},
	} {
		p.asked, p.account.Current = nil, new(int64(1))
		for i, data := range c.screens {
			next := c.last
			if i+1 < len(c.screens) {
				next = c.screens[i+1]
			}
			if _, got := tap(t, b, data); !strings.Contains(keys(t, got)+"\n", "> "+next+"\n") {
				t.Errorf("%s has no button %s:\n%s", data, next, keys(t, got))
			}
		}
		p.account.Current = new(int64(2)) // another message showed the other one
		tap(t, b, c.last)
		if len(p.asked) != 1 || p.asked[0].User != 1 || p.asked[0].Kind != c.kind {
			t.Errorf("%s asks for %+v", c.last, p.asked)
		}
		p.asked = nil
		if _, got := tap(t, b, c.bare); len(p.asked) != 0 || !strings.Contains(keys(t, got)+"\n", c.bare+":2\n") {
			t.Errorf("%s asks for %+v and shows\n%s", c.bare, p.asked, keys(t, got))
		}
		if turn, got := tap(t, b, strings.TrimSuffix(c.last, "1")+"3"); len(p.asked) != 0 || !strings.Contains(got.HTML, turn.NameOf(turn.Current())) {
			t.Errorf("one that is gone asks for %+v: %s", p.asked, got.HTML)
		}
	}
}

// Of the descriptions of a list the card names the one with the link, until it is without words or the
// tariff is off sale. A refusal that names none of them is of any.
func TestRefusedDescription(t *testing.T) {
	const list = " is not on the list of the links this message may have"
	for _, c := range []struct{ words, hint, want string }{
		{"https://Evil.dev/a", "text: evil.dev" + list, "degraded bot_text.description.3"},
		{"tg://user?id=1", `text: "tg://"` + list, "degraded bot_text.description.3"},
		{"https://пример.рф", "text: xn--e1afmkfd.xn--p1ai" + list, "degraded bot_text.description.3"},
		{"https://evil.dev", "text: this is no address a message may have", "degraded bot_text.description.2, degraded bot_text.description.3, degraded bot_text.description.4"},
	} {
		s := heldStage(t)
		s.panel.account.Offers = worldOffers(false)
		describe := func(id int64, words string) {
			for i, o := range s.panel.account.Offers {
				if *o.TariffID == id {
					s.panel.account.Offers[i].Description = &words
				}
			}
		}
		describe(2, "Good, see https://example.com")
		describe(3, c.words)
		describe(4, "Good too")
		s.bot.d.API = &till{panel: s.panel, shop: api.Shop{Selling: true, NewSubscriptions: true}}
		turn, _ := tap(t, s.bot, "b")
		if err := s.bot.withoutWords(turn, c.hint, errors.New("refused")); err != nil {
			t.Fatal(err)
		}
		if got := s.card.is(); got != c.want {
			t.Errorf("%s: the card has %s, want %s", c.hint, got, c.want)
		}
		if c.want != "degraded bot_text.description.3" {
			continue
		}
		tap(t, s.bot, "b")
		if got := s.card.is(); got != c.want {
			t.Errorf("the description is as it was, and the card has %s", got)
		}
		describe(3, "")
		tap(t, s.bot, "b")
		if got := s.card.is(); got != c.want+", recovered bot_text.description.3" {
			t.Errorf("without the description the card has %s", got)
		}
		describe(3, c.words)
		turn, _ = tap(t, s.bot, "b")
		if err := s.bot.withoutWords(turn, c.hint, errors.New("refused")); err != nil {
			t.Fatal(err)
		}
		s.panel.account.Offers = slices.DeleteFunc(s.panel.account.Offers, func(o api.Offer) bool { return *o.TariffID == 3 })
		tap(t, s.bot, "b")
		if once := c.want + ", recovered bot_text.description.3"; s.card.is() != once+", "+once {
			t.Errorf("with the tariff off sale the card has %s", s.card.is())
		}
	}
}

// A notice's button shows the packages or the renewal of its subscription, and of no other account's.
func TestScreensOfNotice(t *testing.T) {
	b, p := newShop(t)
	for data, want := range map[string]struct {
		next    string
		current int64
	}{"xu:1": {"x", 1}, "xu:2": {cmdMenu, 0}, "xu:": {cmdMenu, 0}, "ru:1": {"r", 1}, "ru:2": {cmdMenu, 0}} {
		p.current = 0
		r, arg := b.routeOf(data)
		next, notice, _ := b.act(t.Context(), asker{acc: testAcc, chat: anna.ID}, r, arg)
		if next != want.next || notice != "" || p.current != want.current {
			t.Errorf("%s leads to %s with %q, the current one is %d", data, next, notice, p.current)
		}
	}
}
