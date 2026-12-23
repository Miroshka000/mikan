package telegrambot

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/idna"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"

	"mikan/internal/tgtext"
)

// notOfCode is what a code of the addon's card has no place for.
var notOfCode = regexp.MustCompile(`[^a-z0-9_.]`)

// faultCode is the trouble of the admin's words name on the addon's card.
func faultCode(name string) string {
	return "bot_text." + notOfCode.ReplaceAllString(strings.ToLower(name), "_")
}

// withoutWords makes t bare after the panel refused its screen, and tells the admin which of the
// words are at fault; hint is where the panel found it. It gives refusal back when the screen has
// none of the admin's: it would be refused again.
func (b *Bot) withoutWords(t *Turn, hint string, refusal error) error {
	if t.bare || len(t.used) == 0 {
		return refusal
	}
	for _, name := range t.atFault(hint) {
		b.fault(name)
	}
	t.bare, t.used = true, map[string]string{}
	return nil
}

// atFault are the admin's words of the screen the panel refused: those with the host it names, or all it
// may mean when it names none of theirs.
func (t *Turn) atFault(hint string) []string {
	inMarkup, host := strings.Contains(hint, "reply_markup"), deniedHost(hint)
	var all, named []string
	for _, name := range slices.Sorted(maps.Keys(t.used)) {
		if inButton(name) != inMarkup {
			continue
		}
		all = append(all, name)
		if host != "" && mentions(t.used[name], host) {
			named = append(named, name)
		}
	}
	if len(named) > 0 {
		return named
	}
	return all
}

// deniedHost is the host in the panel's words "text: evil.dev is not on the list…", or the scheme of an app,
// "tg://", which comes in quotes; "" when they name none.
func deniedHost(hint string) string {
	word, _, _ := strings.Cut(strings.TrimSpace(hint[strings.LastIndex(hint, ": ")+1:]), " ")
	if plain, err := strconv.Unquote(word); err == nil {
		word = plain
	}
	word = strings.TrimSuffix(word, "…") // of a long one the panel shows the beginning
	if !strings.Contains(word, ".") && !strings.Contains(word, "://") {
		return ""
	}
	return word
}

// mentions tells whether the admin's words have host in them, which the panel names in ASCII.
func mentions(words, host string) bool {
	seen := strings.ToLower(strings.Map(func(r rune) rune {
		if tgtext.Unseen(r) {
			return -1
		}
		return r
	}, words))
	if strings.Contains(seen, host) {
		return true
	}
	letters, err := idna.ToUnicode(host)
	return err == nil && strings.Contains(seen, letters)
}

// fault shows on the addon's card, once, that the panel refuses the admin's words name.
func (b *Bot) fault(name string) {
	b.telling.Lock()
	defer b.telling.Unlock()
	b.mu.Lock()
	known := b.faulty[name]
	b.faulty[name] = true
	b.mu.Unlock()
	if known {
		return
	}
	kind, id, _ := strings.Cut(name, ".")
	title := titles[kind]
	if id != "" {
		id = " (" + id + ")"
	}
	b.d.Status.Degraded(faultCode(name), map[string]string{
		"ru": fmt.Sprintf("«%s»%s: панель не пропускает этот текст, скорее всего из-за ссылки. Подписчики видят сообщение без него.", title[0], id),
		"en": fmt.Sprintf("“%s”%s: the panel refuses this text, most likely for a link in it. The subscribers get the message without it.", title[1], id),
	})
}

// mended takes off the card the words over says there is no more to complain of: they went through after
// all, or the admin has none such now.
func (b *Bot) mended(over func(name string) bool) {
	b.telling.Lock()
	defer b.telling.Unlock()
	b.mu.Lock()
	var names []string
	for name := range b.faulty {
		if over(name) {
			names = append(names, name)
			delete(b.faulty, name)
		}
	}
	b.mu.Unlock()
	for _, name := range names {
		b.d.Status.Recovered(faultCode(name))
	}
}

// hasNo: the words name are of the setup, and it has none such any more: the text is the built-in one, the
// page or the link is off or gone from the menu.
func (c *BotConfig) hasNo(name string) bool {
	kind, id, _ := strings.Cut(name, ".")
	switch kind {
	case wordsPage:
		return !slices.ContainsFunc(c.Menu, func(mb MenuButton) bool { return mb.On && mb.Action == "page" && mb.ID == id && mb.Page != "" })
	case wordsButton:
		return !slices.ContainsFunc(c.Menu, func(mb MenuButton) bool { return mb.On && mb.Action == "url" && mb.ID == id })
	case WordsDescription, WordsDetails, WordsReason:
		return false // the setup does not have them
	}
	return c.own(TextName(name)) == ""
}

// noDescription tells of the words name whether they are the description of a tariff that offers have
// without one, or do not have. Every account is offered all the tariffs on sale or none: none tell nothing.
func noDescription(offers []api.Offer) func(name string) bool {
	described, sold := map[string]bool{}, false
	for _, o := range offers {
		if o.TariffID == nil || o.Kind != offerNew && o.Kind != offerRenew {
			continue
		}
		sold = true
		if o.Description != nil && *o.Description != "" {
			described[WordsDescription+"."+strconv.FormatInt(*o.TariffID, 10)] = true
		}
	}
	return func(name string) bool {
		return sold && strings.HasPrefix(name, WordsDescription+".") && !described[name]
	}
}
