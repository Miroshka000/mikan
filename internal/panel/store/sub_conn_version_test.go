package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// execAll runs queries on s, each on its own.
func execAll(ctx context.Context, t *testing.T, s *Store, queries ...string) {
	t.Helper()
	for _, q := range queries {
		if _, err := s.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// connCount is the count of the own changes of the client of token (migration 0100).
func connCount(t *testing.T, s *Store, token string) int64 {
	t.Helper()
	row, err := s.Q.GetSubConnUser(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	return row.Conn
}

// The connections' version (migration 0090) moves with what the clients connect to, whoever
// writes it, and stays with what they do not: a name, a tag, a switch of the automatic moves,
// a node's traffic, a setting that is not an address or a TLS default, one client's own access
// (its count moves instead: TestSubConnUsersCountTheClientsChanges).
func TestSubConnVersionMovesWithTheConnections(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	last, err := s.Q.GetSubConnVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		sql   string
		moves bool
	}{
		// Nodes and inbounds that come and go.
		{"INSERT INTO nodes(id,name,address,created_at,updated_at) VALUES(7,'n','198.51.100.7:40000',1,1)", true},
		{"INSERT INTO nodes(id,name,address,created_at,updated_at) VALUES(8,'m','198.51.100.9:40000',1,1)", true},
		{"INSERT INTO inbounds(id,node_id,name,preset,port,config,created_at,updated_at) VALUES(71,7,'in','custom','443','type: vless',1,1)", true},
		{"INSERT INTO traffic_pools(id,name,created_at) VALUES(5,'video',1)", false},
		{"INSERT INTO user_groups(id,name,created_at) VALUES(6,'friends',1)", false},

		// An inbound: what a client connects to moves it, row by row.
		{"UPDATE inbounds SET port = '8443' WHERE id = 71", true},
		{"UPDATE inbounds SET port = '8443' WHERE id = 71", false},
		{"UPDATE inbounds SET config = 'type: trojan' WHERE id = 71", true},
		{"UPDATE inbounds SET preset = 'vless_reality_vision' WHERE id = 71", true},
		{"UPDATE inbounds SET enabled = 0 WHERE id = 71", true},
		{"UPDATE inbounds SET enabled = 1 WHERE id = 71", true},
		{"UPDATE inbounds SET node_id = 8 WHERE id = 71", true},
		{"UPDATE inbounds SET pool_id = 5 WHERE id = 71", true},
		{"UPDATE inbounds SET listen = '127.0.0.2' WHERE id = 71", true},
		// ...and what it does not leaves it.
		{"UPDATE inbounds SET display_name = 'Fast', name = 'in2', tags = '[\"a\"]', updated_at = 2 WHERE id = 71", false},
		{"UPDATE inbounds SET auto_port = 0, auto_sni = 0, no_auto = 1 WHERE id = 71", false},
		{"UPDATE inbounds SET outbound = 'warp', exit_node_id = 7 WHERE id = 71", false},

		// The addresses for clients and a group's own addresses, statement by statement.
		{"INSERT INTO inbound_hosts(inbound_id,position,address) VALUES(71,1,'cdn.example.com')", true},
		{"UPDATE inbound_hosts SET address = 'cdn2.example.com' WHERE inbound_id = 71", true},
		{"DELETE FROM inbound_hosts WHERE inbound_id = 71", true},
		{"INSERT INTO user_group_hosts(group_id,inbound_id,address) VALUES(6,71,'friends.example.com')", true},
		{"UPDATE user_group_hosts SET sni = 'friends.example.com' WHERE group_id = 6", true},
		{"DELETE FROM user_group_hosts WHERE group_id = 6", true},

		// A node: its address, names for clients, switch and SNI routing move it.
		{"UPDATE nodes SET address = '198.51.100.8:40000' WHERE id = 7", true},
		{"UPDATE nodes SET public_host = '203.0.113.8' WHERE id = 7", true},
		{"UPDATE nodes SET domain = 'nl.example.com' WHERE id = 7", true},
		{"UPDATE nodes SET enabled = 0 WHERE id = 7", true},
		{"UPDATE nodes SET sni_router = 1 WHERE id = 7", true},
		{"UPDATE nodes SET sni_by_key = 1 WHERE id = 7", true},
		// ...its name, place, tags, traffic, fair share and front page do not, nor the pin of its
		// API, which no client sees (the pins of its links are in no row: subsrc moves it for them).
		{"UPDATE nodes SET name = 'nl', sort = 3, tags = '[\"eu\"]', updated_at = 2 WHERE id = 7", false},
		{"UPDATE nodes SET total_up = total_up + 100, total_down = total_down + 100 WHERE id = 7", false},
		{"UPDATE nodes SET fair_share = 1, front_page = 'cats' WHERE id = 7", false},
		{"UPDATE nodes SET cert_sha256 = 'ab12' WHERE id = 7", false},

		// The panel's own address and the clients' TLS defaults, by value.
		{"INSERT INTO settings(key,value) VALUES('domain','\"vpn.example.com\"') ON CONFLICT (key) DO UPDATE SET value = excluded.value", true},
		{"INSERT INTO settings(key,value) VALUES('domain','\"vpn.example.com\"') ON CONFLICT (key) DO UPDATE SET value = excluded.value", false},
		{"INSERT INTO settings(key,value) VALUES('public_host','\"203.0.113.10\"') ON CONFLICT (key) DO UPDATE SET value = excluded.value", true},
		{"INSERT INTO settings(key,value) VALUES('client_fingerprint','\"chrome\"') ON CONFLICT (key) DO UPDATE SET value = excluded.value", true},
		{"INSERT INTO settings(key,value) VALUES('tls_fragment','\"record\"') ON CONFLICT (key) DO UPDATE SET value = excluded.value", true},
		{"UPDATE settings SET value = '\"tcp\"' WHERE key = 'tls_fragment'", true},
		{"INSERT INTO settings(key,value) VALUES('brand','\"Mikan\"') ON CONFLICT (key) DO UPDATE SET value = excluded.value", false},
		{"INSERT INTO settings(key,value) VALUES('sub_update_hours','2') ON CONFLICT (key) DO UPDATE SET value = excluded.value", false},
		{"DELETE FROM settings WHERE key = 'brand'", false},
		{"DELETE FROM settings WHERE key = 'domain'", true},

		// The servers a tariff or a group of clients chooses and the group of a tariff's clients,
		// row by row: a statement that changes none, or a name, moves nothing.
		{"INSERT INTO tariffs(id,name,duration_days,created_at) VALUES(9,'t',30,1)", false},
		{"UPDATE tariffs SET chosen_servers = 1 WHERE id = 9", true},
		{"UPDATE tariffs SET chosen_servers = 1, name = 't2', price_rub = 100, sort = 4 WHERE id = 9", false},
		{"INSERT INTO tariff_nodes(tariff_id,node_id) VALUES(9,7)", true},
		{"INSERT INTO tariff_inbounds(tariff_id,inbound_id) VALUES(9,71)", true},
		{"DELETE FROM tariff_nodes WHERE tariff_id = 9 AND node_id = 8", false},
		{"DELETE FROM tariff_nodes WHERE tariff_id = 9", true},
		{"DELETE FROM tariff_inbounds WHERE tariff_id = 9", true},
		{"UPDATE user_groups SET chosen_servers = 1 WHERE id = 6", true},
		{"UPDATE user_groups SET name = 'pals', color = 'red', sort = 2 WHERE id = 6", false},
		{"INSERT INTO user_group_nodes(group_id,node_id) VALUES(6,7)", true},
		{"INSERT INTO user_group_inbounds(group_id,inbound_id) VALUES(6,71)", true},
		{"DELETE FROM user_group_inbounds WHERE group_id = 6", true},
		{"DELETE FROM user_group_nodes WHERE group_id = 6", true},
		{"INSERT INTO user_group_tariffs(tariff_id,group_id) VALUES(9,6) ON CONFLICT (tariff_id) DO UPDATE SET group_id = excluded.group_id", true},
		{"INSERT INTO user_group_tariffs(tariff_id,group_id) VALUES(9,6) ON CONFLICT (tariff_id) DO UPDATE SET group_id = excluded.group_id", false},
		{"DELETE FROM user_group_tariffs WHERE tariff_id = 9", true},
		// One client's own access counts for it alone.
		{"INSERT INTO users(id,name,period_start,sub_token,created_at,updated_at) VALUES(5,'u',1,'tok5',1,1)", false},
		{"UPDATE users SET tariff_id = 9, status = 'disabled', inbounds = '[71]', expires_at = 1 WHERE id = 5", false},
		{"INSERT INTO user_group_members(user_id,group_id) VALUES(5,6)", false},

		{"DELETE FROM inbounds WHERE id = 71", true},
		{"DELETE FROM nodes WHERE id = 8", true},
	} {
		if _, err := s.DB.ExecContext(ctx, c.sql); err != nil {
			t.Fatalf("%s: %v", c.sql, err)
		}
		now, err := s.Q.GetSubConnVersion(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if moved := now != last; moved != c.moves {
			t.Errorf("%s: moved %v (%d → %d), want %v", c.sql, moved, last, now, c.moves)
		}
		last = now
	}
}

// A restore brings back the backup's counter: the moves after it come past every number handed
// out before it, by the clock's milliseconds, a trigger's and the panel's own (BumpSubConnVersion)
// alike. Moves within one millisecond still count one by one.
func TestSubConnVersionNeverComesBack(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	clock := time.Now().UnixMilli()
	first, err := s.Q.GetSubConnVersion(ctx)
	if err != nil || first < clock-60_000 {
		t.Fatalf("the first version %d %v is not the clock's %d", first, err, clock)
	}
	handedOut, err := s.Q.BumpSubConnVersion(ctx)
	if err != nil || handedOut <= first {
		t.Fatalf("a move of the panel's own: %d → %d %v", first, handedOut, err)
	}
	// The backup's counter, as pg_restore loads it; a restore takes more than a millisecond.
	time.Sleep(5 * time.Millisecond)
	if _, err := s.DB.ExecContext(ctx, "UPDATE sub_conn_version SET version = 5 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('public_host','\"203.0.113.77\"') ON CONFLICT (key) DO UPDATE SET value = excluded.value"); err != nil {
		t.Fatal(err)
	}
	if now, err := s.Q.GetSubConnVersion(ctx); err != nil || now <= handedOut {
		t.Fatalf("after a restore a move came to %d %v, %d was handed out before", now, err, handedOut)
	}
	// Far ahead of the clock (many moves in a millisecond) the counter goes on one by one.
	ahead := time.Now().Add(time.Hour).UnixMilli()
	if _, err := s.DB.ExecContext(ctx, "UPDATE sub_conn_version SET version = $1 WHERE id = 1", ahead); err != nil {
		t.Fatal(err)
	}
	if now, err := s.Q.BumpSubConnVersion(ctx); err != nil || now != ahead+1 {
		t.Fatalf("ahead of the clock: %d %v, want %d", now, err, ahead+1)
	}
}

// A client's own count (migration 0100) grows with every change of what it alone may connect to,
// whoever writes it, and only then: not with its traffic, the rest of its card, a value written
// again as it was (UpdateUser writes every column), nor its term sliding on while it keeps its
// stage (running, ending within the week, over). Another client's change counts for that one;
// none of them moves the connections' version.
func TestSubConnUsersCountTheClientsChanges(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	execAll(ctx, t, s,
		"INSERT INTO tariffs(id,name,duration_days,created_at) VALUES(9,'t',30,1)",
		"INSERT INTO user_groups(id,name,created_at) VALUES(6,'friends',1),(7,'family',1)",
		"INSERT INTO traffic_pools(id,name,created_at) VALUES(4,'video',1)",
		"INSERT INTO users(id,name,period_start,sub_token,created_at,updated_at) VALUES(5,'a',1,'tok-a',1,1),(6,'b',1,'tok-b',1,1)")
	version, err := s.Q.GetSubConnVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	a, b := connCount(t, s, "tok-a"), connCount(t, s, "tok-b")
	for _, c := range []struct {
		sql    string
		ta, tb int64 // how much the counts of a and b grow
	}{
		{"UPDATE users SET tariff_id = 9 WHERE id = 5", 1, 0},
		{"UPDATE users SET tariff_id = 9 WHERE id = 5", 0, 0},
		{"UPDATE users SET inbounds = '[1]' WHERE id = 5", 1, 0},
		{"UPDATE users SET status = 'disabled' WHERE id = 5", 1, 0},
		{"UPDATE users SET status = 'active' WHERE id = 5", 1, 0},
		// The term, by its stage.
		{fmt.Sprintf("UPDATE users SET expires_at = %d WHERE id = 5", now+30*86400), 0, 0},
		{"UPDATE users SET expires_at = expires_at + 600 WHERE id = 5", 0, 0},
		{fmt.Sprintf("UPDATE users SET expires_at = %d WHERE id = 5", now+3*86400), 1, 0},
		{"UPDATE users SET expires_at = expires_at + 600 WHERE id = 5", 0, 0},
		{"UPDATE users SET expires_at = 1 WHERE id = 5", 1, 0},
		{"UPDATE users SET expires_at = NULL WHERE id = 5", 1, 0},
		// Its traffic and the rest of its card; every column written again as it is.
		{"UPDATE users SET used_up = used_up + 100, total_up = total_up + 100, online_at = 7, name = 'a2', note = 'n', updated_at = 9 WHERE id = 5", 0, 0},
		{"UPDATE users SET tariff_id = tariff_id, inbounds = inbounds, status = status, expires_at = expires_at WHERE id = 5", 0, 0},
		// The group of its card.
		{"INSERT INTO user_group_members(user_id,group_id) VALUES(5,6) ON CONFLICT (user_id) DO UPDATE SET group_id = excluded.group_id", 1, 0},
		{"INSERT INTO user_group_members(user_id,group_id) VALUES(5,6) ON CONFLICT (user_id) DO UPDATE SET group_id = excluded.group_id", 0, 0},
		{"UPDATE user_group_members SET group_id = 7 WHERE user_id = 5", 1, 0},
		{"DELETE FROM user_group_members WHERE user_id = 5", 1, 0},
		// Its server groups. The traffic of a batch makes a row in the main traffic, as none is.
		{"INSERT INTO user_pools(user_id,pool_id,used_up,used_down) VALUES(5,4,10,10) ON CONFLICT (user_id,pool_id) DO UPDATE SET used_up = user_pools.used_up + excluded.used_up", 0, 0},
		{"INSERT INTO user_pools(user_id,pool_id,used_up,used_down) VALUES(5,4,10,10) ON CONFLICT (user_id,pool_id) DO UPDATE SET used_up = user_pools.used_up + excluded.used_up", 0, 0},
		{"UPDATE user_pools SET mode = 'closed' WHERE user_id = 5", 1, 0},
		{"UPDATE user_pools SET used_up = 0, used_down = 0 WHERE user_id = 5", 0, 0},
		{"UPDATE user_pools SET mode = 'own', traffic_limit = 100 WHERE user_id = 5", 1, 0},
		{"UPDATE user_pools SET traffic_limit = 200 WHERE user_id = 5", 1, 0},
		{"UPDATE user_pools SET mode = 'main', traffic_limit = NULL WHERE user_id = 5", 1, 0},
		{"DELETE FROM user_pools WHERE user_id = 5", 0, 0},
		{"INSERT INTO user_pools(user_id,pool_id,mode) VALUES(5,4,'closed')", 1, 0},
		{"DELETE FROM user_pools WHERE user_id = 5", 1, 0},
		// One statement counts each of its clients; another client's change is its own.
		{"UPDATE users SET status = 'disabled' WHERE id IN (5, 6)", 1, 1},
		{"UPDATE users SET inbounds = '[2]' WHERE id = 6", 0, 1},
	} {
		execAll(ctx, t, s, c.sql)
		na, nb := connCount(t, s, "tok-a"), connCount(t, s, "tok-b")
		if na-a != c.ta || nb-b != c.tb {
			t.Errorf("%s: the counts grew by %d and %d, want %d and %d", c.sql, na-a, nb-b, c.ta, c.tb)
		}
		a, b = na, nb
	}
	if moved, err := s.Q.GetSubConnVersion(ctx); err != nil || moved != version {
		t.Errorf("a client's own changes moved the connections' version: %d → %d %v", version, moved, err)
	}
}

// Counting a client's change waits for no one and keeps no one waiting (migration 0100): two
// writers that take two clients in another order, or a renewal that takes a client's row and
// then its server groups while a writer of many clients' groups takes them the other way round,
// each count their clients past the other. Were the count a row per client that its writers
// update, these steps would wait for the other transaction, and lock_timeout would end the wait
// with an error.
func TestSubConnUsersTakeNoLock(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() }) // after the transactions' own cleanups: a failed step leaves them open
	execAll(ctx, t, s,
		"INSERT INTO user_groups(id,name,created_at) VALUES(6,'friends',1)",
		"INSERT INTO traffic_pools(id,name,created_at) VALUES(4,'video',1)",
		"INSERT INTO users(id,name,period_start,sub_token,created_at,updated_at) VALUES(5,'a',1,'tok-a',1,1),(6,'b',1,'tok-b',1,1)",
		"INSERT INTO user_pools(user_id,pool_id) VALUES(5,4),(6,4)")
	begin := func() *sql.Tx {
		t.Helper()
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback() })
		if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout = '2s'"); err != nil {
			t.Fatal(err)
		}
		return tx
	}
	type step struct {
		tx  *sql.Tx
		sql string // "" commits tx
	}
	run := func(steps ...step) {
		t.Helper()
		for _, st := range steps {
			var err error
			if st.sql == "" {
				err = st.tx.Commit()
			} else {
				_, err = st.tx.ExecContext(ctx, st.sql)
			}
			if err != nil {
				t.Fatalf("%q: %v", st.sql, err)
			}
		}
	}
	one, two := begin(), begin()
	run(step{one, "UPDATE users SET status = 'disabled' WHERE id = 5"},
		step{two, "INSERT INTO user_group_members(user_id,group_id) VALUES(6,6)"},
		step{one, "UPDATE user_pools SET mode = 'closed' WHERE user_id = 6"},
		step{two, "UPDATE user_pools SET mode = 'closed' WHERE user_id = 5"},
		step{one, ""}, step{two, ""})
	one, two = begin(), begin()
	run(step{one, "UPDATE users SET status = 'active' WHERE id = 5"},
		step{two, "UPDATE user_pools SET mode = 'main' WHERE user_id = 5"},
		step{two, "INSERT INTO user_group_members(user_id,group_id) VALUES(5,6)"},
		step{two, ""},
		step{one, "UPDATE user_pools SET mode = 'closed' WHERE user_id = 5"},
		step{one, ""})
	if a, b := connCount(t, s, "tok-a"), connCount(t, s, "tok-b"); a != 6 || b != 2 {
		t.Fatalf("counted %d and %d, want 6 and 2", a, b)
	}
}

