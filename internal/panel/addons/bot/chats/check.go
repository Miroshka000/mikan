package chats

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/tgapi"
)

// Reason is why a chat cannot be granted (errors.yaml, chat_not_owned).
type Reason string

const (
	NoAdminAccount Reason = "no_admin_account"
	BotNotMember   Reason = "bot_not_member"
	BotCannotPost  Reason = "bot_cannot_post"
	NotAdmin       Reason = "not_admin"
	ClosedChat     Reason = "closed_chat"
	PrivateChat    Reason = "private_chat"
)

// NotOwnedError refuses to grant a chat.
type NotOwnedError struct{ Reason Reason }

func (e *NotOwnedError) Error() string {
	return "chats: the chat cannot be granted: " + string(e.Reason)
}

func notOwned(why Reason) error { return &NotOwnedError{Reason: why} }

// ErrNoTopics: a topic is asked of a chat that has none.
var ErrNoTopics = errors.New("chats: the chat has no topics")

// checkTimeout bounds all a check asks of Telegram: the admin waits for it.
const checkTimeout = 20 * time.Second

// providerTelegram is the provider of the identity of an admin that is a Telegram account.
const providerTelegram = "telegram"

// The kinds of chats and the places of an account in one, as Telegram names them.
const (
	typePrivate   = "private"
	typeChannel   = "channel"
	creator       = "creator"
	administrator = "administrator"
	restricted    = "restricted"
)

