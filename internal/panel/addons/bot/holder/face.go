package holder

import (
	"context"
	"slices"

	"mikan/internal/panel/settings"
)

// faceKey is the setting with the Face.
const faceKey = "addons.bot_face"

// Face is what holders put on the bot itself, where every subscriber sees it: Telegram keeps it when the
// bot goes to another holder, and whoever gives the bot over takes it off (part 7.9).
type Face struct {
	// Languages are those the holder gave commands for, "" for the list of every other language.
	Languages []string `json:"languages,omitempty"`
	// MenuButton is the type of the button beside the input field, "" for Telegram's own.
	MenuButton string `json:"menu_button,omitempty"`
}

// SetCommands notes that the bot has commands for lang now, or none.
func (f *Face) SetCommands(lang string, there bool) {
	i, had := slices.BinarySearch(f.Languages, lang)
	switch {
	case there && !had:
		f.Languages = slices.Insert(f.Languages, i, lang)
	case !there && had:
		f.Languages = slices.Delete(f.Languages, i, i+1)
	}
}

// SetMenuButton notes the type of the menu button; "default" is Telegram's own.
func (f *Face) SetMenuButton(kind string) {
	if kind == "default" {
		kind = ""
	}
	f.MenuButton = kind
}

// Face is what the bot has of its holders' now.
func (h *Holder) Face(ctx context.Context) (Face, error) {
	f, _, err := settings.Get[Face](ctx, h.d.Settings, faceKey)
	return f, err
}

// ChangeFace waits until no other call changes the face of the bot at Telegram, and has the others wait
// until done. The error is the cause ctx ended with: a holder whose calls ended (Moved) changes nothing
// after what is taken off.
func (h *Holder) ChangeFace(ctx context.Context) (done func(), err error) {
	select {
	case h.changing <- struct{}{}:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	if ctx.Err() != nil {
		<-h.changing
		return nil, context.Cause(ctx)
	}
	return func() { <-h.changing }, nil
}

// NoteFace keeps a change of the face.
func (h *Holder) NoteFace(ctx context.Context, change func(*Face)) error {
	h.facing.Lock()
	defer h.facing.Unlock()
	was, err := h.Face(ctx)
	if err != nil {
		return err
	}
	now := Face{Languages: slices.Clone(was.Languages), MenuButton: was.MenuButton}
	change(&now)
	if now.MenuButton == was.MenuButton && slices.Equal(now.Languages, was.Languages) {
		return nil
	}
	return settings.Set(ctx, h.d.Settings, faceKey, now)
}
