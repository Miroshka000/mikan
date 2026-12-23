package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// ChatGrant is a group or a channel the admin granted to an installation for bot:chats (§8.9), by what
// Telegram said of it then.
type ChatGrant struct {
	ID int64
	// Thread is the topic of a forum the grant is for, 0 for the whole chat.
	Thread int64
	Type   string // group, supergroup or channel
	Title  string
	// Username is the public name without "@", "" for a chat without one.
	Username string
	// Members is how many it had, nil when Telegram did not say.
	Members   *int64
	GrantedAt time.Time
	// RevokedAt is when the panel took the chat back, as the bot cannot post there, and Reason why:
	// zero and "" for one that is open.
	RevokedAt time.Time
	Reason    string
}

// Open: the grant holds.
func (g ChatGrant) Open() bool { return g.RevokedAt.IsZero() }

// Chats reads the chats granted to installations.
type Chats struct{ q *db.Queries }

var _ v3auth.ChatGrantStore = (*Chats)(nil)

func NewChats(q *db.Queries) *Chats { return &Chats{q: q} }

// Of are the chats of iid, the latest first, those the panel took back among them. The admin grants
// each by hand, so there are few.
func (s *Chats) Of(ctx context.Context, iid string) ([]ChatGrant, error) {
	rows, err := s.q.ListAddonChatGrants(ctx, iid)
	if err != nil {
		return nil, fmt.Errorf("v3store: the chats of %q: %w", iid, err)
	}
	out := make([]ChatGrant, len(rows))
	for i, row := range rows {
		out[i] = ChatGrant{ID: row.ChatID, Thread: row.ThreadID, Type: row.Type, Title: row.Title, Username: row.Username,
			GrantedAt: time.Unix(row.GrantedAt, 0), RevokedAt: timeOf(row.RevokedAt), Reason: row.RevokeReason}
		if row.Members.Valid {
			out[i].Members = &row.Members.Int64
		}
	}
	return out, nil
}

// ChatGranted implements v3auth.ChatGrantStore.
func (s *Chats) ChatGranted(ctx context.Context, iid string, chatID int64) (bool, error) {
	chats, err := s.Of(ctx, iid)
	return slices.ContainsFunc(chats, func(g ChatGrant) bool { return g.ID == chatID && g.Open() }), err
}

// GrantedTo are the installations chat is open to.
func (s *Chats) GrantedTo(ctx context.Context, chat int64) ([]string, error) {
	iids, err := s.q.ListInstallsOfAddonChat(ctx, chat)
	if err != nil {
		return nil, fmt.Errorf("v3store: the installations of the chat %d: %w", chat, err)
	}
	return iids, nil
}

// NamedChat is a chat open to IID, by what it was called last.
type NamedChat struct{ IID, Title, Username string }

// Open are the chats open to any installation by their numbers.
func (s *Chats) Open(ctx context.Context) (map[int64][]NamedChat, error) {
	rows, err := s.q.ListOpenAddonChats(ctx)
	if err != nil {
		return nil, fmt.Errorf("v3store: the granted chats: %w", err)
	}
	out := map[int64][]NamedChat{}
	for _, row := range rows {
		out[row.ChatID] = append(out[row.ChatID], NamedChat{IID: row.Iid, Title: row.Title, Username: row.Username})
	}
	return out, nil
}

// GrantChat grants chat to iid, whose grant in force is that of baseRev: the admin by looked at what it
// reads and where that goes, and gave his password where the danger wants it. The grant gets a new rev,
// by which the addon is told (§12.3). v3auth.ErrStale: the grant is another one since;
// v3auth.ErrUpdateWaits: an approved update waits, whose reads he was not shown.
func (s *Grants) GrantChat(ctx context.Context, q *db.Queries, iid string, baseRev int64, chat ChatGrant, by int64) error {
	_, slots, err := lockChange(ctx, q, iid, baseRev)
	if err != nil {
		return err
	}
	if slots.next.Waits() {
		return v3auth.ErrUpdateWaits
	}
	now := s.now()
	put := db.PutAddonChatGrantParams{Iid: iid, ChatID: chat.ID, ThreadID: chat.Thread, Type: chat.Type, Title: chat.Title, Username: chat.Username,
		GrantedBy: nullID(by), GrantedAt: now.Unix()}
	if chat.Members != nil {
		put.Members = sql.NullInt64{Int64: *chat.Members, Valid: true}
	}
	if err := q.PutAddonChatGrant(ctx, put); err != nil {
		return fmt.Errorf("v3store: grant a chat to %q: %w", iid, err)
	}
	rev, err := s.nextGrantRev(ctx, q, iid, slots)
	if err != nil {
		return err
	}
	details := chatDetails(chat.ID, chat.Thread, chat.Title, rev)
	details["type"], details["public"] = chat.Type, chat.Username != ""
	return writeAudit(ctx, q, now, by, "addon.chat_granted", iid, details)
}

