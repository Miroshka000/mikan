package store

import (
	"context"
	"testing"
	"time"
)

// The connections' version (migration 0090) moves with what the clients connect to, whoever
// writes it, and stays with what they do not: a name, a tag, a switch of the automatic moves,
// a node's traffic, a setting that is not an address or a TLS default.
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
