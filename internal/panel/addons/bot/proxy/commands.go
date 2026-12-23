package proxy

import (
	"slices"

	"mikan/internal/panel/addons/bot/holder"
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

// faceOf is what a call changes of the bot's face once Telegram takes it, nil for nothing. It is asked
// before withCore, of the holder's own words.
func faceOf(call *Call) func(*holder.Face) {
	switch call.Method {
	case methodSetCommands, methodDeleteCommands:
		lang, _ := scalar(call.Params["language_code"])
		own, _ := call.Params[fieldCommands].([]any)
		return func(f *holder.Face) { f.SetCommands(lang, len(own) > 0) }
	case methodSetMenuButton:
		button, _ := call.Params["menu_button"].(map[string]any)
		kind, _ := button["type"].(string)
		return func(f *holder.Face) { f.SetMenuButton(kind) }
	}
	return nil
}
