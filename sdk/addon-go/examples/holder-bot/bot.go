package main

import (
	"errors"

	"github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

// holder is the bot: what the subscribers and the panel send comes to its methods.
type holder struct {
	addon *addon.App
	tg    *telegram
}

func newHolder(options ...addon.Option) *holder {
	a := addon.New(append([]addon.Option{addon.WithManifest(manifestJSON)}, options...)...)
	h := &holder{addon: a, tg: newTelegram(a.BotAPI())}
	a.Go("updates", h.updates)
	a.Notice(h.notice)
	addon.Settings(a, checkForm)
	a.Check(h.check)
	return h
}

// codeOf is the code of a refusal of the panel, by its API or by the proxy of the bot, "" for any
// other error.
func codeOf(err error) string {
	var refused *api.Error
	if errors.As(err, &refused) {
		return refused.Code
	}
	var tgErr *telegramError
	if errors.As(err, &tgErr) {
		return tgErr.panelCode
	}
	return ""
}
