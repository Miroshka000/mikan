package holder

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
)

const (
	// maxBuffered is how many updates wait for a holder that does not take them.
	maxBuffered = 2000
	// fullTellEvery is how often the log says that they are dropped.
	fullTellEvery = time.Minute
	// takePage is how many updates nobody held are read at once, takeTries how often one that
	// cannot be taken over is tried before it is dropped, as the gateway drops one of its own.
	takePage  = 100
	takeTries = 5
)

// The types of updates a holder gets, by their names in allowed_updates.
const (
	kindMessage = "message"
	kindPress   = "callback_query"
)

// subject is the message an update is or whose button it presses, and the update's type; nil: it is
// not a holder's, as a payment or what is not from a private chat.
func subject(up tgapi.Update) (m *tgapi.Message, kind string) {
	switch {
	case up.CallbackQuery != nil:
		m, kind = up.CallbackQuery.Message, kindPress
	case up.Message != nil && up.Message.From != nil && up.Message.SuccessfulPayment == nil && up.Message.RefundedPayment == nil:
		m, kind = up.Message, kindMessage
	}
	if m == nil || m.Chat.Type != "private" {
		return nil, ""
	}
	return m, kind
}

// prepare does with an update what the panel does itself and gives it as the holder iid is to see
// it; nil: there is nothing for the holder. tgate.ErrClosedChat: it is of a chat no holder gets.
func (h *Holder) prepare(ctx context.Context, iid string, up tgapi.Update) (*v3store.HeldUpdate, error) {
	m, kind := subject(up)
	if m == nil {
		return nil, nil
	}
	if ours, err := h.press(ctx, up); ours {
		return nil, err
	}
	switch closed, err := h.Closed(ctx, m.Chat.ID); {
	case err != nil:
		return nil, err
	case closed:
		return nil, tgate.ErrClosedChat
	}
	held := &v3store.HeldUpdate{ID: up.UpdateID, TgID: m.Chat.ID, Kind: kind}
	if kind == kindMessage && h.linker != nil {
		changed, link, err := h.linker.Intercept(ctx, up)
		if err != nil {
			return nil, err
		}
		up = changed
		if link != nil {
			if held.Link, err = json.Marshal(link); err != nil {
				return nil, err
			}
		}
	}
	// Before the message is cleaned: one that quotes it, or that it quotes, is looked for there.
	if err := h.note(ctx, iid, m, kind); err != nil {
		return nil, err
	}
	bodies, err := h.redact.Updates(ctx, iid, [][]byte{up.Raw})
	if errors.Is(err, echo.ErrUnreadable) {
		h.d.Log.Warn("addons v3: an update of the bot cannot be read and is dropped", "update", held.ID)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	held.Body = bodies[0]
	return held, nil
}

// press gives the panel the press of a button of its own; ours: up is one, and no holder's.
func (h *Holder) press(ctx context.Context, up tgapi.Update) (ours bool, err error) {
	if up.CallbackQuery == nil || !strings.HasPrefix(up.CallbackQuery.Data, PanelPrefix) {
		return false, nil
	}
	if h.presses == nil {
		return true, nil
	}
	return true, h.presses.Press(ctx, up.CallbackQuery)
}

// note puts the message of an update into the ledger of iid. The one whose button is pressed is the
// holder's own from then on: the next screen is drawn in its place, whoever sent it.
func (h *Holder) note(ctx context.Context, iid string, m *tgapi.Message, kind string) error {
	if kind == kindPress {
		return h.ledger.Record(ctx, iid, m.Chat.ID, []int64{m.MessageID}, rules.Own)
	}
	if id, unique := m.PictureFile(); id != "" && unique != "" {
		return h.ledger.messages.AddPicture(ctx, iid, v3store.BotMessage{Chat: m.Chat.ID, ID: m.MessageID}, id, unique, h.d.Now())
	}
	return h.ledger.Record(ctx, iid, m.Chat.ID, []int64{m.MessageID}, rules.Incoming)
}

// keep stores an update that came for the holder iid.
func (h *Holder) keep(ctx context.Context, iid string, up tgapi.Update) error {
	held, err := h.prepare(ctx, iid, up)
	if err != nil || held == nil {
		return err
	}
	n, err := h.updates.Count(ctx, iid)
	if err != nil {
		return err
	}
	if n >= maxBuffered {
		h.tellFull(iid, n)
		return nil
	}
	if err := h.updates.Add(ctx, iid, *held, h.d.Now()); err != nil {
		return err
	}
	// The bot may have changed hands while the update was prepared. Whoever has it now is to get it: Telegram
	// sends again what is not taken.
	switch slot, err := Slot(ctx, h.d.Settings); {
	case err != nil:
		return err
	case slot != iid:
		if err := h.updates.Drop(ctx, iid); err != nil {
			return err
		}
		return errMoved
	}
	h.news.Kick()
	return nil
}

// errMoved is an update that came for a holder the bot has left meanwhile.
var errMoved = errors.New("holder: the bot has changed hands")

// tellFull says, once in fullTellEvery, that iid does not take its updates and new ones are dropped.
func (h *Holder) tellFull(iid string, kept int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.d.Now()
	if now.Sub(h.toldFull) < fullTellEvery {
		return
	}
	h.toldFull = now
	h.d.Log.Warn("addons v3: the holder of the bot does not take its updates, new ones are dropped", "addon", iid, "kept", kept)
}

// takeUnheld gives iid the updates that came while nobody held the bot. They are as Telegram sent
// them, so each goes the way of a new one first; one done is saved at once and is not done twice.
func (h *Holder) takeUnheld(ctx context.Context, iid string) error {
	select {
	case h.taking <- struct{}{}:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	defer func() { <-h.taking }()
	for {
		rows, err := h.updates.Unheld(ctx, takePage)
		if err != nil || len(rows) == 0 {
			return err
		}
		for _, row := range rows {
			if err := h.takeOne(ctx, iid, row); err != nil {
				return err
			}
		}
	}
}

// takeOne takes over one update nobody held.
func (h *Holder) takeOne(ctx context.Context, iid string, row v3store.RawUpdate) error {
	var up tgapi.Update
	if json.Unmarshal(row.Body, &up) != nil {
		return h.updates.DropUnheld(ctx, row.ID)
	}
	held, err := h.prepare(ctx, iid, up)
	switch {
	case errors.Is(err, tgate.ErrClosedChat):
		held = nil
	case err != nil && ctx.Err() != nil:
		return err
	case err != nil:
		if h.failed[row.ID]++; h.failed[row.ID] < takeTries {
			return err
		}
		h.d.Log.Error("addons v3: an update that waited for a holder is given up", "update", row.ID, "err", err)
		held = nil
	}
	delete(h.failed, row.ID)
	if held == nil {
		return h.updates.DropUnheld(ctx, row.ID)
	}
	held.ID = row.ID
	return h.updates.Take(ctx, iid, *held)
}
