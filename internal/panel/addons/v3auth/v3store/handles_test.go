package v3store

import (
	"context"
	"errors"
	"maps"
	"sync"
	"testing"

	"mikan/internal/panel/addons/v3auth"
)

// An installation has one handle of an account for good and its own: the panel alone turns it
// back, for the installation it gave it to.
func TestHandlesOfAnInstallation(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "other", 3)
	handles, ctx := NewHandles(st.Q), context.Background()
	first, err := handles.Of(ctx, "subs", []int64{555, 777, 555})
	if err != nil || len(first) != 2 || first[555] == first[777] {
		t.Fatalf("the handles of two accounts: %v, %v", first, err)
	}
	again, err := handles.Of(ctx, "subs", []int64{777, 555})
	if err != nil || !maps.Equal(again, first) {
		t.Fatalf("asked again the handles are %v, %v; want %v", again, err, first)
	}
	others, err := handles.Of(ctx, "other", []int64{555})
	if err != nil || others[555] == first[555] {
		t.Fatalf("two installations have the handle %s of one account, %v", others[555], err)
	}
	for tgID, handle := range first {
		if got, err := handles.Account(ctx, "subs", handle); err != nil || got != tgID {
			t.Errorf("%s is of %d, %v; want %d", handle, got, err, tgID)
		}
	}
	for name, c := range map[string]struct{ iid, handle string }{
		"another installation's":   {"subs", others[555]},
		"one given to another":     {"other", first[777]},
		"one the panel never gave": {"subs", v3auth.AccountHandle(make([]byte, v3auth.HandleKeyBytes), 555)},
		"the account itself":       {"subs", "555"},
		"the form of the admin":    {"subs", "tg:555"},
	} {
		if got, err := handles.Account(ctx, c.iid, c.handle); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s: %d, %v", name, got, err)
		}
	}
	if none, err := handles.Of(ctx, "subs", nil); err != nil || len(none) != 0 {
		t.Errorf("the handles of no account: %v, %v", none, err)
	}
	if _, err := handles.Of(ctx, "gone", []int64{555}); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("the handles of no installation: %v", err)
	}
}

// Of many first handles asked at once one makes the key: every one is made with it.
func TestTheKeyOfHandlesIsMadeOnce(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	const asks = 8
	got, errs := make([]map[int64]string, asks), make([]error, asks)
	var wg sync.WaitGroup
	for i := range asks {
		wg.Go(func() { got[i], errs[i] = NewHandles(st.Q).Of(context.Background(), "subs", []int64{555}) })
	}
	wg.Wait()
	for i := range asks {
		if errs[i] != nil || !maps.Equal(got[i], got[0]) {
			t.Fatalf("ask %d got %v, %v; the first %v", i, got[i], errs[i], got[0])
		}
	}
	if n := countRows(t, st, `SELECT count(*) FROM addon_account_refs`); n != 1 {
		t.Errorf("%d refs of one account", n)
	}
}
