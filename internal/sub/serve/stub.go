package serve

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"unicode/utf8"

	"mikan/internal/sub/apps"
	"mikan/internal/sub/mihomo"
	"mikan/internal/sub/model"
	"mikan/internal/sub/singbox"
	"mikan/internal/sub/xray"
	"mikan/internal/textutil"
)

// unsupportedError is why a request gets a stub that says its app is not supported.
type unsupportedError struct{ text string }

func (e *unsupportedError) Error() string { return "unsupported: " + e.text }

// StubText is the words of the entries an app that is turned away gets in place of the
// servers, an entry a line (StubLines): the admin's own, else the built-in ones, which send
// the visitor to the apps the admin has not blocked. The admin panel's tester shows it too.
func StubText(lang string, d apps.Decision) string {
	return strings.Join(StubLines(stubWords(lang, d)), "\n")
}

// stubWords is StubText before it is cut into entries.
func stubWords(lang string, d apps.Decision) string {
	if t := strings.TrimSpace(d.Action.Text); t != "" {
		return t
	}
	en := textutil.Lang(lang).En()
	switch {
	case len(d.Install) == 0 && en:
		return "⛔ This app is not supported — open the subscription link in a browser"
	case len(d.Install) == 0:
		return "⛔ Это приложение не поддерживается — откройте ссылку подписки в браузере"
	case en:
		return "⛔ This app is not supported — install " + listed(d.Install, "or")
	}
	return "⛔ Это приложение не поддерживается — установите " + listed(d.Install, "или")
}

// listed is "A", "A or B" and "A, B or C".
func listed(names []string, or string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " " + or + " " + names[len(names)-1]
}

// StubFormat is the format a stub in place of an answer in format f goes out in: the stub of
// an xray JSON answer is a link all the same, the app reads either, and one placeholder
// server needs no routing. The admin panel's tester shows it too.
func StubFormat(f string) string {
	if f == FormatXray {
		return FormatURI
	}
	return f
}

// stub answers a device that gets no keys or a profile with nothing in it: placeholder
// servers named after the reason, an entry a line of its words (StubLines), so the app shows
// them where the servers would be, and the headers Happ-like apps read. The request log gets
// the format the stub goes out in.
func (h *Handler) stub(w http.ResponseWriter, cfg Config, ex *exchange, reason error) {
	ex.trace.stubbed(reason)
	ex.format = StubFormat(ex.format)
	format := ex.format
	en := textutil.Lang(cfg.Lang).En()
	name := "⛔ Все места для устройств заняты — откройте ссылку подписки в браузере"
	if en {
		name = "⛔ All device places are taken — open the subscription link in a browser"
	}
	var ue *UnboundError
	var ie *inactiveError
	var un *unsupportedError
	switch {
	case errors.As(reason, &un):
		name = un.text
	case errors.Is(reason, model.ErrNoProxies):
		// Nothing this app can use, or every server of the subscription is switched off: a
		// profile with an empty group would be refused by the app as a whole.
		name = "⛔ Для этого приложения нет подходящих серверов — откройте ссылку подписки в браузере"
		if en {
			name = "⛔ There are no servers this app can use — open the subscription link in a browser"
		}
	case errors.As(reason, &ie):
		name = ie.text
	case errors.Is(reason, ErrDeviceBanned):
		name = "⛔ Устройство заблокировано"
		if en {
			name = "⛔ This device is blocked"
		}
	case errors.As(reason, &ue):
		// The subscriber unbound it a moment ago: its app, still open, asks again.
		hours := max(1, int(math.Ceil(ue.Until.Sub(h.now()).Hours())))
		name = fmt.Sprintf("⏸ Устройство отвязано — подключится снова через %d ч", hours)
		if en {
			name = fmt.Sprintf("⏸ This device was unbound — it can connect again in %d h", hours)
		}
		if ue.Forever {
			name = "⏸ Устройство отвязано — подключить его снова может только администратор"
			if en {
				name = "⏸ This device was unbound — only the administrator can let it connect again"
			}
		}
	case errors.Is(reason, ErrNoHWID):
		name = "⛔ Приложение не сообщает ID устройства — откройте ссылку подписки в браузере"
		if en {
			name = "⛔ The app does not send a device ID — open the subscription link in a browser"
		}
		if names := cfg.Responses.HWIDApps(); len(names) > 0 {
			name = "⛔ Приложение не сообщает ID устройства — поставьте " + listed(names, "или")
			if en {
				name = "⛔ The app does not send a device ID — install " + listed(names, "or")
			}
		}
	}
	hd := w.Header()
	stubHeaders(hd, reason)
	contentType(hd, format)
	main := cfg.Groups.WithDefaults(cfg.Lang).Main
	names := stubNames(StubLines(name), main)
	switch format {
	case FormatClash:
		_, _ = w.Write(mihomo.Stub(names, main))
	case FormatSingBox:
		_, _ = w.Write(singbox.Stub(names, main))
	default:
		_, _ = w.Write(xray.Encode(xray.Stub(names...)))
	}
}

// A stub's words go out as entries the app lists where the servers would be. The apps show
// an entry's name on one line and cut it about StubLineMax letters in on a phone, so a
// longer line goes on in the next entry; the admin's own line breaks start one too.
const (
	StubLineMax    = 40
	StubEntriesMax = 10
)

// StubLines are the entries a stub's text makes, in order: one for each of its lines, blank
// ones left out, and more for a line longer than StubLineMax (wrapStub); at most
// StubEntriesMax of them, the rest is cut. Spaces and tabs in a row read as one space.
func StubLines(text string) []string {
	var out []string
	for line := range strings.SplitSeq(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n") {
		words := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' })
		if len(words) == 0 {
			continue
		}
		out = append(out, wrapStub(words)...)
		if len(out) >= StubEntriesMax {
			return out[:StubEntriesMax]
		}
	}
	return out
}

