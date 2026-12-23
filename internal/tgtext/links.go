package tgtext

import (
	"cmp"
	"slices"
	"strconv"
)

// LinkKind is where a link of a message comes from.
type LinkKind string

const (
	// LinkText is a text_link: an address the author put behind a text.
	LinkText LinkKind = "text_link"
	// LinkAccount is a text_mention: an account the author put behind a text.
	LinkAccount LinkKind = "text_mention"
	// LinkScheme is an address with a scheme, "name://…", anywhere in the text. In code Telegram
	// makes no link of it, but a tap copies it, and an app it is pasted into opens it.
	LinkScheme LinkKind = "scheme"
	// LinkURL, LinkEmail and LinkMention are what Telegram makes a link of itself: an address
	// without a scheme, an e-mail and an @name. Defuse takes the link off them.
	LinkURL     LinkKind = "url"
	LinkEmail   LinkKind = "email"
	LinkMention LinkKind = "mention"
	// LinkInside is one of these three in an address with a scheme: an @name or an e-mail in the
	// path, or what stands behind a character Telegram may end the address at. It is a link where
	// Telegram makes none of the address, or a shorter one, and what takes the link off would
	// spoil the address. So Defuse leaves it, and a message with one that is not allowed is to be
	// refused.
	LinkInside LinkKind = "inside"
)

// Link is one link of a message. URL is the address of a text_link, tg://user?id=… of a
// text_mention, and of the rest the very piece of the text: with no scheme added, and with the
// invisible characters somebody hid in it, so that such an address is like no other. The piece
// is wide where it is not clear which host Telegram takes, or where it ends the address:
// "ours.example,evil.example", "ours.example@evil.example" and "ours.example/#a\u200d&b" are one
// link each. So a link is allowed by reading the whole of URL strictly, and never by what it
// begins with. Start and End are bytes of Plain.
type Link struct {
	Kind       LinkKind
	URL        string
	Start, End int
	// Outer is the URL of the address in the text this link is a part of, for one matched as a whole:
	// an @name in an address the admin wrote is his as well. It is "" for a link of its own, and where
	// Telegram may make this link and none of the address around it.
	Outer string
}

// automatic: Telegram makes this link itself, with nothing asked by the author.
func (l Link) automatic() bool {
	return l.Kind == LinkURL || l.Kind == LinkEmail || l.Kind == LinkMention
}

// Links are the links a person can follow or copy from the text, in order. It finds more than
// Telegram does: where the two are not known to agree a text counts as a link, for one found in
// vain costs a mark nobody sees (Defuse) and one passed over is a link nobody checked. A link
// of the author's and an address in the text under it are two links, and so are an address and an
// @name in its path.
//
// In code an address with a scheme goes on up to a space or a line break.
func Links(t Text) []Link {
	out := append(authored(t), addresses(t)...)
	slices.SortStableFunc(out, func(a, b Link) int { return cmp.Compare(a.Start, b.Start) })
	return out
}

// CopiedLinks are the links of a text a tap copies and nobody follows, that of a button with
// copy_text: the addresses with a scheme, read as in code.
func CopiedLinks(plain string) []Link {
	return Links(Text{Plain: plain, Entities: []Entity{{Type: Code, Length: Len(plain)}}})
}

// authored are the links the entities make.
func authored(t Text) []Link {
	var out []Link
	ranges := t.Ranges()
	for i, e := range t.Entities {
		link := Link{Start: ranges[i].Start, End: ranges[i].End}
		switch e.Type {
		case TextLink:
			link.Kind, link.URL = LinkText, e.URL
		case TextMention:
			link.Kind, link.URL = LinkAccount, "tg://user?id="+strconv.FormatInt(e.User.ID, 10)
		default:
			continue
		}
		out = append(out, link)
	}
	return out
}
