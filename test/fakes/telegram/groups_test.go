package telegram

import (
	"context"
	"testing"
)

// Who is in a chat the bot learns by what it is there itself.
func TestChatMember(t *testing.T) {
	const stranger = 999
	out := Person{ID: 556, FirstName: "Boris"}
	for _, tc := range []struct {
		name, kind, bot string
		code            int // 0: the bot is answered
		want            string
	}{
		{name: "an administrator of a channel", kind: "channel", bot: "administrator"},
		{name: "a group that says nothing of the bot", kind: "supergroup"},
		{name: "a member of a group", kind: "supergroup", bot: "member"},
		{name: "a member of a channel", kind: "channel", bot: "member", code: 400, want: "member list is inaccessible"},
		{name: "not in the channel", kind: "channel", bot: "left", code: 403, want: "bot is not a member of the channel chat"},
		{name: "kicked", kind: "supergroup", bot: "kicked", code: 403, want: "bot was kicked from the supergroup chat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := start(t)
			ctx := context.Background()
			members := map[int64]map[string]any{anna.ID: {"status": "member"}}
			if tc.bot != "" {
				members[DefaultBot.ID] = map[string]any{"status": tc.bot}
			}
			w.AddGroups(Group{Chat: Chat{ID: -1001, Kind: tc.kind, Title: "News", Username: "news"}, Names: []string{"news_too"}, Members: members})
			w.Say(out, "hi")
			m, err := w.c.ChatMember(ctx, "@News_too", anna.ID)
			if tc.code != 0 {
				refused(t, err, tc.code, tc.want)
				return
			}
			if err != nil || !m.In() {
				t.Fatalf("a member: %+v %v", m, err)
			}
			if m, err := w.c.ChatMember(ctx, "-1001", out.ID); err != nil || m.Status != "left" {
				t.Fatalf("an account that is not in it: %+v %v", m, err)
			}
			_, err = w.c.ChatMember(ctx, "-1001", stranger)
			refused(t, err, 400, "user not found")
			_, err = w.c.ChatMember(ctx, "@other", anna.ID)
			refused(t, err, 400, "chat not found")
			if n, err := w.c.ChatMembers(ctx, "@news"); err != nil || n != int64(len(members)) {
				t.Fatalf("how many: %d %v", n, err)
			}
		})
	}
}

// What the panel reads of a chat, by any of its names.
func TestGroupInfo(t *testing.T) {
	w := start(t)
	w.AddGroups(Group{Chat: Chat{ID: -1001, Kind: "supergroup", Title: "Staff", Username: "staff"}, Names: []string{"staff_too"}, Forum: true, Muted: true})
	info, err := w.c.GetChat(context.Background(), "@staff_too")
	if err != nil || info.ID != -1001 || !info.IsForum || len(info.ActiveUsernames) != 2 || info.Permissions == nil || info.Permissions.CanSendMessages {
		t.Fatalf("a group: %+v %v", info, err)
	}
	_, err = w.c.GetChat(context.Background(), "@staff_not")
	refused(t, err, 400, "chat not found")
}
