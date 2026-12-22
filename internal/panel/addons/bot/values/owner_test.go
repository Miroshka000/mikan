package values_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// Whose a subscription is, which one is current and what group it is in, as the database has it.
func TestSubscriptionsOfTheChat(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var id [4]int64
	for i := range id {
		u, err := st.Q.CreateUser(ctx, db.CreateUserParams{Name: fmt.Sprint("u", i), SubToken: token(fmt.Sprint(i)), PeriodStart: 1, CreatedAt: 1, UpdatedAt: 1,
			ResetStrategy: "none", Tags: "[]", Source: "admin"})
		if err != nil {
			t.Fatal(err)
		}
		id[i] = u.ID
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	link := func(user, tgID, at int64) {
		t.Helper()
		must(st.Q.LinkTg(ctx, db.LinkTgParams{UserID: user, TgID: tgID, CreatedAt: at}))
	}
	link(id[1], owner, 1)
	link(id[0], owner, 2)
	link(id[2], stranger, 1)
	group, err := st.Q.CreateGroup(ctx, db.CreateGroupParams{Name: "g", Color: "gray", CreatedAt: 1})
	must(err)
	must(st.Q.SetUserGroup(ctx, db.SetUserGroupParams{UserID: id[0], GroupID: group.ID}))
	is := func(what string, tgID int64, want ...db.ListPlaceholderSubscriptionsRow) {
		t.Helper()
		got, err := st.Q.ListPlaceholderSubscriptions(ctx, tgID)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %+v (%v), want %+v", what, got, err, want)
		}
	}
	first := db.ListPlaceholderSubscriptionsRow{ID: id[0], SubToken: token("0"), GroupID: group.ID}
	second := db.ListPlaceholderSubscriptionsRow{ID: id[1], SubToken: token("1")}
	is("no chat yet: the oldest link", owner, second, first)
	must(st.Q.UpsertTgChat(ctx, db.UpsertTgChatParams{TgID: owner, CreatedAt: 1, UpdatedAt: 1}))
	must(st.Q.SetTgCurrent(ctx, db.SetTgCurrentParams{Current: id[0], TgID: owner}))
	is("the current one", owner, first, second)
	must(st.Q.SetTgCurrent(ctx, db.SetTgCurrentParams{Current: id[2], TgID: owner}))
	is("a current one of another's", owner, second, first)
	link(id[0], stranger, 3)
	is("moved to another account", owner, second)
	is("nobody's", nobody)
}
