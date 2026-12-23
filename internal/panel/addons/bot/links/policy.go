package links

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/net/idna"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/settings"
	"mikan/internal/tgtext"
)

// Use is what a message has an address for.
type Use string

const (
	// UseLink is one a person follows or copies: a link of the text, an address typed in it, in
	// code too, in the copy_text of a button, and the url of a button.
	UseLink Use = "link"
	// UseMedia is a file Telegram fetches by its address, UsePreview a page it fetches for the
	// preview.
	UseMedia   Use = "media"
	UsePreview Use = "preview"
	// UseCallback is the address an answer to a press opens: Telegram takes the bot's alone.
	UseCallback Use = "callback"
)

// maxAddress bounds an address, in bytes: a longer one is refused unread.
const maxAddress = 4096

// maxShownHost bounds what a refusal says of the address.
const maxShownHost = 253

// Chat is where a message goes. ID of a contact's private chat is his account's.
type Chat struct {
	Kind rules.Chat
	ID   int64
}

// recipient is the account of a private chat, 0 for a chat of many.
func (c Chat) recipient() int64 {
	if c.Kind == rules.Contacts && c.ID > 0 {
		return c.ID
	}
	return 0
}

// Denied: the policy does not let the address in (link_host_denied).
type Denied struct {
	// Host is the host of the address, or its scheme with "://" for one of an app; "" when it has
	// neither, or is too long to be read. The rest of an address may have a secret in it and is not told.
	Host string
}

func (e *Denied) Error() string { return fmt.Sprintf("links: %q is not allowed", e.Host) }

func denied(raw string) error { return &Denied{Host: HostOf(raw)} }

// HostOf is what a refusal tells of the address raw (Denied.Host): nothing of one too long to look through.
func HostOf(raw string) string {
	if len(raw) > maxAddress {
		return ""
	}
	host := ""
	if a, ok := parse(raw); ok {
		host = a.host
	} else if key, ok := keyOf(raw); ok {
		host = hostOf(key)
	} else if scheme, _, found := strings.Cut(raw, "://"); found {
		host = scheme + "://"
	}
	return strings.ToValidUTF8(host[:min(len(host), maxShownHost)], "")
}

// Policy says which addresses a message to one chat may have. It is made for one message
// (Policies.For), and one goroutine asks it.
type Policy struct {
	// panel are where the panel and the subscriptions are served, by a name of DNS each; closed
	// are the panel's names no message leads to.
	panel  []settings.Endpoint
	closed []string
	hosts  []string // approved by the admin
	names  names
	to     int64 // Chat.recipient

	// exact are the addresses matched as a whole, by keyOf, each as it is sent. The sources that
	// are left add theirs in turn, once an address is found in none before.
	exact map[string]string
	more  []func(ctx context.Context) ([]string, error)

	// outer is the last Link.Outer looked for among those, and outerErr why it is not there: a text
	// may have thousands of links in one address.
	outer    string
	outerErr error
}

// Check gives the address to send in place of raw, *Denied when raw may not be sent for use, and
// any other error when that could not be found out. raw is an address as a message has it, a Link
// of tgtext among them; an @name is given back as it is. Of an address without a scheme a text
// keeps its own writing, which Telegram makes the link of: only a refusal matters there, and
// tgtext.Defuse is what follows it.
func (p *Policy) Check(ctx context.Context, raw string, use Use) (string, error) {
	if raw == "" || len(raw) > maxAddress {
		return "", denied(raw)
	}
	a, web := parse(raw)
	if use == UseCallback {
		if web && p.names.isBot(a) {
			return telegramAddress(a), nil
		}
		return "", denied(raw)
	}
	if web {
		clean, verdict := p.byRule(a, use)
		switch verdict {
		case allowed:
			return clean, nil
		case refused:
			return "", denied(raw)
		}
	}
	if use == UseLink {
		if mention.MatchString(raw) && p.names.knows(raw[1:]) {
			return raw, nil
		}
		if id := accountID(raw); id != 0 && id == p.to {
			return raw, nil
		}
	}
	return p.whole(ctx, raw, use)
}

