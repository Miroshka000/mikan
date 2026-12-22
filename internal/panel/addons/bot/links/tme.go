package links

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// telegramHosts are the names whose addresses open in Telegram: a chat, an invite, a "share"
// with a text of anybody's. A subdomain of theirs is a name too (acme.t.me).
var telegramHosts = []string{"t.me", "telegram.me", "telegram.dog"}

// onTelegram: an address at host opens in Telegram.
func onTelegram(host string) bool {
	return slices.ContainsFunc(telegramHosts, func(h string) bool { return host == h || strings.HasSuffix(host, "."+h) })
}

var (
	// mention is a name in a text; a name of Telegram's has 4 to 32 characters.
	mention = regexp.MustCompile(`^@[A-Za-z0-9_]{4,32}$`)
	// botQuery starts the bot, or its Mini App, with a payload of the kind Telegram takes.
	botQuery = regexp.MustCompile(`^\?(?:start=[A-Za-z0-9_-]{0,64}|startapp(?:=[A-Za-z0-9_-]{0,512})?)$`)
	// chatPost is a message of a public chat, in a topic or not.
	chatPost = regexp.MustCompile(`^/[0-9]{1,19}(?:/[0-9]{1,19})?$`)
	// account is an account by its id, as tgtext writes a text_mention too.
	account = regexp.MustCompile(`^tg://user\?id=([1-9][0-9]{0,18})$`)
	// resolve is the way of tg:// to a name.
	resolve = regexp.MustCompile(`^(?i:tg://resolve/?)\?domain=([A-Za-z0-9_]{4,32})$`)
)

// names are the names of Telegram's a message may lead to, in small letters.
type names struct {
	bot     string // the service's bot; "" while the panel has none
	support string // the support, when it is an account or a chat
	chats   []string
}

// knows: a mention of name leads where the policy lets one.
func (n names) knows(name string) bool {
	name = strings.ToLower(name)
	return name != "" && (name == n.bot || name == n.support || slices.Contains(n.chats, name))
}

// allows: a leads to one of the names. The service's bot may get a payload, a chat may be opened
// at a message.
func (n names) allows(a address) bool {
	if !plainTelegram(a) {
		return false
	}
	name, behind := nameOf(a)
	switch {
	case name == "":
		return false
	case n.isBot(a):
		return true
	case a.query != "":
		return false
	case slices.Contains(n.chats, name):
		return behind == "" || chatPost.MatchString(behind)
	}
	return name == n.support && behind == ""
}

// isBot: a is the service's bot and nothing else.
func (n names) isBot(a address) bool {
	name, behind := nameOf(a)
	return plainTelegram(a) && name != "" && name == n.bot && behind == "" && (a.query == "" || botQuery.MatchString(a.query))
}

// plainTelegram: a is on t.me or telegram.me themselves, where a name is the first of the path.
func plainTelegram(a address) bool {
	return (a.host == "t.me" || a.host == "telegram.me") && a.port == 0 && a.fragment == ""
}

// nameOf is the first segment of the path, in small letters, and what stands behind it.
func nameOf(a address) (name, behind string) {
	path := strings.TrimPrefix(a.path, "/")
	if i := strings.IndexByte(path, '/'); i >= 0 {
		path, behind = path[:i], path[i:]
	}
	return strings.ToLower(path), behind
}

// telegramName is the name an address of the support's leads to; "" when it is no name.
func telegramName(raw string) string {
	if m := resolve.FindStringSubmatch(raw); m != nil {
		return strings.ToLower(m[1])
	}
	a, ok := parse(raw)
	if !ok || !plainTelegram(a) {
		return ""
	}
	name, behind := nameOf(a)
	if behind != "" || !mention.MatchString("@"+name) {
		return ""
	}
	return name
}

// accountID is the account raw leads to; 0 when it leads elsewhere.
func accountID(raw string) int64 {
	m := account.FindStringSubmatch(raw)
	if m == nil {
		return 0
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0
	}
	return id
}