// Check asks Telegram of the chat ref names, and of its topic thread unless that is 0, for the admin by
// to grant. It is by its number from here on: a name may be another chat's tomorrow. A *NotOwnedError,
// ErrRef or ErrNoTopics says why it cannot be granted, tgate.ErrOff that the bot is off; any other error
// that Telegram did not tell.
func (s *Service) Check(ctx context.Context, ref string, thread, by int64) (v3store.ChatGrant, error) {
	name, err := parseRef(ref)
	if err != nil {
		return v3store.ChatGrant{}, err
	}
	taken, err := s.own(ctx)
	if err != nil {
		return v3store.ChatGrant{}, err
	}
	if id := numberOf(name); id > 0 { // a private chat, whoever's: Telegram need not hear of it
		if taken.has(id, thread) {
			return v3store.ChatGrant{}, notOwned(ClosedChat)
		}
		return v3store.ChatGrant{}, notOwned(PrivateChat)
	}
	accounts, err := s.accounts(ctx, by)
	if err != nil {
		return v3store.ChatGrant{}, err
	}
	if len(accounts) == 0 {
		return v3store.ChatGrant{}, notOwned(NoAdminAccount)
	}
	tg, bot, err := s.d.Telegram()
	if err != nil {
		return v3store.ChatGrant{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	info, err := tg.GetChat(ctx, name)
	switch {
	case refused(err):
		return v3store.ChatGrant{}, notOwned(BotNotMember)
	case err != nil:
		return v3store.ChatGrant{}, fmt.Errorf("chats: the chat: %w", err)
	case info.Type == typePrivate || info.ID >= 0:
		return v3store.ChatGrant{}, notOwned(PrivateChat)
	}
	look := look{tg: tg, info: info, id: strconv.FormatInt(info.ID, 10)}
	if err := look.check(ctx, taken, thread, bot, accounts); err != nil {
		return v3store.ChatGrant{}, err
	}
	return look.grant(ctx, thread)
}

// look is a check of a chat under way.
type look struct {
	tg   *tgapi.Client
	info tgapi.ChatInfo
	id   string
}

// grant is the chat, or its topic thread, as it is granted.
func (l look) grant(ctx context.Context, thread int64) (v3store.ChatGrant, error) {
	chat := v3store.ChatGrant{ID: l.info.ID, Thread: thread, Type: l.info.Type, Title: l.info.Title, Username: l.info.Username}
	if chat.Username == "" && len(l.info.ActiveUsernames) > 0 {
		chat.Username = l.info.ActiveUsernames[0]
	}
	members, err := l.tg.ChatMembers(ctx, l.id)
	switch {
	case err == nil:
		chat.Members = &members
	case !refused(err): // what Telegram does not tell is shown as unknown
		return v3store.ChatGrant{}, fmt.Errorf("chats: the members of the chat: %w", err)
	}
	return chat, nil
}

// check refuses the chat unless the panel does not use it, the bot may post there and one of the
// admin's accounts runs it.
func (l look) check(ctx context.Context, taken ownChats, thread, bot int64, accounts []int64) error {
	used, err := l.used(ctx, taken, thread)
	if err != nil {
		return err
	}
	if used {
		return notOwned(ClosedChat)
	}
	if thread != 0 && !l.info.IsForum {
		return ErrNoTopics
	}
	member, err := l.member(ctx, bot)
	if err != nil {
		return err
	}
	switch {
	case !member.In():
		return notOwned(BotNotMember)
	case !l.posts(member):
		return notOwned(BotCannotPost)
	}
	for _, account := range accounts {
		member, err := l.member(ctx, account)
		if err != nil {
			return err
		}
		if member.Status == creator || member.Status == administrator {
			return nil
		}
	}
	return notOwned(NotAdmin)
}

// used: the chat is one of the panel's own. A chat a setting names by @name is asked of Telegram: the
// number tells whether it is this one, whichever of its names the setting has.
func (l look) used(ctx context.Context, taken ownChats, thread int64) (bool, error) {
	if taken.has(l.info.ID, thread, append(l.info.ActiveUsernames, l.info.Username)...) {
		return true, nil
	}
	for _, own := range taken {
		if !strings.HasPrefix(own.chat, "@") || !own.covers(thread) {
			continue
		}
		info, err := l.tg.GetChat(ctx, own.chat)
		if err != nil && !refused(err) { // one Telegram does not know is not this one
			return false, fmt.Errorf("chats: the panel's own chat: %w", err)
		}
		if err == nil && info.ID == l.info.ID {
			return true, nil
		}
	}
	return false, nil
}

// member is the place of account in the chat, none for one Telegram does not know there.
func (l look) member(ctx context.Context, account int64) (tgapi.ChatMember, error) {
	m, err := l.tg.ChatMember(ctx, l.id, account)
	if refused(err) {
		return tgapi.ChatMember{}, nil
	}
	if err != nil {
		return tgapi.ChatMember{}, fmt.Errorf("chats: a member of the chat: %w", err)
	}
	return m, nil
}

// posts: the bot, which is in the chat as m, may write there.
func (l look) posts(m tgapi.ChatMember) bool {
	switch {
	case m.Status == creator:
		return true
	case l.info.Type == typeChannel:
		return m.Status == administrator && m.CanPostMessages
	case m.Status == administrator:
		return true
	case m.Status == restricted:
		return m.CanSendMessages
	}
	return l.info.Permissions == nil || l.info.Permissions.CanSendMessages
}

// refused: Telegram answered no, rather than not at all or not now.
func refused(err error) bool {
	var answer *tgapi.APIError
	return errors.As(err, &answer) && (answer.Code == http.StatusBadRequest || answer.Code == http.StatusForbidden)
}

// accounts are the Telegram accounts of the admin by: the one he signs in with, when he has linked it,
// and that of the chat connected to get the panel's private alerts.
func (s *Service) accounts(ctx context.Context, by int64) ([]int64, error) {
	identities, err := s.d.Store.Q.ListAdminIdentities(ctx, by)
	if err != nil {
		return nil, fmt.Errorf("chats: the accounts of the admin: %w", err)
	}
	var out []int64
	for _, identity := range identities {
		if id := numberOf(identity.Subject); identity.Provider == providerTelegram && id > 0 {
			out = append(out, id)
		}
	}
	chat, err := s.adminChat(ctx)
	if err != nil {
		return nil, err
	}
	if chat > 0 && !slices.Contains(out, chat) {
		out = append(out, chat)
	}
	return out, nil
}
