package holder

import (
	"context"
	"slices"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
)

// faceKey is the setting with the Face.
const faceKey = "addons.bot_face"

// MaxLanguages bounds the languages a holder gives commands for, the list of every other one among them: each
// is a call to Telegram as they are taken off.
const MaxLanguages = 30

// Face is what holders put on the bot itself, where every subscriber sees it: Telegram keeps it when the
// bot goes to another holder, and the panel takes it off (part 7.9).
type Face struct {
	// Of is the installation Languages and MenuButton are of, "" while nobody put anything.
	Of string `json:"of,omitempty"`
	// Languages are those the holder gave commands for, "" for the list of every other language.
	Languages []string `json:"languages,omitempty"`
	// MenuButton is the type of the button beside the input field, "" for Telegram's own.
	MenuButton string `json:"menu_button,omitempty"`
	// Left are the languages, and LeftButton the button, that holders before put there and Telegram has
	// not taken off yet (takeOff). What the holder of now puts in their place is its own.
	Left       []string `json:"left,omitempty"`
	LeftButton bool     `json:"left_button,omitempty"`
}

// HeldBy has what is put on the bot from now on be of the installation iid: what is of another is left.
func (f *Face) HeldBy(iid string) {
	if f.Of != "" && f.Of != iid {
		f.leave()
	}
	f.Of = iid
}

// leave has all the holder put there come off.
func (f *Face) leave() {
	for _, lang := range f.Languages {
		f.Left = noted(f.Left, lang, true)
	}
	f.LeftButton = f.LeftButton || f.MenuButton != ""
	f.Of, f.Languages, f.MenuButton = "", nil, ""
}

// SetCommands notes that the bot has commands of its holder's for lang now, or none.
func (f *Face) SetCommands(lang string, there bool) {
	f.Languages, f.Left = noted(f.Languages, lang, there), noted(f.Left, lang, false)
}

// SetMenuButton notes the type of the menu button; "default" is Telegram's own.
func (f *Face) SetMenuButton(kind string) {
	if kind == "default" {
		kind = ""
	}
	f.MenuButton, f.LeftButton = kind, false
}

// noted is sorted, a list of languages, with lang or without it.
func noted(sorted []string, lang string, there bool) []string {
	i, had := slices.BinarySearch(sorted, lang)
	switch {
	case there && !had:
		return slices.Insert(sorted, i, lang)
	case !there && had:
		return slices.Delete(sorted, i, i+1)
	}
	return sorted
}

// Copy is f, which a change of f does not touch.
func (f Face) Copy() Face {
	f.Languages, f.Left = slices.Clone(f.Languages), slices.Clone(f.Left)
	return f
}

func (f Face) equal(g Face) bool {
	return f.Of == g.Of && f.MenuButton == g.MenuButton && f.LeftButton == g.LeftButton &&
		slices.Equal(f.Languages, g.Languages) && slices.Equal(f.Left, g.Left)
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

// NoteFace keeps a change of the face, by the panel's connections: Moved waits for the note of a holder's
// call, and that one must not wait for what other addons ask of the database.
func (h *Holder) NoteFace(ctx context.Context, change func(*Face)) error {
	ctx = store.ForPanel(ctx)
	h.facing.Lock()
	defer h.facing.Unlock()
	was, err := h.Face(ctx)
	if err != nil {
		return err
	}
	now := was.Copy()
	change(&now)
	if now.equal(was) {
		return nil
	}
	return settings.Set(ctx, h.d.Settings, faceKey, now)
}
