package proxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/tgtext"
)

// Refusal is the answer to a call that does not go to Telegram, in the shape of the Bot API
// (bot_methods.yaml, error_format): a framework reads it as Telegram's own.
type Refusal struct {
	Status int
	// Code is the panel's, the first word of the description. "" is a refusal in Telegram's words, by
	// which frameworks know it, and Hint has them all.
	Code addonauth.Code
	// Hint is what is wrong and where. The addon reads it: there is nothing in it but what the addon
	// sent.
	Hint string
	// RetryAfter is in seconds, of a 429.
	RetryAfter int
}

// Refuse is the refusal of code, one of errors.yaml, with its status.
func Refuse(code addonauth.Code, hint string) *Refusal {
	return &Refusal{Status: v3auth.NewProblem(code, spec.LangEn).Status, Code: code, Hint: hint}
}

// refusalOf is p as a refusal, with wait for how long it holds; 0: for good.
func refusalOf(p *v3auth.Problem, wait time.Duration) *Refusal {
	return &Refusal{Status: p.Status, Code: addonauth.Code(p.Detail), Hint: p.FilledHint(), RetryAfter: seconds(wait)}
}

// Error is the description of the answer.
func (r *Refusal) Error() string {
	if r.Code == "" {
		return r.Hint
	}
	return string(r.Code) + ": " + r.Hint
}

// Write answers with the refusal.
func (r *Refusal) Write(w http.ResponseWriter) {
	type parameters struct {
		RetryAfter int `json:"retry_after"`
	}
	answer := struct {
		OK          bool        `json:"ok"`
		ErrorCode   int         `json:"error_code"`
		Description string      `json:"description"`
		Parameters  *parameters `json:"parameters,omitempty"`
	}{ErrorCode: r.Status, Description: r.Error()}
	if r.RetryAfter > 0 {
		answer.Parameters = &parameters{RetryAfter: r.RetryAfter}
	}
	w.Header().Set("Content-Type", contentJSON)
	if r.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(r.RetryAfter))
	}
	w.WriteHeader(r.Status)
	_ = json.NewEncoder(w).Encode(answer)
}

// The refusals in Telegram's own words.

func notFound() *Refusal { return &Refusal{Status: http.StatusNotFound, Hint: "Not Found"} }

// conflict ends a getUpdates another one came after.
func conflict() *Refusal {
	return &Refusal{Status: http.StatusConflict,
		Hint: "Conflict: terminated by other getUpdates request; make sure that only one bot instance is running"}
}

// tooMany is a chat, or the bot, that Telegram asked to leave alone for so long.
func tooMany(wait time.Duration) *Refusal {
	after := max(1, seconds(wait))
	return &Refusal{Status: http.StatusTooManyRequests, Hint: fmt.Sprintf("Too Many Requests: retry after %d", after), RetryAfter: after}
}

// botOff is a call while the admin has the bot off, or as the panel stops.
func botOff() *Refusal {
	return &Refusal{Status: http.StatusBadGateway, Hint: "Bad Gateway: the bot is not running"}
}

// noAnswer is a call Telegram did not answer, or not in its own shape: it may have done it.
func noAnswer() *Refusal {
	return &Refusal{Status: http.StatusBadGateway, Hint: "Bad Gateway: Telegram did not answer"}
}

// seconds is wait in whole seconds, rounded up.
func seconds(wait time.Duration) int { return int((wait + time.Second - 1) / time.Second) }

// tooLarge is a body over its limit, as Telegram has it.
func tooLarge() *Refusal {
	return &Refusal{Status: http.StatusRequestEntityTooLarge, Hint: "Request Entity Too Large"}
}

func badRequest(format string, args ...any) *Refusal {
	return &Refusal{Status: http.StatusBadRequest, Hint: "Bad Request: " + fmt.Sprintf(format, args...)}
}

// wrongType is a value of another type than its parameter has.
func wrongType(path, want string) *Refusal { return badRequest("%s must be %s", path, want) }

// refusal is err about the parameter at path, "" for the whole call, as an answer. A failure of the
// panel's own stays as it is.
func refusal(path string, err error) error {
	at := ""
	if path != "" {
		at = path + ": "
	}
	var (
		value  *values.Refusal
		denied *links.Denied
		text   *tgtext.Error
	)
	switch {
	case errors.As(err, &value):
		if value.Placeholder != "" {
			at += value.Placeholder + ": "
		}
		return Refuse(value.Code, at+value.Why)
	case errors.As(err, &denied) && denied.Host == "":
		return Refuse(addonauth.CodeLinkHostDenied, at+"this is no address a message may have")
	case errors.As(err, &denied):
		return Refuse(addonauth.CodeLinkHostDenied, at+shown(denied.Host)+" is not on the list of the links this message may have")
	case errors.Is(err, tgtext.ErrTooLong):
		return Refuse(addonauth.CodeMessageTooLong, at+"the text is longer than Telegram takes")
	case errors.As(err, &text):
		return &Refusal{Status: http.StatusBadRequest, Hint: text.Description}
	}
	return err
}

// maxShown bounds a word of the addon's that a refusal quotes, in characters.
const maxShown = 64

// shown is a word of the addon's as a refusal has it: a plain name as it is, anything else quoted.
func shown(word string) string {
	if r := []rune(word); len(r) > maxShown {
		word = string(r[:maxShown]) + "…"
	}
	plain := func(r rune) bool {
		return r == '_' || r == '.' || r == '-' || '0' <= r && r <= '9' || 'a' <= r|0x20 && r|0x20 <= 'z'
	}
	if word != "" && strings.IndexFunc(word, func(r rune) bool { return !plain(r) }) < 0 {
		return word
	}
	return strconv.Quote(word)
}
