package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/settings"
	"mikan/test/fakes/telegram"
)

// The way of a subscriber with a holder from the registry, over the listener's own HTTP: the code of a
// subscription's page links it, the menu, an offer, an invoice in Stars and its payment, the link, the
// subscription goes to another account with its owner's yes, and then the bot goes to another addon.
func TestBotFlow(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	bot := w.holder(communityBot)
	guest, dina := w.person("guest"), w.person("dina")
	w.allow(communityBot, "accounts:link", asksOwners)
	const kira = 9 // the subscription nobody linked

	started := bot.hears(guest, "/start "+w.codeOf(kira))
	if link := started.Mikan.Link; link == nil || link.Result != "linked" || link.User != kira || started.Message.Text != "/start" {
		t.Fatalf("the code came as %s", started.raw)
	}
	had := answered[account.Account](t, "the account", bot.about(started, http.MethodGet, "?expand=subscriptions,offers", nil), http.StatusOK)
	if len(had.Subscriptions) != 1 || had.Subscriptions[0].User != kira || had.Current == nil || *had.Current != kira {
		t.Fatalf("the account is %+v", had)
	}

	menu, _ := bot.does("sendMessage", map[string]any{"chat_id": guest.ID, "text": "Menu", "reply_markup": keyboard(map[string]any{"text": "Renew", "callback_data": "renew"})})
	bot.about(started, http.MethodPut, "/menu", map[string]any{"message_id": menu}).want(t, "the menu", http.StatusNoContent, "")
	if _, err := w.tg.Press(guest, menu, "renew"); err != nil {
		t.Fatal(err)
	}
	pressed := bot.next()
	if pressed.Press == nil || pressed.Press.Data != "renew" || pressed.Mikan.Account != started.Mikan.Account {
		t.Fatalf("the press came as %s", pressed.raw)
	}
	bot.does("answerCallbackQuery", map[string]any{"callback_query_id": pressed.Press.ID})

	offer := offerOf(t, had.Offers, "renew", "t_2_30")
	order := map[string]any{"kind": offer.Kind, "offer": offer.ID, "user": offer.User, "method": "stars"}
	invoice := answered[account.AccountInvoice](t, "the invoice", bot.about(pressed, http.MethodPost, "/invoices", order), http.StatusCreated)
	if invoice.Status != "pending" || invoice.Amount != priceBy(offer, "stars") {
		t.Fatalf("the invoice is %+v for %+v", invoice, offer)
	}
	bot.does("editMessageText", map[string]any{"chat_id": guest.ID, "message_id": menu, "text": "Pay",
		"reply_markup": keyboard(map[string]any{"text": "Pay", "url": invoice.PayURL})})
	if _, _, err := w.tg.Pay(guest, invoice.PayURL); err != nil {
		t.Fatal(err)
	}
	paid := bot.noticed()
	if paid.Type != "payment.paid" || paid.User != kira || paid.TgID != guest.ID || paid.Interaction == "" {
		t.Fatalf("the notice of the payment is %+v", paid)
	}
	now := answered[account.Account](t, "the account after it",
		bot.calls(paid.Interaction, http.MethodGet, "/accounts/"+paid.Account+"?expand=subscriptions", nil), http.StatusOK)
	if before, after := had.Subscriptions[0].ExpiresAt, now.Subscriptions[0].ExpiresAt; !after.Equal(before.AddDate(0, 0, 30)) {
		t.Errorf("the term went from %v to %v", before, after)
	}
	if got := bot.waiting(); len(got) != 0 {
		t.Errorf("the holder hears of the payment by %s", got[0].raw)
	}

	_, answer := bot.does("sendMessage", map[string]any{"chat_id": guest.ID, "text": fmt.Sprintf("{{mikan:sub_link:%d}}", paid.User)})
	address := w.world.SubBase + "/" + w.tokenOf(kira)
	if chat := w.tg.Messages(guest.ID); chat[len(chat)-1]["text"] != address || strings.Contains(string(answer.Result), w.tokenOf(kira)) {
		t.Errorf("the subscriber reads %v, the holder %s", chat[len(chat)-1]["text"], answer.Result)
	}

	asks := bot.hears(dina, "Give me the other one")
	bot.calls(asks.Mikan.Interaction, http.MethodPost, userPath(kira)+"/transfer", map[string]any{"to": asks.Mikan.Account}).want(t, "the transfer", http.StatusAccepted, "")
	question := w.asked(guest)
	if w.ownerOf(kira) != guest.ID {
		t.Error("the subscription moved before the answer")
	}
	w.answers(question, "y")
	if told := bot.noticed(); told.Type != "account.transfer.confirmed" || told.TgID != dina.ID || told.User != kira {
		t.Errorf("the notice of the transfer is %+v", told)
	}
	if owner := w.ownerOf(kira); owner != dina.ID {
		t.Errorf("the subscription is of %d", owner)
	}

	w.handOver(officialBot)
	if refused := bot.bot("getUpdates", nil); refused.Status != http.StatusForbidden || !strings.HasPrefix(refused.Description, "scope_denied:") {
		t.Errorf("the holder before: %+v", refused)
	}
	official := w.holder(officialBot)
	if got := official.hears(dina, "hello"); got.Message.Text != "hello" {
		t.Errorf("the new holder reads %s", got.raw)
	}
	if slot, err := holder.Slot(w.ctx, settings.New(w.st.Q)); err != nil || slot != officialBot {
		t.Errorf("the bot is of %q (%v)", slot, err)
	}
}

