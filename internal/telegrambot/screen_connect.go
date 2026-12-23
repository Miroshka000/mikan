package telegrambot

import (
	"context"
	"fmt"

	"mikan/internal/bottext"
	"mikan/internal/tgapi"
)

// connectScreen is "c": the link of the subscription and how to add it to an app. The bot never
// sees the link: the panel puts it in place of the placeholder.
func connectScreen(_ context.Context, _ *Bot, t *Turn, _ string) (Screen, error) {
	user := t.Current().User
	text := bottext.LinkPlaceholder("<b>"+t.W.ConnectTitle+"</b>\n\n"+fmt.Sprintf(t.W.ConnectText, "{link}"), user)
	rows := [][]tgapi.Button{{{Text: t.W.CopyLink, CopyText: &tgapi.CopyText{Text: bottext.LinkPlaceholder("{link}", user)}}}}
	if t.Cfg.MiniApp {
		rows = append(rows, []tgapi.Button{{Text: t.W.OpenPage, WebApp: &tgapi.WebApp{URL: miniAppURL}}})
	}
	return Screen{HTML: t.WithNotice(text), Keyboard: &tgapi.Keyboard{InlineKeyboard: append(rows, t.backRow(cmdMenu))}}, nil
}
