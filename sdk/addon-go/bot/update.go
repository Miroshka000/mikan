package bot

import (
	"encoding/json"
	"errors"
)

// Link is what became of a code or a subscription address the subscriber sent: the panel has
// linked it before the bot gets the update.
type Link struct {
	// Result is one of linked, already, expired, invalid and others of the bot's page of the
	// documentation; a later panel may have more.
	Result string `json:"result"`
	// User is the subscription, 0 when the result names none.
	User int64 `json:"user"`
}

// Update is what the SDK reads of an update of Telegram: the field mikan the panel puts into those
// of a private chat.
type Update struct {
	ID int64
	// Account is the handle of who the bot talks to, "" for an update without the field.
	Account     string
	Interaction string
	Link        *Link // nil when the update linked nothing
}

// ParseUpdate reads one update of getUpdates as the proxy of the panel gave it.
func ParseUpdate(raw json.RawMessage) (Update, error) {
	var wire struct {
		ID    *int64 `json:"update_id"`
		Mikan struct {
			Account     string `json:"account"`
			Interaction string `json:"interaction"`
			Link        *Link  `json:"link"`
		} `json:"mikan"`
	}
	if json.Unmarshal(raw, &wire) != nil || wire.ID == nil {
		return Update{}, errors.New("this is no update of Telegram: it has no update_id")
	}
	return Update{ID: *wire.ID, Account: wire.Mikan.Account, Interaction: wire.Mikan.Interaction, Link: wire.Mikan.Link}, nil
}
