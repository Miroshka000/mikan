package telegrambot

import (
	"context"
	"fmt"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgapi"
)

const offerDevice = "device"

// deviceScreen is "e": one more device for the subscription shown.
func deviceScreen(ctx context.Context, b *Bot, t *Turn, _ string) (Screen, error) {
	o := b.deviceOffer(ctx, t)
	if o == nil {
		return t.said(t.W.DeviceGone, "s"), nil
	}
	d := o.Device
	lines := []string{"<b>" + safe(fmt.Sprintf(t.W.DeviceTitle, t.NameOf(t.Current()))) + "</b>", "",
		safe(fmt.Sprintf(t.W.DeviceNow, d.Limit, d.Limit+1))}
	switch {
	case d.Kept:
		lines = append(lines, safe(t.W.DeviceKeep))
	case d.Until != nil:
		lines = append(lines, safe(fmt.Sprintf(t.W.DeviceUntil, t.W.Date(*d.Until))))
	}
	if left := d.Max - d.Bought; left > 0 {
		lines = append(lines, safe(fmt.Sprintf(t.W.DeviceLeft, left)))
	}
	lines = append(lines, "", t.W.PayHow)
	return Screen{HTML: t.WithNotice(strings.Join(lines, "\n")),
		Keyboard: &tgapi.Keyboard{InlineKeyboard: append(payRows(t.W, "ep:", o.Prices), t.backRow("s"))}}, nil
}

// deviceInvoiceScreen is "ep:<method>": its invoice.
func deviceInvoiceScreen(ctx context.Context, b *Bot, t *Turn, code string) (Screen, error) {
	o := b.deviceOffer(ctx, t)
	if o == nil {
		return t.said(t.W.DeviceGone, "e"), nil
	}
	return b.pay(ctx, t, purchase{offer: *o, user: t.Current().User, title: o.Title, done: t.W.PayDevice, gone: t.W.DeviceGone, code: code, back: "e"}), nil
}

// deviceOffer is one more device for the subscription shown, nil when it may have none.
func (b *Bot) deviceOffer(ctx context.Context, t *Turn) *api.Offer {
	offers, err := b.offersFor(ctx, t, offerDevice, t.Current().User)
	if err != nil {
		b.d.Log.Warn("one more device", "err", err)
		return nil
	}
	if len(offers) == 0 || offers[0].Device == nil {
		return nil
	}
	return &offers[0]
}
