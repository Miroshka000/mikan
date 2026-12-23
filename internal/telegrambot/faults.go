package telegrambot

import (
	"fmt"
	"regexp"
	"strings"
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
	inMarkup := strings.Contains(hint, "reply_markup")
	for name := range t.used {
		if inButton(name) == inMarkup {
			b.fault(name)
		}
	}
	t.bare, t.used = true, map[string]bool{}
	return nil
}

// fault shows on the addon's card, once, that the panel refuses the admin's words name.
func (b *Bot) fault(name string) {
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

// mended takes off the card the words of t that went through after all: the admin mended them.
func (b *Bot) mended(t *Turn) {
	for name := range t.used {
		b.mu.Lock()
		was := b.faulty[name]
		delete(b.faulty, name)
		b.mu.Unlock()
		if was {
			b.d.Status.Recovered(faultCode(name))
		}
	}
}
