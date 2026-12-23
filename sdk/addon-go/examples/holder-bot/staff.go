package main

import (
	"errors"

	"github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
)

const scopeChats = "bot:chats"

// tellStaff posts a payment to the chats the admin has granted. Many people read them, so the post
// has nothing of the subscriber in it; the proxy refuses his link there anyway.
func (h *holder) tellStaff(c *addon.Ctx, n *bot.Notice) error {
	if !formOf(c).StaffPosts || !c.Can(scopeChats) {
		return nil
	}
	chats, err := c.API.Bot.ListBotChats(c)
	if err != nil {
		return err
	}
	text := fill("Оплата {amount}: {title}.", n.Vars)
	var failed []error
	for _, to := range chats.Items {
		m := message{ChatID: to.ID, Text: text}
		if to.ThreadID != nil {
			m.ThreadID = *to.ThreadID // of a granted topic, and then a must
		}
		failed = append(failed, h.tg.send(c, m))
	}
	return errors.Join(failed...)
}