// wrapStub breaks a line of words into entries of at most StubLineMax letters. It breaks
// after a dash or the end of a sentence first, so each part keeps its sense ("⛔ The
// subscription has ended —", "renew it in the bot"), and packs the parts that fit together
// into one entry; a part still too long is wrapped at spaces into entries about as long as
// each other, so that no word is left alone on the last one. A dash never starts an entry: it
// stays with the word before it.
func wrapStub(words []string) []string {
	words = glueDashes(words)
	if runes(strings.Join(words, " ")) <= StubLineMax {
		return []string{strings.Join(words, " ")}
	}
	var out []string
	cur := ""
	for _, clause := range clauses(words) {
		text := strings.Join(clause, " ")
		switch {
		case cur == "":
		case runes(cur)+1+runes(text) <= StubLineMax:
			cur += " " + text
			continue
		default:
			out = append(out, cur)
		}
		if runes(text) <= StubLineMax {
			cur = text
			continue
		}
		lines := evenLines(clause)
		out = append(out, lines[:len(lines)-1]...)
		cur = lines[len(lines)-1]
	}
	return append(out, cur)
}

// glueDashes joins a word that is only a dash to the word before it.
func glueDashes(words []string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		if len(out) > 0 && (w == "—" || w == "–" || w == "-") {
			out[len(out)-1] += " " + w
			continue
		}
		out = append(out, w)
	}
	return out
}

// clauses cuts words after each one that ends a part of a sentence: a dash, or the stop of
// a sentence.
func clauses(words []string) [][]string {
	var out [][]string
	start := 0
	for i, w := range words {
		if i == len(words)-1 || strings.HasSuffix(w, "—") || strings.HasSuffix(w, "–") || strings.HasSuffix(w, " -") ||
			strings.ContainsAny(w[len(w)-1:], ".!?;:") || strings.HasSuffix(w, "…") {
			out = append(out, words[start:i+1])
			start = i + 1
		}
	}
	return out
}

// evenLines wraps words at spaces into the fewest entries of at most StubLineMax letters
// there can be, as even as they come: the narrowest width that needs no more of them. A
// word longer than an entry is cut into pieces of one.
func evenLines(words []string) []string {
	var pieces []string
	total := -1
	for _, w := range words {
		for runes(w) > StubLineMax {
			r := []rune(w)
			pieces = append(pieces, string(r[:StubLineMax]))
			w = string(r[StubLineMax:])
		}
		pieces = append(pieces, w)
		total += runes(w) + 1
	}
	fewest := len(greedyLines(pieces, StubLineMax))
	for width := (total + fewest - 1) / fewest; width < StubLineMax; width++ {
		if lines := greedyLines(pieces, width); len(lines) <= fewest {
			return lines
		}
	}
	return greedyLines(pieces, StubLineMax)
}

// greedyLines fills each line with as many words as fit in width letters; a word wider
// than width has a line of its own.
func greedyLines(words []string, width int) []string {
	var out []string
	cur := ""
	for _, w := range words {
		switch {
		case cur == "":
			cur = w
		case runes(cur)+1+runes(w) <= width:
			cur += " " + w
		default:
			out = append(out, cur)
			cur = w
		}
	}
	return append(out, cur)
}

func runes(s string) int { return utf8.RuneCountInString(s) }

// stubNames are a stub's entries as proxies' names: Clash and sing-box refuse two proxies of
// one name, or a proxy named as a group, so a line that is the main group's name or one
// before it gets a zero-width space for each time it was taken, and reads as written.
func stubNames(lines []string, main string) []string {
	used := map[string]bool{main: true}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		for used[l] {
			l += "\u200b"
		}
		used[l] = true
		out = append(out, l)
	}
	return out
}

// A subscription that cannot connect (its term over, its traffic used up, turned off) gets
// "servers" in place of the list when the admin turns it on (Config.InactiveServer): their
// names tell the subscriber what happened and what to do, so the app does not just fail on
// every server. The admin's own text (Config.InactiveText) takes the variables of the title,
// and its lines are entries of their own (StubLines).
// One whose main traffic ran out keeps the servers of its groups apart from it that still
// connect, and gets the notice only once it has none (profileFetch.inbounds).

// inactiveError is a subscription that cannot connect, with what its notice says.
type inactiveError struct{ text string }

func (e *inactiveError) Error() string { return "inactive: " + e.text }

// inactiveNotice is the notice for a subscription in state, or nil when it can connect or
// the notice is off.
func inactiveNotice(cfg Config, state State, vars map[string]string) error {
	if !cfg.InactiveServer || state.CanConnect() {
		return nil
	}
	if cfg.InactiveText != "" {
		if s := textutil.Fill(cfg.InactiveText, vars, nil); strings.TrimSpace(s) != "" {
			return &inactiveError{text: s}
		}
	}
	return &inactiveError{text: inactiveDefault(state, textutil.Lang(cfg.Lang).En())}
}

func inactiveDefault(state State, en bool) string {
	switch {
	case state == StateLimited && en:
		return "⛔ The traffic is used up — buy more or renew in the bot"
	case state == StateLimited:
		return "⛔ Трафик закончился — докупите или продлите подписку в боте"
	case state == StateDisabled && en:
		return "⛔ The subscription is turned off — write to support"
	case state == StateDisabled:
		return "⛔ Подписка отключена — напишите в поддержку"
	case en:
		return "⛔ The subscription has ended — renew it in the bot"
	}
	return "⛔ Подписка закончилась — продлите её в боте"
}