// keyboard is an inline keyboard of one button.
func keyboard(button map[string]any) map[string]any {
	return map[string]any{"inline_keyboard": [][]map[string]any{{button}}}
}

func offerOf(t *testing.T, offers []account.Offer, kind, id string) account.Offer {
	t.Helper()
	for _, o := range offers {
		if o.Kind == kind && o.ID == id {
			return o
		}
	}
	t.Fatalf("no offer %s %s in %+v", kind, id, offers)
	return account.Offer{}
}

// priceBy is the price of an offer paid by method, the zero Money for a method it does not have.
func priceBy(o account.Offer, method string) account.Money {
	for _, p := range o.Prices {
		if p.Method == method {
			return p.Amount
		}
	}
	return account.Money{}
}

// shot is a snapshot of the screens of the bot of protocol 2 (testdata/addons-v3/bot-golden), as much of
// it as an answer of the panel tells.
type shot struct {
	Steps []shotStep `json:"steps"`
}

type shotStep struct {
	Name  string          `json:"name"`
	Given json.RawMessage `json:"given"`
	In    struct {
		From, Text, Press string
	} `json:"in"`
	Calls []struct {
		Text     string `json:"text"`
		Keyboard [][]struct {
			Text string `json:"text"`
			Data string `json:"callback_data"`
		} `json:"keyboard"`
	} `json:"calls"`
}

// steps are those of a snapshot before it changes the panel of world.json.
func (w *botWorld) steps(name string) []shotStep {
	w.t.Helper()
	raw, err := os.ReadFile(filepath.Join(screensDir, w.lang, name+".json"))
	w.must(err)
	var s shot
	w.must(json.Unmarshal(raw, &s))
	for i, step := range s.Steps {
		if len(step.Given) > 0 {
			return s.Steps[:i]
		}
	}
	return s.Steps
}

// What the screens of the bot are made of comes from the panel over /api/v1 as they showed it before
// (§19): the variables in the admin's text of the menu, and of each offer its words and its price by every
// method. The screens of the bot itself are held to the same snapshots by part 9.4б2.
func TestAccountsMatchTheScreens(t *testing.T) {
	for _, lang := range []string{"ru", "en"} {
		t.Run(lang, func(t *testing.T) {
			w := newBotWorld(t, lang, communityBot)
			bot := w.holder(communityBot)
			menus := 0
			for _, step := range w.steps("menu") {
				if step.In.Text != "/start" || !strings.Contains(step.Calls[1].Text, " · ") {
					continue
				}
				menus++
				if got := w.menuText(bot, w.person(step.In.From)); got != step.Calls[1].Text {
					t.Errorf("%s:\n got %q\nwant %q", step.Name, got, step.Calls[1].Text)
				}
			}
			offers := 0
			for screen, press := range map[string]string{"renew": "t:", "packages": "xk:"} {
				offers += w.matchOffers(bot, w.steps(screen), press)
			}
			if menus < 8 || offers < 10 {
				t.Errorf("only %d menus and %d offers are compared", menus, offers)
			}
		})
	}
}

