package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

func (b *bot) showMenu(ctx context.Context, chatID int64, mk *mikanField) error {
	view, err := b.fetchAccount(ctx, mk)
	if err != nil {
		return err
	}
	text, rows := renderMenu(view, b.settings.get())
	return b.tg.send(ctx, outgoing{ChatID: chatID, Text: text, ReplyMarkup: &inlineKeyboard{Rows: rows}})
}

func renderMenu(v accountView, s botSettings) (string, [][]button) {
	var text strings.Builder
	var rows [][]button
	if len(v.Subscriptions) == 0 {
		text.WriteString("Подписок пока нет.\n")
	}
	for _, sub := range v.Subscriptions {
		fmt.Fprintf(&text, "• %s: %s, до %s (%s)\n", sub.Name, sub.Tariff, sub.Until, sub.State)
		rows = append(rows, []button{{Text: "Ссылка «" + sub.Name + "»", CallbackData: cbLink + strconv.FormatInt(sub.ID, 10)}})
	}
	if v.Balance != nil {
		fmt.Fprintf(&text, "Баланс: %s\n", v.Balance)
	}
	for _, o := range v.Offers {
		rows = append(rows, []button{{Text: o.Title + " — " + o.Price.String(), CallbackData: cbBuy + o.ID}})
	}
	if s.StatusURL != "" {
		// Allowed by the proxy only because the field carries x-mikan-links and
		// the admin approved its host (the addons-v3/manifest and addons-v3/bot docs).
		rows = append(rows, []button{{Text: "Статус сервиса", URL: s.StatusURL}})
	}
	return text.String(), rows
}

// chooseMethod shows payment methods of an offer, or goes straight to the
// invoice when there is only one.
func (b *bot) chooseMethod(ctx context.Context, chatID int64, mk *mikanField, offerID string) error {
	view, err := b.fetchAccount(ctx, mk)
	if err != nil {
		return err
	}
	offer, ok := view.offer(offerID)
	if !ok {
		return b.tg.send(ctx, outgoing{ChatID: chatID, Text: "Это предложение уже недоступно. /menu"})
	}
	if len(offer.Methods) <= 1 {
		return b.invoice(ctx, chatID, mk, offer, firstOrEmpty(offer.Methods))
	}
	rows := make([][]button, 0, len(offer.Methods))
	for _, m := range offer.Methods {
		rows = append(rows, []button{{Text: m, CallbackData: cbPay + offer.ID + ":" + m}})
	}
	return b.tg.send(ctx, outgoing{ChatID: chatID, Text: "Способ оплаты:", ReplyMarkup: &inlineKeyboard{Rows: rows}})
}

func (b *bot) sendInvoice(ctx context.Context, chatID int64, mk *mikanField, offerID, method string) error {
	view, err := b.fetchAccount(ctx, mk)
	if err != nil {
		return err
	}
	offer, ok := view.offer(offerID)
	if !ok {
		return b.tg.send(ctx, outgoing{ChatID: chatID, Text: "Это предложение уже недоступно. /menu"})
	}
	return b.invoice(ctx, chatID, mk, offer, method)
}

// invoice issues the invoice and sends its pay_url as a button. The key is
// built from the interaction: a redelivered update repeats the same key, and
// the panel answers with the same invoice instead of a second one (the addons-v3/runtime docs).
func (b *bot) invoice(ctx context.Context, chatID int64, mk *mikanField, o offerView, method string) error {
	keys := newIdemSeq("itx", mk.Interaction)
	inv, err := b.createInvoice(ctx, mk, keys, invoiceRequest{Kind: o.Kind, Offer: o.ID, User: o.User, Method: method})
	if err != nil {
		return err
	}
	pay := [][]button{{{Text: "Оплатить " + o.Price.String(), URL: inv.PayURL}}}
	return b.tg.send(ctx, outgoing{ChatID: chatID, Text: o.Title, ReplyMarkup: &inlineKeyboard{Rows: pay}})
}

// sendSubLink never sees the link: the panel substitutes the placeholder for
// the recipient only if their account owns subscription user, and returns the
// placeholder back in the sendMessage echo (the addons-v3/bot docs). The placeholder stands on
// its own line, outside any entity, as the substitution rules require.
func (b *bot) sendSubLink(ctx context.Context, chatID, user int64) error {
	placeholder := "{{mikan:sub_link:" + strconv.FormatInt(user, 10) + "}}"
	rows := [][]button{
		{{Text: "Скопировать", CopyText: &copyText{Text: placeholder}}},
		{{Text: "Подключить в Happ", URL: "{{mikan:import:happ:" + strconv.FormatInt(user, 10) + "}}"}},
	}
	return b.tg.send(ctx, outgoing{
		ChatID:      chatID,
		Text:        "Ваша ссылка подписки:\n" + placeholder,
		ReplyMarkup: &inlineKeyboard{Rows: rows},
	})
}

func firstOrEmpty(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}
