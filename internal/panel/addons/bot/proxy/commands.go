package proxy

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/tgapi"
)

const (
	methodSetCommands    = "setMyCommands"
	methodDeleteCommands = "deleteMyCommands"
	methodSetMenuButton  = "setChatMenuButton"
	fieldCommands        = "commands"
)

// coreCommands are the commands the panel answers itself, as setMyCommands takes them: none in phase 1.
var coreCommands []any

// withCore puts the panel's own commands into a call that sets the list of the bot's: the holder's stay
// beside them, and of two of one name the panel's stays. A call that deletes the list leaves the panel's.
func (h *Handler) withCore(call *Call) {
	if len(h.core) == 0 {
		return
	}
	switch call.Method {
	case methodSetCommands:
		own, _ := call.Params[fieldCommands].([]any)
		call.Params[fieldCommands] = merged(h.core, own)
	case methodDeleteCommands:
		call.Method, call.Params[fieldCommands] = methodSetCommands, h.core
	}
}

func merged(core, own []any) []any {
	out := slices.Clone(core)
	for _, c := range own {
		if !slices.ContainsFunc(core, func(k any) bool { return commandName(k) == commandName(c) }) {
			out = append(out, c)
		}
	}
	return out
}

// commandName is the name of a command without the slash Telegram takes too.
func commandName(command any) string {
	fields, _ := command.(map[string]any)
	name, _ := fields["command"].(string)
	if len(name) > 0 && name[0] == '/' {
		return name[1:]
	}
	return name
}

// faceChange is what a call changes of the bot's face, as the panel notes it. What it puts there is
// noted before the call goes: an addon that breaks it off would leave to the next holder what nobody
// knows of. What it takes off is noted once Telegram has done it.
type faceChange struct {
	before func(*holder.Face) // nil for a call that takes off
	undo   func(*holder.Face) // of before, when the call was not done
	after  func(*holder.Face) // nil for a call that puts there
}

// faceOf is what a call changes of the bot's face, nil for nothing. It is asked before withCore, of the
// holder's own words.
func faceOf(call *Call) *faceChange {
	switch call.Method {
	case methodSetCommands, methodDeleteCommands:
		lang, _ := scalar(call.Params["language_code"])
		own, _ := call.Params[fieldCommands].([]any)
		if len(own) == 0 {
			return &faceChange{after: func(f *holder.Face) { f.SetCommands(lang, false) }}
		}
		var had bool
		return &faceChange{
			before: func(f *holder.Face) { had = slices.Contains(f.Languages, lang); f.SetCommands(lang, true) },
			undo:   func(f *holder.Face) { f.SetCommands(lang, had) },
		}
	case methodSetMenuButton:
		button, _ := call.Params["menu_button"].(map[string]any)
		kind, _ := button["type"].(string)
		if kind == "" || kind == "default" {
			return &faceChange{after: func(f *holder.Face) { f.SetMenuButton("") }}
		}
		var was string
		return &faceChange{
			before: func(f *holder.Face) { was = f.MenuButton; f.SetMenuButton(kind) },
			undo:   func(f *holder.Face) { f.SetMenuButton(was) },
		}
	}
	return nil
}

// faceGrace is how long a call that changes the bot's face goes on once the addon left it or lost the
// bot: the panel hears what came of it, and the holder after this one waits no longer (holder.ChangeFace).
const faceGrace = 2 * time.Second

// refaced makes a call that changes the bot's face. Such calls go one at a time, so what is noted is in
// the order Telegram has it.
func (h *Handler) refaced(ctx context.Context, client *tgapi.Client, iid string, change *faceChange, out *Outgoing) (reply, error) {
	done, err := h.d.Holder.ChangeFace(ctx)
	if err != nil {
		return reply{}, err
	}
	defer done()
	if change.before != nil {
		if err := h.working(ctx, iid, func() error { return h.d.Holder.NoteFace(ctx, change.before) }); err != nil {
			return reply{}, fmt.Errorf("proxy: note the bot's face: %w", err)
		}
	}
	lasting, cancel := outlasting(ctx, faceGrace)
	defer cancel()
	got, err := forward(lasting, client, out)
	var note func(*holder.Face)
	switch {
	case notDone(got, err):
		note = change.undo
	case err == nil && got.status == http.StatusOK:
		note = change.after
	}
	if note == nil {
		return got, err
	}
	noting, noted := h.noting(ctx, iid)
	defer noted()
	if err := h.d.Holder.NoteFace(noting, note); err != nil {
		h.d.Log.Warn("addons v3: what the bot's holder changed of the bot's face is not noted", "method", out.Method, "err", err)
	}
	return got, err
}

// outlasting is ctx that goes on for grace once ctx ends.
func outlasting(ctx context.Context, grace time.Duration) (context.Context, context.CancelFunc) {
	lasting, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-time.After(grace):
			cancel()
		case <-lasting.Done():
		}
	})
	return lasting, func() { stop(); cancel() }
}
