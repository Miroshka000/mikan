package proxy

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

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
	// puts is nil for a call that takes off; false: the bot has as much as it may.
	puts func(*holder.Face) bool
	// takes is nil for a call that puts there.
	takes func(*holder.Face)
}

// faceOf is what a call changes of the bot's face, nil for nothing. It is asked before withCore, of the
// holder's own words.
func faceOf(call *Call) *faceChange {
	switch call.Method {
	case methodSetCommands, methodDeleteCommands:
		lang, _ := scalar(call.Params["language_code"])
		own, _ := call.Params[fieldCommands].([]any)
		if len(own) == 0 {
			return &faceChange{takes: func(f *holder.Face) { f.SetCommands(lang, false) }}
		}
		return &faceChange{puts: func(f *holder.Face) bool {
			if len(f.Languages) >= holder.MaxLanguages && !slices.Contains(f.Languages, lang) {
				return false
			}
			f.SetCommands(lang, true)
			return true
		}}
	case methodSetMenuButton:
		button, _ := call.Params["menu_button"].(map[string]any)
		kind, _ := button["type"].(string)
		if kind == "" || kind == "default" {
			return &faceChange{takes: func(f *holder.Face) { f.SetMenuButton("") }}
		}
		return &faceChange{puts: func(f *holder.Face) bool { f.SetMenuButton(kind); return true }}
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
	var was holder.Face // before the call: nothing else changes it until done
	if change.puts != nil {
		fits := false
		if err := h.working(ctx, iid, func() error {
			return h.d.Holder.NoteFace(ctx, func(f *holder.Face) {
				f.HeldBy(iid)
				was = f.Copy()
				fits = change.puts(f)
			})
		}); err != nil {
			return reply{}, fmt.Errorf("proxy: note the bot's face: %w", err)
		}
		if !fits {
			return reply{}, Refuse(addonauth.CodeBotMethodDenied,
				fmt.Sprintf("%s: the bot has commands for %d languages already, delete those of one first", out.Method, holder.MaxLanguages))
		}
	}
	lasting, cancel := outlasting(ctx, faceGrace)
	defer cancel()
	got, err := forward(lasting, client, out)
	var note func(*holder.Face)
	switch {
	case notDone(got, err) && change.puts != nil:
		note = func(f *holder.Face) { *f = was }
	case err == nil && got.status == http.StatusOK && change.takes != nil:
		note = func(f *holder.Face) { f.HeldBy(iid); change.takes(f) }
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
