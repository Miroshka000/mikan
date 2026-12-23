package v3store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store"
)

type nopChanges struct{}

func (nopChanges) PoliciesChanged() {}
func (nopChanges) SlotsChanged()    {}

var segmentNow = time.Unix(1_800_000_000, 0)

// addSubscriptions makes two subscriptions of the seeded tariffs: the first tagged vip in a
// folder and a group, linked to tg 42, the second plain and disabled. Their ids and the first
// one's tariff, folder and group come back.
func addSubscriptions(t *testing.T, st *store.Store) (first, second, tariff, folder, group int64) {
	t.Helper()
	ctx := context.Background()
	clock := func() time.Time { return segmentNow }
	if err := domain.Seed(ctx, st, segmentNow); err != nil {
		t.Fatal(err)
	}
	users := domain.NewUsers(st, domain.NewPool(st, clock), nopChanges{}, clock)
	tariffs, err := st.Q.ListTariffs(ctx)
	if err != nil || len(tariffs) < 2 {
		t.Fatalf("tariffs %v: %v", tariffs, err)
	}
	a, err := users.Create(ctx, domain.CreateInput{Name: "a", Tags: []string{"vip", "eu"}, TariffID: tariffs[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	b, err := users.Create(ctx, domain.CreateInput{Name: "b", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRowContext(ctx, `INSERT INTO user_folders (name, created_at) VALUES ('f', 1) RETURNING id`).Scan(&folder); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRowContext(ctx, `INSERT INTO user_groups (name, created_at) VALUES ('g', 1) RETURNING id`).Scan(&group); err != nil {
		t.Fatal(err)
	}
	exec(t, st, `UPDATE users SET folder_id = $1 WHERE id = $2`, folder, a.ID)
	exec(t, st, `INSERT INTO user_group_members (user_id, group_id) VALUES ($1, $2)`, a.ID, group)
	exec(t, st, `INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, 42, 1)`, a.ID)
	exec(t, st, `UPDATE users SET status = 'disabled' WHERE id = $1`, b.ID)
	return a.ID, b.ID, tariffs[0].ID, folder, group
}

func TestSubscriptionOwner(t *testing.T) {
	st := openStore(t)
	first, second, _, _, _ := addSubscriptions(t, st)
	subs := NewSubscriptions(st.Q, func() time.Time { return segmentNow })
	ctx := context.Background()
	if tg, err := subs.OwnerOf(ctx, first); err != nil || tg != 42 {
		t.Fatalf("owner of the linked one = %d, %v", tg, err)
	}
	for _, id := range []int64{second, 1 << 40} {
		if _, err := subs.OwnerOf(ctx, id); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("owner of %d: err = %v, want ErrNotFound", id, err)
		}
	}
}

// Every list of a segment narrows; an empty segment holds every existing subscription and an
// account by any of its subscriptions; nothing that does not exist is ever in one.
func TestSubscriptionInSegment(t *testing.T) {
	st := openStore(t)
	first, second, tariff, folder, group := addSubscriptions(t, st)
	subs := NewSubscriptions(st.Q, func() time.Time { return segmentNow })
	for _, iid := range []string{"one", "two", "gone"} {
		addInstall(t, st, iid, 3)
	}
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = 1 WHERE iid = 'gone'`)
	exec(t, st, `INSERT INTO addon_annotations (iid, user_id, key, value, updated_at)
		VALUES ('one', $1, 'vip', '1', 1), ('one', $1, 'level', '3', 1), ('two', $1, 'tier', 'gold', 1), ('gone', $1, 'old', '1', 1)`, first)
	carrying := func(names ...string) v3auth.Segment {
		seg := v3auth.Segment{Annotations: map[string]string{}}
		for _, n := range names {
			name, value, _ := strings.Cut(n, "=")
			seg.Annotations[name] = value
		}
		return seg
	}
	if in, err := subs.InSegment(context.Background(), "gone", v3auth.ResourceUser, first, carrying("x.acme.old=1")); err != nil || in {
		t.Errorf("an annotation of a removed addon, by its own segment: %v, %v", in, err)
	}
	cases := []struct {
		name string
		kind string
		id   int64
		seg  v3auth.Segment
		want bool
	}{
		{"empty segment", v3auth.ResourceUser, second, v3auth.Segment{}, true},
		{"tariff", v3auth.ResourceUser, first, v3auth.Segment{Tariffs: []int64{tariff}}, true},
		{"other tariff", v3auth.ResourceUser, second, v3auth.Segment{Tariffs: []int64{tariff}}, false},
		{"folder", v3auth.ResourceUser, first, v3auth.Segment{Folders: []int64{folder}}, true},
		{"no folder", v3auth.ResourceUser, second, v3auth.Segment{Folders: []int64{folder}}, false},
		{"group", v3auth.ResourceUser, first, v3auth.Segment{Groups: []int64{group}}, true},
		{"other group", v3auth.ResourceUser, first, v3auth.Segment{Groups: []int64{group + 1}}, false},
		{"one of the tags", v3auth.ResourceUser, first, v3auth.Segment{Tags: []string{"vip", "us"}}, true},
		{"no tag", v3auth.ResourceUser, second, v3auth.Segment{Tags: []string{"vip"}}, false},
		{"disabled", v3auth.ResourceUser, second, v3auth.Segment{States: []string{"disabled"}}, true},
		{"not active", v3auth.ResourceUser, second, v3auth.Segment{States: []string{"active", "expiring"}}, false},
		{"every list holds", v3auth.ResourceUser, first, v3auth.Segment{Tariffs: []int64{tariff}, Tags: []string{"eu"}, Folders: []int64{folder}}, true},
		{"one list fails", v3auth.ResourceUser, first, v3auth.Segment{Tariffs: []int64{tariff}, Tags: []string{"us"}}, false},
		{"its own annotations", v3auth.ResourceUser, first, carrying("x.acme.vip=1", "x.acme.level=3"), true},
		{"an annotation of another addon of the publisher", v3auth.ResourceUser, first, carrying("x.acme.tier=gold"), false},
		{"one annotation of the two", v3auth.ResourceUser, first, carrying("x.acme.vip=1", "x.acme.level=4"), false},
		{"another publisher's annotation", v3auth.ResourceUser, first, carrying("x.other.vip=1"), false},
		{"annotations of another subscription", v3auth.ResourceUser, second, carrying("x.acme.vip=1"), false},
		{"account by an annotation", v3auth.ResourceAccount, 42, carrying("x.acme.vip=1"), true},
		{"account by its subscription", v3auth.ResourceAccount, 42, v3auth.Segment{Tags: []string{"vip"}}, true},
		{"account out of it", v3auth.ResourceAccount, 42, v3auth.Segment{States: []string{"disabled"}}, false},
		{"account without subscriptions", v3auth.ResourceAccount, 43, v3auth.Segment{}, false},
		{"missing subscription", v3auth.ResourceUser, 1 << 40, v3auth.Segment{}, false},
		{"another kind", v3auth.ResourceNode, first, v3auth.Segment{}, false},
	}
	for _, c := range cases {
		in, err := subs.InSegment(context.Background(), "one", c.kind, c.id, c.seg)
		if err != nil || in != c.want {
			t.Errorf("%s: %v, %v; want %v", c.name, in, err, c.want)
		}
	}
}

func TestHostTableKeepsTheEpochBefore(t *testing.T) {
	host := NewHostTable()
	host.Run("a", HostRuntime{Epoch: 1, Addr: bridgeAddr}, "b1", "t1")
	host.Run("a", HostRuntime{Epoch: 2, Addr: bridgeAddr}, "b2", "t2")
	host.Run("other", HostRuntime{Epoch: 1, Addr: bridgeAddr}, "o1", "")
	if c, ok := host.Bootstrap("b1"); !ok || c.Epoch != 1 {
		t.Fatalf("the epoch before is gone: %+v %v", c, ok)
	}
	host.Run("a", HostRuntime{Epoch: 3, Addr: bridgeAddr}, "b3", "t3")
	if _, ok := host.Bootstrap("b1"); ok {
		t.Fatal("a bootstrap two epochs old is kept")
	}
	if _, ok := host.BotToken("t1"); ok {
		t.Fatal("a bot token two epochs old is kept")
	}
	if c, ok := host.BotToken("t2"); !ok || c.IID != "a" || c.Epoch != 2 {
		t.Fatalf("bot token of the epoch before: %+v %v", c, ok)
	}
	if rt, ok := host.Runtime("a"); !ok || rt.Epoch != 3 {
		t.Fatalf("runtime %+v %v", rt, ok)
	}
	host.Stop("a")
	if _, ok := host.Runtime("a"); ok {
		t.Fatal("a stopped installation still runs")
	}
	if _, ok := host.Bootstrap("b3"); ok {
		t.Fatal("a stopped installation's bootstrap is kept")
	}
	if _, ok := host.Bootstrap("o1"); !ok {
		t.Fatal("stopping one installation dropped another's bootstrap")
	}
}
