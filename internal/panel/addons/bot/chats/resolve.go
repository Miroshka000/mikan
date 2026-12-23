package chats

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ErrRef: what the admin wrote names no chat: neither a number, nor an @name, nor a link to either.
var ErrRef = errors.New("chats: not a chat")

var (
	publicName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{3,31}$`)
	chatNumber = regexp.MustCompile(`^-?[1-9][0-9]{0,15}$`)
	linkStart  = regexp.MustCompile(`^(?i:(?:https?://)?(?:www\.)?(?:t|telegram)\.me/)`)
)

// linkWords are the first words of a link of t.me that is to no chat by its name: an invite says
// nothing of its chat to a bot.
var linkWords = []string{"joinchat", "addlist", "share", "proxy", "socks", "addstickers", "login", "invoice"}

// channelPrefix is what the Bot API puts before the number of a supergroup or a channel, which a link to
// a private one has without it.
const channelPrefix = "-100"

// parseRef reads a chat as the admin names it, and gives it as the Bot API takes it: a number, or a
// public name with "@".
func parseRef(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if chatNumber.MatchString(ref) {
		return ref, nil
	}
	if name, ok := strings.CutPrefix(ref, "@"); ok {
		return byName(name)
	}
	start := linkStart.FindString(ref)
	if start == "" {
		return "", ErrRef
	}
	path, _, _ := strings.Cut(ref[len(start):], "?")
	path, _, _ = strings.Cut(path, "#")
	parts := strings.Split(path, "/")
	switch {
	case parts[0] == "c" && len(parts) > 1: // a message of a private supergroup or channel
		if number := channelPrefix + parts[1]; chatNumber.MatchString(number) && !strings.HasPrefix(parts[1], "-") {
			return number, nil
		}
		return "", ErrRef
	case parts[0] == "s" && len(parts) > 1: // the preview of a public channel
		return byName(parts[1])
	case slices.Contains(linkWords, strings.ToLower(parts[0])):
		return "", ErrRef
	}
	return byName(parts[0])
}

func byName(name string) (string, error) {
	if !publicName.MatchString(name) {
		return "", ErrRef
	}
	return "@" + name, nil
}

// numberOf is the number a chat is named by, 0 for one named otherwise.
func numberOf(chat string) int64 {
	id, err := strconv.ParseInt(chat, 10, 64)
	if err != nil {
		return 0
	}
	return id
}
