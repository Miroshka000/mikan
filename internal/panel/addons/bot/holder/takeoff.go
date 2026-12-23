package holder

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"mikan/internal/pace"
	"mikan/internal/tgapi"
)

const (
	// offEvery is how often Run looks for what a holder before left on the bot.
	offEvery = time.Minute
	// offNoteTime bounds the note of what is off, which the end of the time for the rest does not stop.
	offNoteTime = 5 * time.Second
)

// Run takes off the bot what Moved did not, as Telegram did not answer or the panel stopped meanwhile, until
// ctx ends.
func (h *Holder) Run(ctx context.Context) {
	for {
		h.tidy(ctx)
		if !pace.Sleep(ctx, offEvery) {
			return
		}
	}
}

func (h *Holder) tidy(ctx context.Context) {
	timed, cancel := context.WithTimeout(ctx, offEvery)
	defer cancel()
	if err := errors.Join(h.leaveGone(timed), h.takeOff(timed)); err != nil && ctx.Err() == nil {
		h.d.Log.Warn("addons v3: the commands or the menu button of the bot's holder before are still there", "err", err)
	}
}

// leaveGone has the face come off that is of an installation the bot is no more: the panel stopped between
// the change of the holder and Moved.
func (h *Holder) leaveGone(ctx context.Context) error {
	gone := func() (bool, error) {
		face, err := h.Face(ctx)
		if err != nil || face.Of == "" {
			return false, err
		}
		slot, err := Slot(ctx, h.d.Settings)
		return err == nil && slot != face.Of, err
	}
	if is, err := gone(); err != nil || !is {
		return err
	}
	done, err := h.ChangeFace(ctx)
	if err != nil {
		return err
	}
	defer done()
	if is, err := gone(); err != nil || !is { // the holder of now has put its own meanwhile
		return err
	}
	return h.NoteFace(ctx, (*Face).leave)
}

// leaveFace has the face of the former holder come off, and leaves what the holder of now has put there
// already: it may hear of the bot before Moved is called. An addon of protocol 2 left none in Face, so the
// commands of every language and the menu button come off whatever is noted, unless they are its successor's.
func (h *Holder) leaveFace(ctx context.Context) error {
	if h.d.Client == nil {
		return nil
	}
	done, err := h.ChangeFace(ctx) // the last call of the former holder may be on its way
	if err != nil {
		return err
	}
	defer done()
	slot, err := Slot(ctx, h.d.Settings)
	if err != nil {
		return err
	}
	return h.NoteFace(ctx, func(f *Face) {
		if f.Of != slot {
			f.leave()
		}
		if !slices.Contains(f.Languages, "") {
			f.Left = noted(f.Left, "", true)
		}
		f.LeftButton = f.LeftButton || f.MenuButton == ""
	})
}

// takeOff takes off the bot what holders before left there, each thing noted as it goes: what the end of ctx
// or the first failure leaves is for the next time. The button is the first, for it leads somewhere.
func (h *Holder) takeOff(ctx context.Context) error {
	if h.d.Client == nil {
		return nil
	}
	face, err := h.Face(ctx)
	if err != nil {
		return err
	}
	if face.LeftButton {
		if err := h.clear(ctx, func(f Face) bool { return f.LeftButton }, (*tgapi.Client).ResetMenuButton,
			func(f *Face) { f.LeftButton = false }); err != nil {
			return fmt.Errorf("the menu button: %w", err)
		}
	}
	for _, lang := range face.Left {
		if err := h.clear(ctx, func(f Face) bool { return slices.Contains(f.Left, lang) },
			func(bot *tgapi.Client, ctx context.Context) error { return known(bot.DeleteCommands(ctx, lang)) },
			func(f *Face) { f.Left = noted(f.Left, lang, false) }); err != nil {
			return fmt.Errorf("the commands for %q: %w", lang, err)
		}
	}
	return nil
}

// clear takes one thing off, unless the holder of now has put its own there since, and notes it. While the
// bot is off it stays for the next time.
func (h *Holder) clear(ctx context.Context, left func(Face) bool, off func(*tgapi.Client, context.Context) error, note func(*Face)) error {
	done, err := h.ChangeFace(ctx)
	if err != nil {
		return err
	}
	defer done()
	face, err := h.Face(ctx)
	bot := h.d.Client()
	if err != nil || !left(face) || bot == nil {
		return err
	}
	if err := off(bot, ctx); err != nil {
		return err
	}
	noting, cancel := context.WithTimeout(context.WithoutCancel(ctx), offNoteTime)
	defer cancel()
	return h.NoteFace(noting, note)
}

// known is err, the answer to a call about the commands for a language, but for a 400: Telegram knows no such
// language, so there is nothing for it.
func known(err error) error {
	var refused *tgapi.APIError
	if errors.As(err, &refused) && refused.Code == http.StatusBadRequest {
		return nil
	}
	return err
}