// CheckLink is Check of a link a text has, for UseLink. What is a part of an address matched as a whole
// goes with it: the admin wrote the @name of a video channel in it too. By itself that name is
// nobody's he knows, and Links of his text do not let it in (linksIn).
func (p *Policy) CheckLink(ctx context.Context, l tgtext.Link) (string, error) {
	sent, err := p.Check(ctx, l.URL, UseLink)
	var refusal *Denied
	if l.Outer == "" || !errors.As(err, &refusal) {
		return sent, err
	}
	if l.Outer != p.outer {
		p.outer = l.Outer
		_, p.outerErr = p.whole(ctx, l.Outer, UseLink)
	}
	switch {
	case p.outerErr == nil:
		return l.URL, nil
	case !errors.As(p.outerErr, &refusal):
		return "", p.outerErr
	}
	return "", err
}

// verdict is what the rules make of an address.
type verdict int

const (
	unknown verdict = iota // no rule speaks of it: it may be one of those matched as a whole
	allowed
	refused // whatever else names it
)

func (p *Policy) byRule(a address, use Use) (string, verdict) {
	switch {
	case slices.Contains(p.closed, a.host):
		return "", refused
	case onTelegram(a.host):
		// To Telegram a file "at" t.me is that of a message there, of anybody's.
		if use == UseMedia {
			return "", refused
		}
		if p.names.allows(a) {
			return telegramAddress(a), allowed
		}
		return "", unknown
	}
	for _, at := range p.panel {
		if at.Host != a.host {
			continue
		}
		if a.fragment != "" && !rules.Placeholders["mini_app"].Anchor.MatchString(a.fragment[1:]) {
			return "", refused
		}
		if a.servedAt(at.Port) {
			return a.at(at.URL()), allowed
		}
	}
	if a.scheme == schemeHTTPS && slices.Contains(p.hosts, a.host) {
		return a.String(), allowed
	}
	return "", unknown
}

// telegramAddress is a with the scheme Telegram itself writes.
func telegramAddress(a address) string { return a.at(schemeHTTPS + "://" + a.host) }

// whole looks for raw among the addresses matched as a whole.
func (p *Policy) whole(ctx context.Context, raw string, use Use) (string, error) {
	if len(raw) > maxAddress {
		return "", denied(raw)
	}
	key, ok := keyOf(raw)
	if !ok || !fits(key, use) {
		return "", denied(raw)
	}
	for {
		if sent, ok := p.exact[key]; ok {
			return sent, nil
		}
		if len(p.more) == 0 {
			return "", denied(raw)
		}
		found, err := p.more[0](ctx)
		if err != nil {
			return "", err
		}
		p.more = p.more[1:]
		p.add(found...)
	}
}

// add lets addresses in as they are written. One at a closed name is left out.
func (p *Policy) add(addresses ...string) {
	for _, raw := range addresses {
		key, ok := keyOf(raw)
		if !ok || p.isClosed(hostOf(key)) {
			continue
		}
		if _, ok := p.exact[key]; ok {
			continue
		}
		if !strings.Contains(raw, "://") && !strings.HasPrefix(raw, "@") {
			raw = key // a button wants a scheme
		}
		p.exact[key] = raw
	}
}

// isClosed: host, as an address writes it, is a closed name. Those are kept in ASCII, and an address may have
// an international one in its own letters.
func (p *Policy) isClosed(host string) bool {
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		host = ascii
	}
	return slices.Contains(p.closed, host)
}

// keyOf is what two writings of one address have in common: an @name in small letters, or the
// address as Telegram keeps it. ok is false for what Telegram makes no link of.
func keyOf(raw string) (string, bool) {
	if mention.MatchString(raw) {
		return strings.ToLower(raw), true
	}
	return tgtext.Address(raw)
}

// hostOf is the host of a key, without the dot it may end with; "" for an @name.
func hostOf(key string) string {
	_, rest, found := strings.Cut(key, "://")
	if !found {
		return ""
	}
	if i := strings.IndexAny(rest, "/?#\\"); i >= 0 {
		rest = rest[:i]
	}
	rest = rest[strings.LastIndexByte(rest, '@')+1:]
	if i := strings.LastIndexByte(rest, ':'); i >= 0 && !strings.HasSuffix(rest, "]") {
		rest = rest[:i]
	}
	return strings.TrimSuffix(rest, ".")
}

// fits: an address matched as a whole can serve use. Telegram fetches files and previews from the
// web only.
func fits(key string, use Use) bool {
	if use != UseMedia && use != UsePreview {
		return true
	}
	return strings.HasPrefix(key, schemeHTTP) && (use == UsePreview || !onTelegram(hostOf(key)))
}
