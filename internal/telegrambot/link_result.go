package telegrambot

import (
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
)

// linkNotice is the line over the menu about what the panel linked by the message, plain text. A
// result a later panel may have says nothing: the menu comes all the same.
func linkNotice(t *Turn, link *bot.Link) string {
	switch link.Result {
	case "linked":
		return fmt.Sprintf(t.W.Linked, t.nameOfLinked(link.User))
	case "already":
		return fmt.Sprintf(t.W.AlreadyLinked, t.nameOfLinked(link.User))
	case "expired":
		return t.W.LinkExpired
	case "invalid":
		return t.W.LinkInvalid
	case "limit":
		return fmt.Sprintf(t.W.LinkLimit, t.Service.SubscriptionsMax)
	case "asked":
		return t.W.TransferAsked
	case "busy":
		return t.W.TransferBusy
	case "declined":
		return t.W.TransferDeniedNew
	}
	return ""
}

// nameOfLinked is the name of a subscription of the account, its id when it has gone since.
func (t *Turn) nameOfLinked(user int64) string {
	s := t.Subscription(user)
	if s == nil {
		s = &api.AccountSubscription{User: user}
	}
	return t.NameOf(s)
}
