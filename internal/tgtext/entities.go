package tgtext

import (
	"fmt"
	"regexp"
	"strconv"
)

// Type is a kind of entity, by its name in the Bot API.
type Type string

const (
	Bold                 Type = "bold"
	Italic               Type = "italic"
	Underline            Type = "underline"
	Strikethrough        Type = "strikethrough"
	Spoiler              Type = "spoiler"
	Blockquote           Type = "blockquote"
	ExpandableBlockquote Type = "expandable_blockquote"
	Code                 Type = "code"
	Pre                  Type = "pre"
	TextLink             Type = "text_link"
	TextMention          Type = "text_mention"
	CustomEmoji          Type = "custom_emoji"
	DateTime             Type = "date_time"
)

// foundByTelegram are the entities Telegram makes of the text itself. It passes over those a
// bot sends, and so does FromEntities: one kept would seem to cover an address that Telegram
// is about to turn into a link.
var foundByTelegram = map[Type]bool{
	"mention": true, "hashtag": true, "cashtag": true, "bot_command": true, "url": true, "email": true,
	"phone_number": true, "bank_card_number": true, "ton_address": true,
}

// Entity marks a part of a text, as the Bot API writes it. Offset and Length are in UTF-16
// units (Len).
type Entity struct {
	Type   Type `json:"type"`
	Offset int  `json:"offset"`
	Length int  `json:"length"`

	URL            string `json:"url,omitempty"`              // of a text_link
	User           User   `json:"user,omitzero"`              // of a text_mention
	Language       string `json:"language,omitempty"`         // of a pre, if it names one
	CustomEmojiID  string `json:"custom_emoji_id,omitempty"`  // of a custom_emoji
	UnixTime       int64  `json:"unix_time,omitempty"`        // of a date_time
	DateTimeFormat string `json:"date_time_format,omitempty"` // of a date_time; "" shows the text itself
}

// User is the account a text_mention leads to. Telegram adds the rest of it by the id.
type User struct {
	ID int64 `json:"id"`
}

func (e Entity) end() int { return e.Offset + e.Length }

// FromEntities reads a text that comes with entities instead of a parse mode. It refuses what
// Telegram refuses: a type it does not know, an entity past the text or on half a character.
// The rest it settles the way Telegram would (settle), and drops in silence what Telegram
// drops: an empty entity, one Telegram finds itself, a link to what is no address.
func FromEntities(plain string, entities []Entity) (Text, error) {
	if err := readable(plain); err != nil {
		return Text{}, err
	}
	at := byteOffsets(plain)
	kept := make([]Entity, 0, len(entities))
	for _, e := range entities {
		sent, ok, err := e.sent()
		if err == nil && ok {
			err = e.fits(at)
		}
		if err != nil {
			return Text{}, err
		}
		if ok && e.Length > 0 {
			kept = append(kept, sent)
		}
	}
	return finish(plain, kept), nil
}

// sent is the entity as Telegram takes it from a bot, with nothing in it that its type has no
// use for. ok is false for one Telegram passes over.
func (e Entity) sent() (sent Entity, ok bool, err error) {
	sent = Entity{Type: e.Type}
	switch e.Type {
	case Bold, Italic, Underline, Strikethrough, Spoiler, Blockquote, ExpandableBlockquote, Code:
	case Pre:
		sent.Language = Clean(e.Language)
	case TextLink:
		if e.URL == "" {
			return Entity{}, false, refuse("can't parse MessageEntity: Can't find field \"url\"")
		}
		if sent, ok = linkTo(e.URL); !ok {
			return Entity{}, false, nil
		}
	case TextMention:
		sent.User, err = e.User, e.User.check()
	case CustomEmoji:
		sent.CustomEmojiID, err = e.CustomEmojiID, checkEmoji(e.CustomEmojiID)
	case DateTime:
		sent.UnixTime, sent.DateTimeFormat, err = e.UnixTime, e.DateTimeFormat, checkDateTime(e.UnixTime, e.DateTimeFormat)
	default:
		if foundByTelegram[e.Type] {
			return Entity{}, false, nil
		}
		return Entity{}, false, refuse("can't parse MessageEntity: Unsupported type specified")
	}
	sent.Offset, sent.Length = e.Offset, e.Length
	return sent, err == nil, err
}

// maxOffset is far past any text: the offsets and lengths beyond it Telegram refuses as such.
const maxOffset = 1_000_000

// fits checks that the entity lies on whole characters of a text, given by its byteOffsets.
func (e Entity) fits(at []int) error {
	last := len(at) - 1
	switch {
	case e.Offset < 0 || e.Offset > maxOffset:
		return refuse("receive an entity with incorrect offset %d", e.Offset)
	case e.Length < 0 || e.Length > maxOffset:
		return refuse("receive an entity with incorrect length %d", e.Length)
	case e.Length == 0:
		return nil
	case e.Offset > last:
		return refuse("entity begins after the end of the text at UTF-16 offset %d", e.Offset)
	case at[e.Offset] < 0:
		return refuse("entity begins in a middle of a UTF-16 symbol at byte offset %d", at[e.Offset+1])
	case e.end() > last:
		return refuse("entity beginning at UTF-16 offset %d ends after the end of the text at UTF-16 offset %d", e.Offset, e.end())
	case at[e.end()] < 0:
		return refuse("entity beginning at UTF-16 offset %d ends in a middle of a UTF-16 symbol at byte offset %d", e.Offset, at[e.end()+1])
	}
	return nil
}

// maxUserID is the last id an account of Telegram may have.
const maxUserID = 1<<40 - 1

func (u User) valid() bool { return u.ID > 0 && u.ID <= maxUserID }

func (u User) check() error {
	switch {
	case u.ID == 0:
		return refuse("can't parse MessageEntity: Can't find field \"user\"")
	case !u.valid():
		return refuse("invalid user_id specified")
	}
	return nil
}

func checkEmoji(id string) error {
	switch {
	case id == "":
		return refuse("can't parse MessageEntity: Can't find field \"custom_emoji_id\"")
	case !validEmoji(id):
		return refuse("invalid custom emoji identifier specified")
	}
	return nil
}

func validEmoji(id string) bool {
	n, ok := integer(id)
	return ok && n != 0
}

// integer reads a number written the one way a number is: no plus, no zeros before it.
func integer(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && strconv.FormatInt(n, 10) == s
}

// The words about a date are this package's: Telegram's are not documented.
const (
	badUnixTime = "invalid Unix time specified"
	badFormat   = "invalid date-time format specified"
)

// dateTimeFormat is what TDLib takes (get_date_flags): the relative one alone, or the parts in any order.
var dateTimeFormat = regexp.MustCompile(`^(?:[rR]|[tTdDwW]*)$`)

func checkDateTime(unix int64, format string) error {
	switch {
	case unix <= 0:
		return refuse(badUnixTime)
	case !dateTimeFormat.MatchString(format):
		return refuse(badFormat)
	}
	return nil
}

// Error is a refusal of a text in the words of Telegram: the description of its answer, to give
// to the bot as it stands.
type Error struct{ Description string }

func (e *Error) Error() string { return e.Description }

func refuse(format string, args ...any) error {
	return &Error{Description: "Bad Request: " + fmt.Sprintf(format, args...)}
}

// unparsable is the refusal of a markup.
func unparsable(format string, args ...any) error {
	return refuse("can't parse entities: "+format, args...)
}
