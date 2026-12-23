package domain

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/events"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// newEvents runs change and returns what it told.
func newEvents(t *testing.T, st *store.Store, change func() error) []db.AddonEvent {
	t.Helper()
	before := len(feedOf(t, st))
	if err := change(); err != nil {
		t.Fatal(err)
	}
	return feedOf(t, st)[before:]
}

func dataAs[T any](t *testing.T, e db.AddonEvent) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(e.Data), &v); err != nil {
		t.Fatalf("%s: %s: %v", e.Type, e.Data, err)
	}
	return v
}

func mustExec(t *testing.T, st *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// A change of a subscription is told by the names of what is not as it was, in the words of the
// contract; one that changes nothing, or what the contract has no word for, tells nothing.
func TestUserUpdatedNamesWhatChanged(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, users, _ := setup(t, &now)
	ctx := action.With(context.Background(), action.Call{Actor: action.Admin})
	tariffs, _ := st.Q.ListTariffs(ctx)
	mustExec(t, st, `INSERT INTO user_groups (id, name, created_at) VALUES (7, 'g', 1)`)
	mustExec(t, st, `INSERT INTO user_folders (id, name, created_at) VALUES (5, 'f', 1)`)
	u, err := users.Create(ctx, CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, st, `INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, 555, 1)`, u.ID)
	steps := []struct {
		name string
		p    Patch
		want []string
	}{
		{"nothing", Patch{}, nil},
		{"as it is", Patch{Name: ptr("a"), Disabled: ptr(false), Tags: &[]string{}, ClearFolder: true}, nil},
		{"the admin's own words", Patch{Note: ptr("secret note"), Contact: ptr("+7 900"), Hidden: ptr(true), SpeedLimit: ptr(int64(50))}, nil},
		{"a note with a name", Patch{Note: ptr("another note"), Name: ptr("renamed")}, []string{"name"}},
		{"off", Patch{Disabled: ptr(true)}, []string{"state"}},
		{"on", Patch{Disabled: ptr(false)}, []string{"state"}},
		{"places", Patch{Tags: &[]string{"vip"}, FolderID: ptr(int64(5)), GroupID: ptr(int64(7))}, []string{"tags", "folder", "groups"}},
		{"limits", Patch{TrafficLimit: ptr(int64(1 << 40)), DeviceLimit: ptr(int64(9))}, []string{"traffic_limit", "device_limit"}},
		{"the term", Patch{ExpiresAt: ptr(now.Add(90 * 24 * time.Hour))}, []string{"expires_at"}},
		{"the term is over", Patch{ExpiresAt: ptr(now.Add(-time.Hour))}, []string{"state", "expires_at"}},
		{"extended", Patch{Extend: &Extension{Days: 30}}, []string{"state", "expires_at"}},
	}
	for _, s := range steps {
		evs := newEvents(t, st, func() error { _, err := users.Update(ctx, u.ID, s.p); return err })
		if s.want == nil {
			if len(evs) != 0 {
				t.Errorf("%s: told %s", s.name, evs[0].Data)
			}
			continue
		}
		if len(evs) != 1 || evs[0].Type != events.UserUpdated || evs[0].UserID.Int64 != u.ID || evs[0].TgID.Int64 != 555 {
			t.Fatalf("%s: %+v", s.name, evs)
		}
		if got := dataAs[events.Updated](t, evs[0]); !slices.Equal(got.Changed, s.want) || got.By != "admin" {
			t.Errorf("%s: %+v, want %v", s.name, got, s.want)
		}
	}
}

// The end of a wait has an event of its own, which tells the term: user.updated then tells the
// rest alone. The clock of one that waits moves on untold, and so does a new traffic period.
func TestUserUpdatedLeavesWhatIsTold(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, users, _ := setup(t, &now)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	u, err := users.Create(ctx, CreateInput{Name: "a", TariffID: tariffs[1].ID, StartsOnConnect: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if evs := newEvents(t, st, func() error {
		if n, err := users.SlideWaiting(ctx); err != nil || n != 1 {
			t.Fatalf("%d wait, %v", n, err)
		}
		if _, err := users.Bulk(ctx, []int64{u.ID}, BulkReset, BulkOpt{}); err != nil {
			return err
		}
		_, err := users.ResetTraffic(ctx, u.ID)
		return err
	}); len(evs) != 0 {
		t.Fatalf("told %v", typesOf(evs))
	}
	evs := newEvents(t, st, func() error {
		_, err := users.Update(ctx, u.ID, Patch{ExpiresAt: ptr(now.Add(60 * 24 * time.Hour)), Tags: &[]string{"x"}})
		return err
	})
	if !slices.Equal(typesOf(evs), []string{events.UserStarted, events.UserUpdated}) {
		t.Fatalf("told %v", typesOf(evs))
	}
	if got := dataAs[events.Updated](t, evs[1]); !slices.Equal(got.Changed, []string{"tags"}) || got.By != "panel" {
		t.Fatalf("told %+v", got)
	}
}

// A bulk action tells of everyone it changed by one statement, in the order of their ids, and of
// nobody it left as they were.
func TestBulkTellsByOneStatement(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, _, ch := setup(t, &now)
	ctx := action.With(context.Background(), action.Call{Actor: action.Addon})
	const many = 5000
	mustExec(t, st, `INSERT INTO users (id, name, sub_token, status, period_start, created_at, updated_at)
		SELECT 1000 + n, 'u' || n, 't' || n, CASE WHEN n = 1 THEN 'disabled' ELSE 'active' END, 1, 1, 1 FROM generate_series(1, $1::BIGINT) n`, many)
	inserts := 0
	counting, err := storetest.WithFault(ctx, st, func(query string) error {
		if strings.HasPrefix(query, "-- name: AddAddonEvent") {
			inserts++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer counting.Close()
	clock := func() time.Time { return now }
	users := NewUsers(counting, NewPool(counting, clock), ch, clock)
	ids := make([]int64, many)
	for i := range ids {
		ids[i] = int64(1000 + many - i)
	}
	if n, err := users.Bulk(ctx, ids, BulkDisable, BulkOpt{}); err != nil || n != many {
		t.Fatalf("%d changed, %v", n, err)
	}
	rows, err := st.Q.ListAddonEvents(ctx, db.ListAddonEventsParams{Types: []string{events.UserUpdated}, Lim: many + 1})
	if err != nil {
		t.Fatal(err)
	}
	if inserts != 1 || len(rows) != many-1 {
		t.Fatalf("%d events by %d statements", len(rows), inserts)
	}
	for i, e := range rows {
		if e.UserID.Int64 != int64(1002+i) || e.Data != `{"changed":["state"],"by":"addon"}` {
			t.Fatalf("event %d: %+v", i, e)
		}
	}
	for _, act := range []string{BulkHide, BulkDelete} {
		if _, err := users.Bulk(ctx, ids[:3], act, BulkOpt{}); err != nil || inserts != 1 {
			t.Fatalf("%s: %d statements, %v", act, inserts, err)
		}
	}
}

// The users a tariff is applied to are told of what it changed of them.
func TestTariffAppliedIsTold(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, users, _ := setup(t, &now)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	var made []db.User
	for _, name := range []string{"own", "same"} {
		u, err := users.Create(ctx, CreateInput{Name: name, TariffID: tariffs[1].ID})
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, u)
	}
	if _, err := users.Update(ctx, made[0].ID, Patch{DeviceLimit: ptr(int64(77)), TrafficLimit: ptr(int64(1 << 41))}); err != nil {
		t.Fatal(err)
	}
	evs := newEvents(t, st, func() error {
		_, err := users.ApplyTariffToAll(ctx, tariffs[1].ID, TariffParts{Traffic: true, Devices: true, Groups: true})
		return err
	})
	if len(evs) != 1 || evs[0].UserID.Int64 != made[0].ID {
		t.Fatalf("told %+v", evs)
	}
	if got := dataAs[events.Updated](t, evs[0]); !slices.Equal(got.Changed, []string{"traffic_limit", "device_limit"}) {
		t.Fatalf("told %+v", got)
	}
}

// A new link is told once, with who asked for it and never the link.
func TestReissuedEvent(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, users, _ := setup(t, &now)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	u, err := users.Create(ctx, CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	addon := action.With(ctx, action.Call{Actor: action.Addon})
	for want, reissue := range map[string]func() (db.User, error){
		"admin":      func() (db.User, error) { return users.Reissue(ctx, u.ID) },
		"addon":      func() (db.User, error) { return users.Reissue(addon, u.ID) },
		"subscriber": func() (db.User, error) { return users.ReissueByOwner(ctx, u.ID, "bot") },
	} {
		evs := newEvents(t, st, func() error { _, err := reissue(); return err })
		if len(evs) != 1 || evs[0].Type != events.UserReissued || evs[0].UserID.Int64 != u.ID || evs[0].Data != `{"by":"`+want+`"}` {
			t.Errorf("%s: %+v", want, evs)
		}
	}
	if evs := newEvents(t, st, func() error {
		if _, err := users.ReissueByOwner(ctx, u.ID, "bot"); !errors.Is(err, ErrReissueCooldown) {
			t.Fatalf("a second one: %v", err)
		}
		return nil
	}); len(evs) != 0 {
		t.Fatalf("a refused one told %v", typesOf(evs))
	}
}

// A link is told with the way it came and the owner before; one that changes nothing or is
// refused is not.
func TestAccountLinkedEvent(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, users, _ := setup(t, &now)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	u, err := users.Create(ctx, CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	link := func(tg int64, keep bool, via string) error {
		return st.TxRC(ctx, func(q *db.Queries) error {
			return LinkTg(ctx, q, tg, u.ID, 5, now, func(int64) bool { return keep }, via)
		})
	}
	for _, c := range []struct {
		name string
		tg   int64
		keep bool
		via  string
		err  error
		want string // "": nothing is told
	}{
		{"the first", 100, true, events.LinkedByLink, nil, `{"via":"link"}`},
		{"again", 100, true, events.LinkedByLink, nil, ""},
		{"taken", 200, true, events.LinkedByLink, ErrLinkTaken, ""},
		{"let go", 200, false, events.LinkedByTransfer, nil, `{"via":"transfer","from_tg_id":100}`},
	} {
		evs := newEvents(t, st, func() error {
			if err := link(c.tg, c.keep, c.via); !errors.Is(err, c.err) {
				return err
			}
			return nil
		})
		if c.want == "" {
			if len(evs) != 0 {
				t.Errorf("%s: told %s", c.name, evs[0].Data)
			}
			continue
		}
		if len(evs) != 1 || evs[0].Type != events.AccountLinked || evs[0].UserID.Int64 != u.ID || evs[0].TgID.Int64 != c.tg || evs[0].Data != c.want {
			t.Errorf("%s: %+v", c.name, evs)
		}
	}
}

// An inbound's change is told by names alone: no port, name or key of it is in the feed.
func TestInboundChangedEvent(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	hub := events.NewHub()
	s.SetEvents(hub)
	ctx := context.Background()
	admin := action.With(ctx, action.Call{Actor: action.Admin})
	x := find(t, s, 1, "vless-vision")
	for _, c := range []struct {
		name string
		ctx  context.Context
		p    InboundPatch
		want string
	}{
		{"nothing", ctx, InboundPatch{Enabled: ptr(x.Enabled != 0), Port: &x.Port, Config: &x.Config}, ""},
		{"the panel moves the port", ctx, InboundPatch{Port: ptr("24443")}, `"changed":["port"],"by":"panel"`},
		{"the panel moves the site", ctx, InboundPatch{Dest: ptr("203.0.113.20:443"), ServerName: ptr("www.example.org")}, `"changed":["dest","sni","config"],"by":"panel"`},
		{"the admin", admin, InboundPatch{Enabled: ptr(false), DisplayName: ptr("Shown"), Tags: &[]string{"t"}}, `"changed":["enabled","tags","display_name"],"by":"admin"`},
	} {
		woken := hub.Wait()
		evs := newEvents(t, st, func() error { _, _, err := s.Update(c.ctx, x.ID, c.p); return err })
		if c.want == "" {
			if len(evs) != 0 {
				t.Errorf("%s: told %s", c.name, evs[0].Data)
			}
			continue
		}
		if len(evs) != 1 || evs[0].Type != events.InboundChanged || evs[0].UserID.Valid || evs[0].Data != `{"inbound_id":`+jsonID(x.ID)+`,"node_id":1,`+c.want+`}` {
			t.Errorf("%s: %+v", c.name, evs)
		}
		select {
		case <-woken:
		default:
			t.Errorf("%s: a waiting reader is not woken", c.name)
		}
	}
}

func jsonID(id int64) string {
	raw, _ := json.Marshal(id)
	return string(raw)
}