// The housekeeping folds each client's rows into one with their sum, which its count reads, and
// drops the rows of clients that are gone; a change after it counts on.
func TestCompactSubConnUsers(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	execAll(ctx, t, s,
		"INSERT INTO users(id,name,period_start,sub_token,created_at,updated_at) VALUES(5,'a',1,'tok-a',1,1),(6,'b',1,'tok-b',1,1)",
		"INSERT INTO sub_conn_users(user_id,n) VALUES(5,1),(5,1),(5,2),(6,1),(999,1),(999,1)")
	rows := func() map[int64]int {
		t.Helper()
		r, err := s.DB.QueryContext(ctx, "SELECT user_id, count(*) FROM sub_conn_users GROUP BY user_id")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		out := map[int64]int{}
		for r.Next() {
			var id int64
			var n int
			if err := r.Scan(&id, &n); err != nil {
				t.Fatal(err)
			}
			out[id] = n
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	for range 2 { // the second round has nothing to do
		if _, err := s.Q.CompactSubConnUsers(ctx); err != nil {
			t.Fatal(err)
		}
		if got := rows(); len(got) != 2 || got[5] != 1 || got[6] != 1 {
			t.Fatalf("rows by client after the housekeeping: %v", got)
		}
		if a, b := connCount(t, s, "tok-a"), connCount(t, s, "tok-b"); a != 4 || b != 1 {
			t.Fatalf("counts %d and %d, want 4 and 1", a, b)
		}
	}
	execAll(ctx, t, s, "UPDATE users SET status = 'disabled' WHERE id = 5")
	if a := connCount(t, s, "tok-a"); a != 5 {
		t.Fatalf("a change after the housekeeping: %d, want 5", a)
	}
}

// A restore leaves the backup's counter and no routines (its archive has none): the panel makes
// them anew and moves the version at once, to the clock's milliseconds, past every version an
// app was handed before, whatever the clients' counts came back to. A start that finds every
// routine there moves nothing.
func TestSubConnVersionMovesWithARestore(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	handedOut, err := s.Q.BumpSubConnVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond) // a restore takes more than a millisecond
	execAll(ctx, t, s, "UPDATE sub_conn_version SET version = 5 WHERE id = 1",
		"DROP FUNCTION sub_conn_bump() CASCADE", "DROP FUNCTION sub_conn_user_bump() CASCADE",
		"DROP FUNCTION sub_conn_term(bigint) CASCADE", "DROP FUNCTION sub_conn_move()")
	if err := migrateUp(ctx, s.DB, postgresFS); err != nil {
		t.Fatal(err)
	}
	restored, err := s.Q.GetSubConnVersion(ctx)
	if err != nil || restored <= handedOut {
		t.Fatalf("after a restore the version is %d %v, %d was handed out before", restored, err, handedOut)
	}
	if err := migrateUp(ctx, s.DB, postgresFS); err != nil {
		t.Fatal(err)
	}
	if again, err := s.Q.GetSubConnVersion(ctx); err != nil || again != restored {
		t.Fatalf("a start with every routine moved the version: %d → %d %v", restored, again, err)
	}
}
