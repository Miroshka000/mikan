package telegrambot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/bottext"
	"mikan/internal/tgapi"
)

// A top-up of the balance by a transfer is a draft of the panel: it lacks its amount, which comes as
// a button or a message, then the screenshot of the transfer, the next picture in the chat.
const (
	cmdBalance = "bl"
	cmdTopup   = "bt"
)

// minorUnits are in one unit of a balance's currency.
const minorUnits = 100

// topupSteps are the amounts offered as buttons, in units of the balance's currency.
var topupSteps = []int64{100, 300, 500, 1000}

// maxWholeDigits keeps an amount in a message far from the bounds of a number; the panel has its own.
const maxWholeDigits = 9

// topupScreen is "bt": what the open top-up still lacks.
func topupScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	if t.onBalance() == nil {
		return balanceScreen(ctx, b, t, "")
	}
	draft, err := b.d.API.TopupDraft(ctx, t.Acc)
	if err != nil {
		return Screen{}, err
	}
	switch {
	case draft == nil:
		return balanceScreen(ctx, b, t, "")
	case draft.Amount == nil:
		return t.askAmount(), nil
	case draft.Details == "":
		b.mended(func(name string) bool { return name == WordsDetails })
	}
	return t.askTransfer(*draft), nil
}

// askAmount asks how much to put on the balance.
func (t *Turn) askAmount() Screen {
	balance := t.Account.Balance
	lines := []string{bold(t.W.TopupTitle), "", safe(t.W.TopupAmountAsk)}
	if bounds := topupBounds(t.W, balance); bounds != "" {
		lines = append(lines, safe(bounds))
	}
	var steps []tgapi.Button
	for _, step := range topupSteps {
		amount := step * minorUnits
		if low, high := balance.TopupMin, balance.TopupMax; low != nil && amount < low.Minor || high != nil && amount > high.Minor {
			continue
		}
		steps = append(steps, tgapi.Button{Text: t.W.Price(amount, balance.Amount.Currency), CallbackData: "ba:" + strconv.FormatInt(amount, 10)})
	}
	rows := [][]tgapi.Button{}
	if len(steps) > 0 {
		rows = append(rows, steps)
	}
	return Screen{HTML: t.WithNotice(strings.Join(lines, "\n")), Keyboard: &tgapi.Keyboard{InlineKeyboard: append(rows, t.cancelTopupRow())}}
}

// askTransfer tells where to send the money of draft and asks for the screenshot of the transfer.
func (t *Turn) askTransfer(draft api.AccountTopup) Screen {
	parts := []string{bold(fmt.Sprintf(t.W.TopupPay, t.price(*draft.Amount)))}
	rows := [][]tgapi.Button{t.cancelTopupRow()}
	if details := t.Words(WordsDetails, draft.Details); details != "" {
		parts = append(parts, details)
	} else if btn, ok := t.SupportButton(); ok {
		// The panel refused the details, as for a link in them: the support tells where to send it.
		rows = append([][]tgapi.Button{{btn}}, rows...)
	}
	parts = append(parts, safe(t.W.TopupShot))
	return Screen{HTML: t.WithNotice(strings.Join(parts, "\n\n")), Keyboard: &tgapi.Keyboard{InlineKeyboard: rows}}
}

func (t *Turn) cancelTopupRow() []tgapi.Button {
	return []tgapi.Button{{Text: t.W.Cancel, CallbackData: "bx"}}
}

// startTopup is "bt": it opens a top-up.
func startTopup(ctx context.Context, b *Bot, t *Turn, _ string) (next, notice string, err error) {
	if _, err := b.d.API.StartTopup(ctx, t.Acc, nil); err != nil {
		return topupRefused(t, cmdBalance, err)
	}
	return cmdTopup, "", nil
}

// buttonAmount is the amount a button carries, in minor units.
func buttonAmount(arg string) (minor int64, ok bool) {
	minor, err := strconv.ParseInt(arg, 10, 64)
	return minor, err == nil && minor > 0
}

// nameTopupAmount is "ba:<minor units>": the amount of the top-up, which it opens when there is none.
func nameTopupAmount(ctx context.Context, b *Bot, t *Turn, arg string) (next, notice string, err error) {
	on := t.onBalance()
	if on == nil {
		return cmdBalance, "", nil // the screen says that it is off
	}
	draft, err := b.d.API.TopupDraft(ctx, t.Acc)
	if err != nil {
		return cmdBalance, "", err
	}
	back := cmdBalance
	if draft != nil {
		back = cmdTopup
	}
	minor, ok := buttonAmount(arg)
	if !ok {
		return back, t.W.TopupBad, nil
	}
	amount := api.Money{Minor: minor, Currency: on.Currency, Exp: on.Exp}
	if draft == nil {
		_, err = b.d.API.StartTopup(ctx, t.Acc, &amount)
	} else {
		_, err = b.d.API.SetTopupAmount(ctx, t.Acc, draft.Topup, amount)
	}
	if err != nil {
		return topupRefused(t, back, err)
	}
	return cmdTopup, "", nil
}

