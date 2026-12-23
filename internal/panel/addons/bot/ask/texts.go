package ask

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"strconv"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgapi"
	"mikan/internal/tgtext"
)

// nameOf is the name of a subscription in Telegram HTML. Its subscriber or the addon may have given it
// one with markup or an address: the panel's message makes no link of it.
func nameOf(ctx context.Context, q *db.Queries, user int64) (string, error) {
	u, err := q.GetUser(ctx, user)
	if err != nil {
		return "", fmt.Errorf("ask: the subscription: %w", err)
	}
	return tgtext.Unlinked(u.Name).HTML(), nil
}

// accountOf is how an account is named to the owner of the subscription it asks for, in Telegram HTML:
// by what its person chose and by its number, which nobody chooses.
func accountOf(ctx context.Context, q *db.Queries, tgID int64) (string, error) {
	number := "Telegram ID " + strconv.FormatInt(tgID, 10)
	chat, err := q.GetTgChat(ctx, tgID)
	if errors.Is(err, sql.ErrNoRows) {
		return number, nil
	}
	if err != nil {
		return "", fmt.Errorf("ask: the account that asks: %w", err)
	}
	if chat.Username != "" {
		return "@" + html.EscapeString(chat.Username) + ", " + number, nil
	}
	if name := tgtext.Unlinked(chat.FirstName).HTML(); name != "" {
		return name + ", " + number, nil
	}
	return number, nil
}

// tell has account tgID hear what came of a question about subscription user, once the transaction q is
// committed and told is run: as the event typ, by the installation that holds the bot, or by the panel
// itself with the HTML text when none does that gets the notices ("": the panel says nothing).
func (s *Questions) tell(ctx context.Context, q *db.Queries, typ string, user, tgID int64, data events.Settled, text string) (told func(), err error) {
	iid, err := holder.Slot(ctx, settings.New(q))
	if err != nil {
		return nil, fmt.Errorf("ask: who holds the bot: %w", err)
	}
	notices, err := q.AddonTellsNotices(ctx, iid)
	if err != nil {
		return nil, fmt.Errorf("ask: who tells the subscribers: %w", err)
	}
	if notices {
		if err := feed.EmitTo(ctx, q, iid, s.d.Now(), typ, user, tgID, data, ""); err != nil {
			return nil, fmt.Errorf("ask: tell the holder of the bot: %w", err)
		}
		return s.d.Told, nil
	}
	return func() {
		s.d.Told()
		if text != "" {
			s.write(tgID, text)
		}
	}, nil
}

// write has the panel write to an account by itself.
func (s *Questions) write(chat int64, text string) {
	if out := s.d.Bot.Outbox(); out != nil {
		out.Notice(chat, func(ctx context.Context, c *tgapi.Client) error {
			_, err := c.Send(ctx, chat, text, nil, false)
			return err
		}, nil)
	}
}