// menuText is the menu of person as the bot makes it of the panel's answers.
func (w *botWorld) menuText(bot *holderBot, person telegram.Person) string {
	w.t.Helper()
	came := bot.hears(person, "/start")
	type config struct {
		Texts struct {
			Main string `json:"main"`
		} `json:"texts"`
	}
	type service struct {
		Brand string `json:"brand"`
	}
	main := answered[config](w.t, "the setup of the bot", bot.calls("", http.MethodGet, "/bot/config", nil), http.StatusOK).Texts.Main
	brand := answered[service](w.t, "the service", bot.calls("", http.MethodGet, "/service", nil), http.StatusOK).Brand
	a := answered[account.Account](w.t, "the account", bot.about(came, http.MethodGet, "?expand=subscriptions", nil), http.StatusOK)
	for _, s := range a.Subscriptions {
		if a.Current != nil && s.User == *a.Current {
			vars := map[string]string{"brand": brand, "name": s.Name}
			for name, v := range s.Vars {
				vars[name] = v
			}
			return bottext.Fill(main, vars)
		}
	}
	return ""
}

// screenMethods are the methods of world.json by what the snapshots have for them in callback_data.
var screenMethods = map[string]string{"s": "stars", "y": "yookassa", "c": "cryptobot", "a-platega": "platega"}

// matchOffers compares the screens of one offer, opened by the button press, with the offers of the panel,
// and tells how many there were.
func (w *botWorld) matchOffers(bot *holderBot, steps []shotStep, press string) (compared int) {
	w.t.Helper()
	seen := map[string][]account.Offer{}
	words := bottext.Words(w.lang)
	for _, step := range steps {
		id, ok := strings.CutPrefix(step.In.Press, press)
		if !ok {
			continue
		}
		screen := step.Calls[len(step.Calls)-1]
		var methods int
		for _, row := range screen.Keyboard {
			if strings.HasPrefix(row[0].Data, "py:") || strings.HasPrefix(row[0].Data, "xp:") {
				methods++
			}
		}
		if methods == 0 { // the terms of a tariff, or a refusal
			continue
		}
		if _, there := seen[step.In.From]; !there {
			came := bot.hears(w.person(step.In.From), "/start")
			seen[step.In.From] = append(w.offersOf(bot, came, ""), w.offersOf(bot, came, "?kind=package")...)
		}
		o := w.offerOnScreen(seen[step.In.From], press, id)
		text := "<b>" + bottext.Fill("{title}", map[string]string{"title": o.Title}) + "</b>\n" + bottext.Fill("{summary}", map[string]string{"summary": o.Summary})
		for _, line := range o.Contents {
			text += "\n   " + bottext.Fill("{line}", map[string]string{"line": line})
		}
		if o.Description != "" {
			text += "\n" + bottext.Fill("{text}", map[string]string{"text": o.Description})
		}
		if head, _, _ := strings.Cut(screen.Text, "\n\n"); head != text {
			w.t.Errorf("%s:\n got %q\nwant %q", step.Name, text, head)
		}
		if len(o.Prices) != methods {
			w.t.Errorf("%s: %d prices, the screen has %d", step.Name, len(o.Prices), methods)
		}
		for _, row := range screen.Keyboard[:methods] {
			method := screenMethods[row[0].Data[strings.LastIndex(row[0].Data, ":")+1:]]
			price := priceBy(o, method)
			if shown := words.Price(price.Minor, price.Currency); !strings.HasSuffix(row[0].Text, " — "+shown) {
				w.t.Errorf("%s: by %s the panel asks %s, the button says %q", step.Name, method, shown, row[0].Text)
			}
		}
		compared++
	}
	return compared
}

func (w *botWorld) offersOf(bot *holderBot, u heldUpdate, query string) []account.Offer {
	w.t.Helper()
	type list struct {
		Items []account.Offer `json:"items"`
	}
	return answered[list](w.t, "the offers", bot.about(u, http.MethodGet, "/offers"+query, nil), http.StatusOK).Items
}

// offerOnScreen is the offer the button press+id opens: "2.90" is the term of 90 days of the tariff 2, "3"
// the first term of the tariff 3 or, of the packages, the package 3.
func (w *botWorld) offerOnScreen(offers []account.Offer, press, id string) account.Offer {
	w.t.Helper()
	tariff, days, term := strings.Cut(id, ".")
	for _, o := range offers {
		switch {
		case press == "xk:" && o.ID == "p_"+id,
			press == "t:" && term && o.ID == "t_"+tariff+"_"+days,
			press == "t:" && !term && o.FirstTerm && strings.HasPrefix(o.ID, "t_"+tariff+"_"):
			return o
		}
	}
	w.t.Fatalf("no offer for the button %s%s", press, id)
	return account.Offer{}
}
