package tglink

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

const (
	anna  = 555
	boris = 777
)

type noChanges struct{}

func (noChanges) SlotsChanged()    {}
func (noChanges) PoliciesChanged() {}

type world struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	set    *settings.Settings
	users  *domain.Users
	links  *Service
	tariff int64
}

// newWorld is a panel both accounts have written to the bot of.
func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clock := func() time.Time { return time.Unix(1_800_000_000, 0) }
	w := &world{t: t, ctx: ctx, st: st, set: settings.New(st.Q), users: domain.NewUsers(st, domain.NewPool(st, clock), noChanges{}, clock)}
	w.links = New(Deps{Store: st, Settings: w.set, Users: w.users, Now: clock})
	w.must(nil, domain.Seed(ctx, st, clock()))
	tariffs, err := st.Q.ListTariffs(ctx)
	w.must(nil, err)
	w.tariff = tariffs[1].ID
	for _, tg := range []int64{anna, boris} {
		w.must(nil, st.Q.UpsertTgChat(ctx, db.UpsertTgChatParams{TgID: tg, CreatedAt: 1, UpdatedAt: 1}))
	}
	return w
}

func (w *world) must(_ any, err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) user(name string) db.User {
	w.t.Helper()
	u, err := w.users.Create(w.ctx, domain.CreateInput{Name: name, TariffID: w.tariff})
	w.must(nil, err)
	return u
}

func (w *world) ownedBy(user, want int64) {
	w.t.Helper()
	if got, err := w.links.Owner(w.ctx, user); err != nil || got != want {
		w.t.Errorf("subscription %d is of %d (%v), want %d", user, got, err, want)
	}
}

func TestLink(t *testing.T) {
	w := newWorld(t)
	u := w.user("a")
	link := func(tg, user int64, want Status, owner int64) {
		t.Helper()
		got, err := w.links.Link(w.ctx, tg, user, events.LinkedByCode)
		if err != nil || got.Status != want || got.User.ID != user {
			t.Fatalf("%d links %d: %+v, %v, want %d", tg, user, got, err, want)
		}
		w.ownedBy(user, owner)
	}
	link(anna, u.ID, Done, anna)
	link(anna, u.ID, Already, anna)
	link(boris, u.ID, Taken, anna)
	if got, _ := w.links.Link(w.ctx, boris, u.ID, events.LinkedByCode); got.Owner != anna {
		t.Errorf("the owner to ask is %d", got.Owner)
	}
	if ch, err := w.st.Q.GetTgChat(w.ctx, anna); err != nil || ch.Current != u.ID {
		t.Errorf("the account shows %d, %v", ch.Current, err)
	}
	// An owner who blocked the bot cannot be asked.
	w.must(nil, w.st.Q.SetTgBlocked(w.ctx, db.SetTgBlockedParams{Blocked: 1, TgID: anna}))
	link(boris, u.ID, Done, boris)
	for range model.MaxLinks - 1 {
		link(boris, w.user("more").ID, Done, boris)
	}
	link(boris, w.user("too many").ID, Limit, 0)
	if _, err := w.links.Link(w.ctx, anna, 1<<40, events.LinkedByCode); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("no such subscription: %v", err)
	}
}

// Links at once neither pass the limit of an account nor give a subscription two owners.
func TestLinksAtOnce(t *testing.T) {
	w := newWorld(t)
	subs := make([]int64, model.MaxLinks+2)
	for i := range subs {
		subs[i] = w.user("a").ID
	}
	done := map[int64]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, tg := range []int64{anna, boris} {
		for _, id := range subs {
			wg.Go(func() {
				got, err := w.links.Link(w.ctx, tg, id, events.LinkedByLink)
				if err != nil {
					t.Error(err)
				}
				if got.Status == Done {
					mu.Lock()
					defer mu.Unlock()
					done[tg]++
				}
			})
		}
	}
	wg.Wait()
	for _, tg := range []int64{anna, boris} {
		if n, err := w.st.Q.CountTgLinksOf(w.ctx, tg); err != nil || n > model.MaxLinks || int(n) != done[tg] {
			t.Errorf("%d holds %d, was told of %d, %v", tg, n, done[tg], err)
		}
	}
}

// The owner's yes is for what he owned: a subscription that changed hands since stays.
func TestTransferAndUnlink(t *testing.T) {
	w := newWorld(t)
	u := w.user("a")
	w.must(w.links.Link(w.ctx, anna, u.ID, events.LinkedByLink))
	const other = 999
	for name, err := range map[string]error{
		"a transfer from another": w.links.Transfer(w.ctx, u.ID, other, boris),
		"an unlink from another":  w.links.Unlink(w.ctx, u.ID, other),
	} {
		if !errors.Is(err, ErrNotOwner) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w.ownedBy(u.ID, anna)
	w.must(nil, w.links.Transfer(w.ctx, u.ID, anna, boris))
	w.ownedBy(u.ID, boris)
	if ch, err := w.st.Q.GetTgChat(w.ctx, boris); err != nil || ch.Current != u.ID {
		t.Errorf("the new owner is shown %d, %v", ch.Current, err)
	}
	w.must(nil, w.links.Unlink(w.ctx, u.ID, boris))
	w.ownedBy(u.ID, 0)
	if err := w.links.Transfer(w.ctx, u.ID, boris, anna); !errors.Is(err, ErrNotOwner) {
		t.Errorf("a transfer of what nobody owns: %v", err)
	}
	for range model.MaxLinks {
		w.must(w.links.Link(w.ctx, boris, w.user("more").ID, events.LinkedByLink))
	}
	w.must(w.links.Link(w.ctx, anna, u.ID, events.LinkedByLink))
	if err := w.links.Transfer(w.ctx, u.ID, anna, boris); !errors.Is(err, domain.ErrLinkLimit) {
		t.Errorf("past the limit: %v", err)
	}
	w.ownedBy(u.ID, anna)
}
