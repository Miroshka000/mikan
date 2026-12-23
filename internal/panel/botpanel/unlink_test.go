package botpanel

import (
	"context"
	"errors"
	"testing"

	"mikan/internal/panel/model"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// A subscription leaves its account in one transaction the companion of the call goes with
// (store.Companion): a companion that refuses leaves the link, and a subscription no account
// owns is refused with nothing for the companion to keep.
func TestUnlinkGoesWithItsCompanion(t *testing.T) {
	e := setup(t)
	if err := e.st.Q.LinkTg(e.ctx, db.LinkTgParams{UserID: e.user.ID, TgID: 700, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("refused")
	for _, c := range []struct {
		name    string
		answer  error // the companion's
		want    error
		commits int
		linked  bool // after it
	}{
		{"refused by the companion", refused, refused, 0, true},
		{"unlinked", nil, nil, 1, false},
		{"no account owns it", nil, model.ErrNotFound, 0, false},
	} {
		companion := &storetest.Companion{OnCommit: func(context.Context, *db.Queries) error { return c.answer }}
		err := e.local.Unlink(store.WithCompanion(e.ctx, companion), e.user.ID)
		if !errors.Is(err, c.want) || companion.Commits != c.commits {
			t.Errorf("%s: %v, the companion was told of %d commits; want %v and %d", c.name, err, companion.Commits, c.want, c.commits)
		}
		if _, err := e.local.Owner(e.ctx, e.user.ID); (err == nil) != c.linked {
			t.Errorf("%s: linked %v, want %v", c.name, err == nil, c.linked)
		}
	}
}
