package account_test

import (
	"errors"
	"testing"

	"mikan/internal/panel/action"
	"mikan/internal/panel/addons/account"
)

// What the account asks for touches its own subscriptions alone.
func TestActionsOfAnotherAccount(t *testing.T) {
	w := newWorld(t)
	theirs := w.subscription(stranger, w.plan)
	for name, act := range map[string]func(userID int64) error{
		"current": func(id int64) error { return w.s.SetCurrent(w.ctx, buyer, id) },
		"reissue": func(id int64) error { return w.s.Reissue(w.ctx, buyer, id) },
		"unbind":  func(id int64) error { return w.s.Unbind(w.ctx, buyer, id, 1) },
	} {
		for _, id := range []int64{theirs.ID, 99999999} {
			if err := act(id); !errors.Is(err, account.ErrNotFound) {
				t.Errorf("%s of %d: %v", name, id, err)
			}
		}
	}
	if u, err := w.st.Q.GetUser(w.ctx, theirs.ID); err != nil || u.SubToken != theirs.SubToken {
		t.Errorf("another's link changed: %v", err)
	}
}

// The addon only carries the subscriber's wish: the event tells the subscriber did it.
func TestReissueIsTheSubscribers(t *testing.T) {
	w := newWorld(t)
	mine := w.subscription(buyer, w.plan)
	ctx := action.With(w.ctx, action.Call{Actor: action.Addon, AddonIID: "i1", AddonRef: "acme/bot"})
	if err := w.s.Reissue(ctx, buyer, mine.ID); err != nil {
		t.Fatal(err)
	}
	var data string
	if err := w.st.DB.QueryRowContext(w.ctx, `SELECT data FROM addon_events WHERE type = 'user.reissued' AND user_id = $1`, mine.ID).Scan(&data); err != nil || data != `{"by":"subscriber"}` {
		t.Errorf("the event: %s %v", data, err)
	}
}