// RevokeChat takes chat, or its topic thread, back from iid by the word of the admin by; of one the
// panel took back before only the row goes. v3auth.ErrNotFound: iid has no such chat.
func (s *Grants) RevokeChat(ctx context.Context, q *db.Queries, iid string, chat, thread, by int64) error {
	_, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return err
	}
	was, err := q.DeleteAddonChatGrant(ctx, db.DeleteAddonChatGrantParams{Iid: iid, ChatID: chat, ThreadID: thread})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return v3auth.ErrNotFound
	case err != nil:
		return fmt.Errorf("v3store: take a chat back from %q: %w", iid, err)
	case !was.WasOpen:
		return nil
	}
	rev, err := s.nextGrantRev(ctx, q, iid, slots)
	if err != nil {
		return err
	}
	return writeAudit(ctx, q, s.now(), by, "addon.chat_revoked", iid, chatDetails(chat, thread, was.Title, rev))
}

// LoseChat takes chat with all its topics back from iid for the panel itself, as the bot cannot post
// there any more: reason is one of the column revoke_reason. One that is not open changes nothing.
func (s *Grants) LoseChat(ctx context.Context, q *db.Queries, iid string, chat int64, reason string) error {
	_, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return err
	}
	now := s.now()
	lost, err := q.LoseAddonChat(ctx, db.LoseAddonChatParams{Iid: iid, ChatID: chat, At: now.Unix(), Reason: reason})
	if err != nil {
		return fmt.Errorf("v3store: close a chat of %q: %w", iid, err)
	}
	if len(lost) == 0 {
		return nil
	}
	rev, err := s.nextGrantRev(ctx, q, iid, slots)
	if err != nil {
		return err
	}
	for _, row := range lost {
		details := chatDetails(chat, row.ThreadID, row.Title, rev)
		details["reason"] = reason
		if err := writeAudit(ctx, q, now, 0, "addon.chat_revoked", iid, details); err != nil {
			return err
		}
	}
	return nil
}

// RenameChat writes down what Telegram calls chat of iid now, "" for no public username. published: it had
// none before. What the addon reads may go to everybody then, so it is a change of the grant (К7), with
// a new rev and a line of the journal.
func (s *Grants) RenameChat(ctx context.Context, q *db.Queries, iid string, chat int64, title, username string) (published bool, err error) {
	_, slots, err := lockLive(ctx, q, iid)
	if err != nil {
		return false, err
	}
	private, err := q.RenameAddonChat(ctx, db.RenameAddonChatParams{Iid: iid, ChatID: chat, Title: title, Username: username})
	if err != nil {
		return false, fmt.Errorf("v3store: rename a chat of %q: %w", iid, err)
	}
	if username == "" || !slices.Contains(private, true) {
		return false, nil
	}
	rev, err := s.nextGrantRev(ctx, q, iid, slots)
	if err != nil {
		return false, err
	}
	details := chatDetails(chat, 0, title, rev)
	details["username"] = username
	return true, writeAudit(ctx, q, s.now(), 0, "addon.chat_published", iid, details)
}

// nextGrantRev gives the grant in force of slots, which are locked, its next rev: its scopes stay, and
// the addon is told all the same. The host is asked nothing new.
func (s *Grants) nextGrantRev(ctx context.Context, q *db.Queries, iid string, slots grantSlots) (int64, error) {
	rev := slots.nextRev()
	if err := q.RaiseAddonGrantRev(ctx, db.RaiseAddonGrantRevParams{Iid: iid, Rev: rev}); err != nil {
		return 0, fmt.Errorf("v3store: the rev of the grant of %q: %w", iid, err)
	}
	return rev, nil
}

// chatDetails are what a line of the journal tells of a chat.
func chatDetails(chat, thread int64, title string, rev int64) map[string]any {
	details := map[string]any{"chat_id": chat, "title": title, "rev": rev}
	if thread != 0 {
		details["thread_id"] = thread
	}
	return details
}