// cancelTopup is "bx".
func cancelTopup(ctx context.Context, b *Bot, t *Turn, _ string) (next, notice string, err error) {
	draft, err := b.d.API.TopupDraft(ctx, t.Acc)
	if err != nil {
		return cmdBalance, "", err
	}
	if draft != nil {
		if err := b.d.API.CancelTopup(ctx, t.Acc, draft.Topup); err != nil && refusedFor(err) != "topup_none" {
			return topupRefused(t, cmdBalance, err)
		}
	}
	return cmdBalance, t.W.TopupCancelled, nil
}

// topupWants tells, without asking the panel, whether an open top-up may have a use for the
// message: an amount or a picture.
func topupWants(m *tgapi.Message) bool {
	_, amount := parseAmount(m.Text)
	return amount || m.Picture() != ""
}

// topupMessage takes such a message. next is the screen after it, "" when the message is not for a
// top-up and the chat goes on as usual. t has no account (Bot.Expand).
func topupMessage(ctx context.Context, b *Bot, t *Turn, m *tgapi.Message) (next, notice string, err error) {
	picture := m.Picture() != ""
	draft, err := b.d.API.TopupDraft(ctx, t.Acc)
	switch {
	case err != nil:
		return "", "", err
	case draft != nil && draft.Amount == nil && !picture:
		return b.takeAmount(ctx, t, draft.Topup, m.Text)
	case !picture:
		return "", "", nil
	case draft == nil:
		return b.earlyPicture(ctx, t)
	case draft.Amount == nil:
		return cmdTopup, t.W.TopupFirst, nil
	}
	// The panel finds the picture by the message it came with.
	if _, err := b.d.API.SubmitTopup(ctx, t.Acc, draft.Topup, m.MessageID); err != nil {
		if refusedFor(err) == "photo_used" {
			return cmdTopup, t.W.TopupPhotoUsed, nil // the top-up waits for another one
		}
		return topupRefused(t, cmdBalance, err)
	}
	return cmdBalance, fmt.Sprintf(t.W.TopupSent, t.price(*draft.Amount)), nil
}

// takeAmount gives the open top-up the amount in text.
func (b *Bot) takeAmount(ctx context.Context, t *Turn, topup int64, text string) (next, notice string, err error) {
	minor, ok := parseAmount(text)
	if !ok {
		return "", "", nil
	}
	if err := b.Expand(ctx, t, sectionBalance); err != nil {
		return "", "", err
	}
	on := t.onBalance()
	if on == nil {
		return cmdBalance, "", nil
	}
	if _, err := b.d.API.SetTopupAmount(ctx, t.Acc, topup, api.Money{Minor: minor, Currency: on.Currency, Exp: on.Exp}); err != nil {
		return topupRefused(t, cmdBalance, err)
	}
	return cmdTopup, "", nil
}

// earlyPicture answers a picture with no top-up open: most likely the screenshot of a transfer sent
// too early. A clean chat drops it, so the balance's screen says where a top-up starts.
func (b *Bot) earlyPicture(ctx context.Context, t *Turn) (next, notice string, err error) {
	if err := b.Expand(ctx, t, sectionBalance); err != nil {
		return "", "", err
	}
	if t.onBalance() == nil {
		return "", "", nil
	}
	return cmdBalance, t.W.TopupFirst, nil
}

// parseAmount reads "500", "500.50" or "500,5" as minor units.
func parseAmount(text string) (minor int64, ok bool) {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return -1
		case r == ',':
			return '.'
		}
		return r
	}, text)
	whole, frac, _ := strings.Cut(text, ".")
	if whole == "" || len(whole) > maxWholeDigits || len(frac) > 2 || strings.Trim(whole+frac, "0123456789") != "" {
		return 0, false
	}
	minor, err := strconv.ParseInt(whole+(frac + "00")[:2], 10, 64)
	return minor, err == nil && minor > 0
}

// topupRefused is the outcome of a step of a top-up that err stopped: the screen next with the
// panel's reason in the bot's words. An err that is no refusal goes on to the journal.
func topupRefused(t *Turn, next string, err error) (string, string, error) {
	switch refusedFor(err) {
	case "topup_amount":
		return next, t.W.TopupBad, nil
	case "topup_many":
		return next, t.W.TopupMany, nil
	case "balance_off":
		return next, t.W.BalanceOff, nil
	case "topup_none", "topup_gone", "topup_currency":
		return next, t.W.TopupNone, nil
	}
	return next, t.W.PayUnavailable, err
}

func topupBounds(w *bottext.WordTable, balance *api.AccountBalance) string {
	price := func(m *api.Money) string { return w.Price(m.Minor, m.Currency) }
	low, high := balance.TopupMin, balance.TopupMax
	switch {
	case low != nil && high != nil:
		return fmt.Sprintf(w.TopupFromTo, price(low), price(high))
	case low != nil:
		return fmt.Sprintf(w.TopupFrom, price(low))
	case high != nil:
		return fmt.Sprintf(w.TopupTo, price(high))
	}
	return ""
}
