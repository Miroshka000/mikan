package api

import (
	"context"
	"database/sql"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

// listWorld is a panel with users of every kind the list tells apart, many of them on the
// edges of their states: what the oracle test lists. The last folder and group hold nobody.
type listWorld struct {
	folders, groups []string // ids as the list's parameters take them
}

// seedListWorld fills st with users at now, the same users on every run.
func seedListWorld(t *testing.T, ctx context.Context, st *store.Store, now time.Time) listWorld {
	t.Helper()
	insert := func(query string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := st.DB.QueryRowContext(ctx, query+" RETURNING id", args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return id
	}
	var w listWorld
	var folders, groups []int64
	for i := range 3 {
		folders = append(folders, insert("INSERT INTO user_folders (name, created_at) VALUES ($1, 1)", "folder "+strconv.Itoa(i)))
		groups = append(groups, insert("INSERT INTO user_groups (name, created_at) VALUES ($1, 1)", "group "+strconv.Itoa(i)))
		w.folders = append(w.folders, strconv.FormatInt(folders[i], 10))
		w.groups = append(w.groups, strconv.FormatInt(groups[i], 10))
	}
	// Two tariffs with a group (the first two), one without, and users without a tariff.
	var tariffs []sql.NullInt64
	for i := range 3 {
		id := insert("INSERT INTO tariffs (name, duration_days, created_at) VALUES ($1, 30, 1)", "tariff "+strconv.Itoa(i))
		tariffs = append(tariffs, sql.NullInt64{Int64: id, Valid: true})
		if i < 2 {
			if _, err := st.DB.ExecContext(ctx, "INSERT INTO user_group_tariffs (tariff_id, group_id) VALUES ($1, $2)", id, groups[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
	tariffs = append(tariffs, sql.NullInt64{})
	pool := insert("INSERT INTO traffic_pools (name, created_at) VALUES ('pool', 1)")
	orderField := insert("INSERT INTO custom_fields (scope, key, label, kind, created_at) VALUES ('user', 'order_no', 'Order', 'text', 1)")
	phoneField := insert("INSERT INTO custom_fields (scope, key, label, kind, created_at) VALUES ('user', 'phone', 'Phone', 'text', 1)")

	T := now.Unix()
	at := func(s int64) sql.NullInt64 { return sql.NullInt64{Int64: s, Valid: true} }
	day := int64(24 * 60 * 60)
	expiries := []sql.NullInt64{{}, {}, at(T - 30*day), at(T - 1), at(T), at(T + 1), at(T + 2), at(T + 7*day - 1), at(T + 7*day),
		at(T + 7*day + 1), at(T + 30*day), at(model.MaxUnix + 1), at(math.MinInt64), at(math.MaxInt64)}
	traffic := []struct {
		limit    sql.NullInt64
		up, down int64
	}{{}, {}, {at(1000), 0, 0}, {at(1000), 500, 499}, {at(1000), 500, 500}, {at(1000), 1000, 1}, {at(0), 0, 0}}
	type grant struct {
		pool      bool
		remaining int64
		expires   sql.NullInt64
	}
	grants := [][]grant{nil, nil, {{remaining: 10}}, {{remaining: 10, expires: at(T + 1)}}, {{remaining: 10, expires: at(T)}},
		{{remaining: 0}}, {{pool: true, remaining: 10}}, {{remaining: 0}, {remaining: 5, expires: at(T + day)}}}
	names := []string{"Anna", "anna-bot", "ФЁДОР", "фёдор Петров", "Ёжик", "ΟΔΟΣ", "İSTANBUL", "Straße", "VIP Client", "a", "Ünïcödé", "ДРУГ", "Bob"}
	contacts := []string{"", "", "@Anna", "b@x", "+7 900 123", "ФЁД@MAIL.RU"}
	notes := []string{"", "", "VIP friend", "друг семьи", "x[y]", "<b>bold</b>"}
	tagChoices := []string{"vip", "Друг", "<b>", `a"b`, "ΣΊΣΥΦΟΣ"}
	orders := []string{"ORDER-42", "Заказ №7", "İzmir"}
	rng := rand.New(rand.NewPCG(5, 2))
	pick := func(n int) int { return rng.IntN(n) }
	for i := range 260 {
		var tags []string
		for _, tag := range tagChoices {
			if pick(4) == 0 {
				tags = append(tags, tag)
			}
		}
		rawTags, err := domain.EncodeTags(tags)
		if err != nil {
			t.Fatal(err)
		}
		status := "active"
		if pick(8) == 0 {
			status = "disabled"
		}
		tr := traffic[pick(len(traffic))]
		folder := sql.NullInt64{}
		if k := pick(4); k < 2 {
			folder = at(folders[k])
		}
		id := insert(`INSERT INTO users (name, contact, note, tags, status, tariff_id, traffic_limit, used_up, used_down, period_start,
			expires_at, sub_token, created_at, updated_at, source, hidden, folder_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 1, $10, $11, 1, 1, $12, $13, $14)`,
			names[pick(len(names))], contacts[pick(len(contacts))], notes[pick(len(notes))], rawTags, status, tariffs[pick(len(tariffs))],
			tr.limit, tr.up, tr.down, expiries[pick(len(expiries))], "token-"+strconv.Itoa(i), domain.UserOrigins[pick(len(domain.UserOrigins))],
			pick(4)/3, folder)
		if k := pick(5); k < 2 {
			if _, err := st.DB.ExecContext(ctx, "INSERT INTO user_group_members (user_id, group_id) VALUES ($1, $2)", id, groups[k]); err != nil {
				t.Fatal(err)
			}
		}
		for _, g := range grants[pick(len(grants))] {
			gp := sql.NullInt64{}
			if g.pool {
				gp = at(pool)
			}
			if _, err := st.DB.ExecContext(ctx, `INSERT INTO traffic_grants (user_id, pool_id, bytes, remaining, lifetime, expires_at, source, created_at)
				VALUES ($1, $2, 10, $3, 'used', $4, 'admin', 1)`, id, gp, g.remaining, g.expires); err != nil {
				t.Fatal(err)
			}
		}
		for field, values := range map[int64][]string{orderField: orders, phoneField: {"+7 900 000", "x"}} {
			if pick(3) == 0 {
				if _, err := st.DB.ExecContext(ctx, "INSERT INTO user_field_values (user_id, field_id, value) VALUES ($1, $2, $3)", id, field, values[pick(len(values))]); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return w
}

// listQueries are the searches the oracle tests run: letter cases Go and PostgreSQL could
// map apart, text across the fields, the tags' JSON, the own fields' values, a NUL.
var listQueries = []string{"", "a", "A", "anna", "ФЁД", "фёд", "Ё", "ё", "οδοσ", "ΟΔΟΣ", "ΣΊΣΥΦΟΣ", "istanbul", "İ", "i", "straße",
	"vip", "VIP", "друг", "a b", "a @", "[", `"`, `\u003c`, "<b>", "order-42", "заказ", "№7", "izm", "\x00", "a\x00", "  anna  ", "zzz"}

// The list does in PostgreSQL what it did in Go (listOracle): for every filter the same
// users in the same order, the same total, and on the first page the same counts; a later
// page counts nothing. A bulk action by filter takes the users the list shows. The users sit
// on the edges of their states, the clock between two seconds and then on one.
func TestUserListMatchesTheOracle(t *testing.T) {
	now := time.Unix(1_800_000_000, 500_000_000)
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	w := seedListWorld(t, ctx, st, now)

	states := []string{"", "all", "active", "expiring", "limited", "expired", "disabled", "attention"}
	folders := append([]string{"", "all", "none", "999999"}, w.folders...)
	groups := append([]string{"", "all", "none", "999999"}, w.groups...)
	sources := append([]string{"", "all"}, domain.UserOrigins...)
	hiddens := []string{"", "show", "hide", "only"}
	queries := listQueries
	var filters []userFilterIn
	for _, q := range queries {
		for _, s := range states {
			filters = append(filters, userFilterIn{State: s, Query: q})
		}
	}
	rng := rand.New(rand.NewPCG(7, 11))
	pickOf := func(of []string) string { return of[rng.IntN(len(of))] }
	for range 300 {
		q := ""
		if rng.IntN(3) == 0 {
			q = pickOf(queries)
		}
		filters = append(filters, userFilterIn{State: pickOf(states), Query: q, Folder: pickOf(folders), Group: pickOf(groups), Source: pickOf(sources), Hidden: pickOf(hiddens)})
	}

	check := func(o listOracle, in userFilterIn, limit, offset int) {
		t.Helper()
		f, err := newUserFilter(ctx, "query.", in)
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		got, err := h.listUsers(ctx, &listUsersInput{State: in.State, Query: in.Query, Folder: in.Folder, Group: in.Group,
			Source: in.Source, Hidden: in.Hidden, Limit: limit, Offset: offset})
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		wantIDs, wantStates, want := o.list(f, limit, offset)
		var gotIDs []int64
		var gotStates []string
		for _, u := range got.Body.Items {
			gotIDs, gotStates = append(gotIDs, u.ID), append(gotStates, u.State)
		}
		if !slices.Equal(gotIDs, wantIDs) || !slices.Equal(gotStates, wantStates) {
			t.Errorf("%+v page %d+%d: %v %v, the oracle %v %v", in, offset, limit, gotIDs, gotStates, wantIDs, wantStates)
		}
		if offset > 0 {
			// The counts are the first page's alone.
			want.Body.Counts, want.Body.UsersTotal, want.Body.HiddenTotal = UserCounts{}, 0, 0
			want.Body.FolderCounts, want.Body.GroupCounts, want.Body.SourceCounts = map[string]int{}, map[string]int{}, map[string]int{}
		}
		got.Body.Items = nil
		if !reflect.DeepEqual(got.Body, want.Body) {
			t.Errorf("%+v page %d+%d:\n  list   %+v\n  oracle %+v", in, offset, limit, got.Body, want.Body)
		}
	}
	run := func(filters []userFilterIn) {
		t.Helper()
		o := loadListOracle(t, ctx, st.Q, now)
		for _, in := range filters {
			check(o, in, 500, 0)
			f, _ := newUserFilter(ctx, "query.", in)
			ids, err := h.matchingIDs(ctx, f, math.MaxInt32)
			if err != nil {
				t.Fatal(err)
			}
			if want := o.matching(f); !slices.Equal(slices.Sorted(slices.Values(ids)), slices.Sorted(slices.Values(want))) {
				t.Errorf("%+v: a bulk action takes %v, the list shows %v", in, ids, want)
			}
		}
		// Pages: each the list's next part with the total, the pages past the end empty.
		paged := []userFilterIn{{}, {State: "attention"}, {Query: "a"}, {State: "active", Hidden: "hide"},
			{Folder: "none", Source: domain.UserFromBot}, {Group: w.groups[0], Query: "о"}}
		for _, in := range append(paged, filters[len(filters)-4:]...) {
			f, _ := newUserFilter(ctx, "query.", in)
			total := len(o.matching(f))
			for _, limit := range []int{1, 7, 50} {
				for offset := 0; offset < min(total, 8*limit); offset += limit {
					check(o, in, limit, offset)
				}
				check(o, in, limit, total)
				check(o, in, limit, total+limit)
			}
		}
		check(o, userFilterIn{}, 3, 1_000_000)
	}
	run(filters)
	if t.Failed() {
		return
	}
	// On a whole second the edges move: what ended at the second before is past.
	now = time.Unix(1_800_000_001, 0)
	run(filters[:len(queries)*len(states)])
}

// An addon's search is the list's own, over the fields its grant opens alone: the tags, and
// the names with pii (the oracle's searched); never contact, note or the own fields.
func TestUserListAddonSearchMatchesTheOracle(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	h.d.AddonGate = &AddonGate{Handles: v3store.NewHandles(st.Q)}
	ctx := context.Background()
	for _, query := range []string{ // the installation of addonCtx
		`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (encode(sha256('{}'), 'hex'), '{}', 'local/shop', '1.2.0', 1)`,
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT 'i-1', ref, 'local', 3, version, 'sha256:build', sha256, 'local', 'running', 1, 1 FROM addon_manifests`,
	} {
		if _, err := st.DB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	seedListWorld(t, ctx, st, now)
	o := loadListOracle(t, ctx, st.Q, now)
	for name, caller := range map[string]context.Context{"without pii": addonCtx(false, scopeUsersRead), "with pii": addonCtx(true)} {
		for _, q := range listQueries {
			f, err := newUserFilter(caller, "query.", userFilterIn{Query: q})
			if err != nil {
				t.Fatalf("%s q=%q: %v", name, q, err)
			}
			got, err := h.listUsers(caller, &listUsersInput{Query: q, Limit: 500})
			if err != nil {
				t.Fatalf("%s q=%q: %v", name, q, err)
			}
			var ids []int64
			for _, u := range got.Body.Items {
				ids = append(ids, u.ID)
			}
			if want := o.matching(f); !slices.Equal(ids, want) || got.Body.Total != len(want) {
				t.Errorf("%s q=%q: %v (total %d), the oracle %v", name, q, ids, got.Body.Total, want)
			}
		}
	}
}

func TestUserListSorting(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	insert := func(name string, createdAt, usedUp, usedDown int64, expires sql.NullInt64, token string) int64 {
		var id int64
		if err := st.DB.QueryRowContext(ctx, `INSERT INTO users (name, status, used_up, used_down, period_start, expires_at, sub_token, created_at, updated_at, source)
			VALUES ($1, 'active', $2, $3, 1, $4, $5, $6, $6, 'admin') RETURNING id`,
			name, usedUp, usedDown, expires, token, createdAt).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	t1 := insert("charlie", 100, 10, 5, sql.NullInt64{Int64: now.Unix() + 300, Valid: true}, "tok-1")
	t2 := insert("Alpha", 300, 50, 50, sql.NullInt64{}, "tok-2")
	t3 := insert("bravo", 200, 20, 10, sql.NullInt64{Int64: now.Unix() + 100, Valid: true}, "tok-3")
	t4 := insert("delta", 200, 20, 10, sql.NullInt64{Int64: now.Unix() + 200, Valid: true}, "tok-4")

	listIDs := func(caller context.Context, sort, order string) []int64 {
		t.Helper()
		res, err := h.listUsers(caller, &listUsersInput{Sort: sort, Order: order, Limit: 10})
		if err != nil {
			t.Fatalf("sort=%s order=%s: %v", sort, order, err)
		}
		out := make([]int64, len(res.Body.Items))
		for i, u := range res.Body.Items {
			out[i] = u.ID
		}
		return out
	}

	cases := []struct {
		sort, order string
		want        []int64
	}{
		{"created", "desc", []int64{t4, t3, t2, t1}}, // default uses users.id DESC
		{"created", "asc", []int64{t1, t2, t3, t4}},
		{"traffic", "desc", []int64{t2, t4, t3, t1}},
		{"traffic", "asc", []int64{t1, t3, t4, t2}},
		{"expiry", "asc", []int64{t3, t4, t1, t2}},  // NULLS LAST
		{"expiry", "desc", []int64{t1, t4, t3, t2}}, // NULLS LAST
		{"name", "asc", []int64{t2, t3, t1, t4}},
		{"name", "desc", []int64{t4, t1, t3, t2}},
	}
	for _, tc := range cases {
		if got := listIDs(ctx, tc.sort, tc.order); !slices.Equal(got, tc.want) {
			t.Errorf("sort=%s order=%s: got %v, want %v", tc.sort, tc.order, got, tc.want)
		}
	}
	// The order would tell an operator who may not see the subscribers their names.
	blind := withSupportGrant(ctx, db.SupportGrant{Level: support.LevelChange})
	if got := listIDs(blind, "name", "asc"); !slices.Equal(got, []int64{t1, t2, t3, t4}) {
		t.Errorf("by the name for an operator without the subscribers: %v, want them as created", got)
	}
}

// recordingDB remembers the statement a db.Queries over it ran last, with its arguments.
type recordingDB struct {
	db.DBTX
	query string
	args  []any
}

func (r *recordingDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	r.query, r.args = query, args
	return r.DBTX.QueryContext(ctx, query, args...)
}

func (r *recordingDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	r.query, r.args = query, args
	return r.DBTX.QueryRowContext(ctx, query, args...)
}

// The list's first page without a filter reads its own users off the primary key, newest
// first, and stops: it neither reads nor sorts the rest. No query of the list looks the
// grants or the fields up per user: a subquery there is costed as if it ran for every user,
// and PostgreSQL compiles (JIT) a query that costly for longer than it runs. The scans that
// read a table whole and the sorts are off: a plan has them only when nothing else can do.
func TestUserListQueryPlans(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	_, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	conn, err := st.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "SET enable_seqscan = off; SET enable_bitmapscan = off; SET enable_sort = off"); err != nil {
		t.Fatal(err)
	}
	rec := &recordingDB{DBTX: conn}
	q := db.New(rec)
	plan := func() string {
		t.Helper()
		rows, err := conn.QueryContext(ctx, "EXPLAIN "+rec.query, rec.args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(lines, "\n")
	}

	plain, err := newUserFilter(ctx, "query.", userFilterIn{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.ListUserIDsMatching(ctx, plain.pageArgs(now, 100, 0)); err != nil {
		t.Fatal(err)
	}
	if p := plan(); !strings.Contains(p, "Backward using users_pkey") || strings.Contains(p, "Sort") {
		t.Errorf("the first page reads all users:\n%s", p)
	}

	full, err := newUserFilter(ctx, "query.", userFilterIn{State: stateAttention, Query: "anna", Folder: "none", Group: "7", Source: domain.UserFromBot, Hidden: "hide"})
	if err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() error{
		"page":  func() error { _, err := q.ListUserIDsMatching(ctx, full.pageArgs(now, 100, 0)); return err },
		"count": func() error { _, err := q.CountUsersMatching(ctx, full.matchArgs(now)); return err },
		"facets": func() error {
			_, err := q.CountUserFacets(ctx, db.CountUserFacetsParams{Now: now.Unix(), ExpiringWithin: domain.ExpiringWithin})
			return err
		},
	} {
		if err := run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p := plan(); strings.Contains(p, "SubPlan") {
			t.Errorf("%s looks up per user:\n%s", name, p)
		}
	}
}
