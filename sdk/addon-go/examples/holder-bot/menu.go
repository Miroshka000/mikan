package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/events"
)

// accountParts is what the menu shows. One request reads it all.
const accountParts = "subscriptions,offers,balance"

func (h *holder) showMenu(c *addon.Ctx, chatID int64) error {
	account, err := c.API.Accounts.GetAccount(c, c.Subject.Account, api.GetAccountQuery{Expand: accountParts})
	if err != nil {
		return err
	}
	text, rows := menu(account, formOf(c))
	return h.tg.send(c, message{ChatID: chatID, Text: text, Keyboard: &keyboard{rows}})
}

func menu(a *api.Account, f form) (string, [][]button) {
	text := &strings.Builder{}
	fmt.Fprintf(text, "%s\n\n", f.Welcome)
	var rows [][]button
	if len(a.Subscriptions) == 0 {
		text.WriteString("Подписок пока нет.\n")
	}
	for _, s := range a.Subscriptions {
		fmt.Fprintf(text, "• %s: %s, до %s\n", nameOf(s), s.Tariff, s.Vars["until"])
		rows = append(rows, []button{{Text: "Ссылка: " + nameOf(s), Callback: onLink + strconv.FormatInt(s.User, 10)}})
	}
	if a.Balance != nil && a.Balance.Enabled && a.Balance.Amount != nil {
		fmt.Fprintf(text, "Баланс: %s\n", moneyText(events.Money(*a.Balance.Amount)))
	}
	for _, o := range a.Offers {
		title := o.Title + ", " + o.Summary
		if o.User != nil {
			title = "Продлить №" + strconv.FormatInt(*o.User, 10) + ": " + title
		}
		if data, ok := callback(onBuy, userOf(o), o.ID); ok {
			rows = append(rows, []button{{Text: title, Callback: data}})
		}
	}
	if f.StatusURL != "" {
		// The proxy lets it through as the field has x-mikan-links and the admin approved the host.
		rows = append(rows, []button{{Text: "Статус сервиса", URL: f.StatusURL}})
	}
	return text.String(), rows
}

// nameOf is the name of a subscription, which comes only with users:read and pii: the example does
// not ask for them.
func nameOf(s api.AccountSubscription) string {
	if s.Name != nil {
		return *s.Name
	}
	return "№" + strconv.FormatInt(s.User, 10)
}

// userOf is the subscription an offer is for, 0 for an offer of a new one.
func userOf(o api.Offer) int64 {
	if o.User == nil {
		return 0
	}
	return *o.User
}

// callback is the data of a button, not ok when Telegram would not take it.
func callback(action string, user int64, parts ...string) (string, bool) {
	data := action + strconv.FormatInt(user, 10) + ":" + strings.Join(parts, ":")
	return data, len(data) <= callbackBytes
}

// offer reads an offer anew: since the button was drawn it may have gone, or have another price.
// Several subscriptions may have an offer of one id.
func offer(c *addon.Ctx, user int64, id string) (*api.Offer, error) {
	account, err := c.API.Accounts.GetAccount(c, c.Subject.Account, api.GetAccountQuery{Expand: "offers"})
	if err != nil {
		return nil, err
	}
	for _, o := range account.Offers {
		if o.ID == id && userOf(o) == user {
			return &o, nil
		}
	}
	return nil, nil
}

const offerGone = "Это предложение уже недоступно. Откройте меню: /menu"

// choose asks how to pay. The price depends on it: Stars have their own, and the balance its currency.
func (h *holder) choose(c *addon.Ctx, chatID, user int64, id string) error {
	o, err := offer(c, user, id)
	if err != nil {
		return err
	}
	if o == nil || len(o.Prices) == 0 {
		return h.tg.send(c, message{ChatID: chatID, Text: offerGone})
	}
	var rows [][]button
	for _, p := range o.Prices {
		if data, ok := callback(onPay, user, o.ID, p.Method); ok {
			rows = append(rows, []button{{Text: p.Title + ": " + moneyText(events.Money(p.Amount)), Callback: data}})
		}
	}
	return h.tg.send(c, message{ChatID: chatID, Text: o.Title + ". Чем оплатить?", Keyboard: &keyboard{rows}})
}

// pay has the panel make the invoice. The SDK gives the call a key made of the update, so an update
// that comes again gets the same invoice, and a second press a new one.
func (h *holder) pay(c *addon.Ctx, chatID, user int64, id, method string) error {
	o, err := offer(c, user, id)
	if err != nil {
		return err
	}
	if o == nil {
		return h.tg.send(c, message{ChatID: chatID, Text: offerGone})
	}
	invoice, err := c.API.Accounts.CreateAccountInvoice(c, c.Subject.Account,
		api.AddonInvoiceInputBody{Kind: o.Kind, Offer: o.ID, User: o.User, Method: method})
	if err != nil {
		return err
	}
	return h.tg.send(c, invoiceMessage(chatID, invoice))
}

func invoiceMessage(chatID int64, i *api.AccountInvoice) message {
	m := message{ChatID: chatID}
	switch {
	case i.Status == "confirmation_pending":
		m.Text = "Подтвердите оплату с баланса: кнопка в сообщении рядом."
	case i.Status == "paid":
		m.Text = "Оплачено с баланса."
	case i.PayURL != nil:
		// The proxy passes exactly this address, as the invoice is this addon's.
		m.Text = "Счёт: " + i.Title
		m.Keyboard = &keyboard{[][]button{{{Text: "Оплатить " + moneyText(events.Money(i.Amount)), URL: *i.PayURL}}}}
	default:
		m.Text = "Счёт создан: " + i.Title
	}
	return m
}

// sendLink sends the link of a subscription without seeing it: the panel puts it in place of the
// placeholder, and only for the owner of the subscription.
func (h *holder) sendLink(c *addon.Ctx, chatID, user int64) error {
	link := placeholder("sub_link", user)
	return h.tg.send(c, message{ChatID: chatID, Text: "Ваша ссылка подписки:\n" + link, Keyboard: &keyboard{[][]button{
		{{Text: "Скопировать", Copy: &copyText{link}}},
		{{Text: "Подключить в Happ", URL: placeholder("import:happ", user)}},
	}}})
}

// placeholder stands apart in a text, and is the whole address of a button.
func placeholder(name string, user int64) string {
	return "{{mikan:" + name + ":" + strconv.FormatInt(user, 10) + "}}"
}

// moneyText writes an amount out by its digits: a float would round a large one.
func moneyText(m events.Money) string {
	digits := strconv.FormatInt(m.Minor, 10)
	if exp := int(m.Exp); exp > 0 {
		digits = fmt.Sprintf("%0*d", exp+1, m.Minor)
		digits = digits[:len(digits)-exp] + "." + digits[len(digits)-exp:]
	}
	return digits + " " + m.Currency
}
