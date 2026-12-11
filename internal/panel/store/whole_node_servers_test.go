package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
)

// serverChooser is what chooses servers, tariffs or groups of clients, as the tables keep it:
// owners makes owners 1 to 3, and nodes and inbounds hold the nodes chosen whole and the
// single protocols by the owner's key.
type serverChooser struct {
	name, owners, key, nodes, inbounds string
}

// chosenRows are the ids an owner's rows of a choice name, in order and comma-separated.
type chosenRows struct{ nodes, inbounds string }

// The owners are 1 and 2, which chose their servers, and 3, which takes every server.
var serverChoosers = []serverChooser{
	{
		name:   "tariff",
		owners: "INSERT INTO tariffs(id,name,duration_days,created_at,chosen_servers) VALUES (1,'a',30,1,1), (2,'b',30,1,1), (3,'c',30,1,0)",
		key:    "tariff_id", nodes: "tariff_nodes", inbounds: "tariff_inbounds",
	},
	{
		name:   "group",
		owners: "INSERT INTO user_groups(id,name,created_at,chosen_servers) VALUES (1,'a',1,1), (2,'b',1,1), (3,'c',1,0)",
		key:    "group_id", nodes: "user_group_nodes", inbounds: "user_group_inbounds",
	},
}

// write gives owner the rows of c.
func (sc serverChooser) write(ctx context.Context, conn *sql.DB, owner int64, c chosenRows) error {
	for _, rows := range []struct{ table, column, ids string }{{sc.nodes, "node_id", c.nodes}, {sc.inbounds, "inbound_id", c.inbounds}} {
		q := fmt.Sprintf("INSERT INTO %s (%s, %s) SELECT $1::BIGINT, unnest(string_to_array($2::TEXT, ','))::BIGINT", rows.table, sc.key, rows.column)
		if _, err := conn.ExecContext(ctx, q, owner, rows.ids); err != nil {
			return fmt.Errorf("%s: %w", rows.table, err)
		}
	}
	return nil
}

// read is the rows of owner.
func (sc serverChooser) read(ctx context.Context, conn *sql.DB, owner int64) (chosenRows, error) {
	var c chosenRows
	q := "SELECT coalesce(string_agg(%[1]s::TEXT, ',' ORDER BY %[1]s), '') FROM %[2]s WHERE %[3]s = $1"
	if err := conn.QueryRowContext(ctx, fmt.Sprintf(q, "node_id", sc.nodes, sc.key), owner).Scan(&c.nodes); err != nil {
		return c, err
	}
	err := conn.QueryRowContext(ctx, fmt.Sprintf(q, "inbound_id", sc.inbounds, sc.key), owner).Scan(&c.inbounds)
	return c, err
}

// Migration 0099 brings the servers tariffs and groups of clients chose before #402 to the
// form's rule: a node whose every protocol was chosen one by one, one that is off too, is
// chosen whole, so the protocols added to it later are in as well; the single protocols of a
// node chosen whole go, the node holds them. A node with only some of its protocols chosen,
// the choice of another owner and the rows of one that takes every server stay as they were.
// Down leaves the nodes whole, and up again changes nothing.
func TestWholeNodeServersMigration(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := postgresProvider(ctx, s.DB, postgresFS)
	if err != nil {
		t.Fatal(err)
	}
	const migration = 99
	if _, err := p.DownTo(ctx, migration-1); err != nil {
		t.Fatal(err)
	}
	before := map[int64]chosenRows{
		// Every protocol of 31 and of 32 one by one, 323 that is off too; only some of 33, and
		// of 35 (352, off, is not chosen); 34 whole, and one of its protocols again.
		1: {nodes: "34", inbounds: "311,321,322,323,331,341,351"},
		// The rest of 33: the node is whole only beside the 331 of owner 1.
		2: {inbounds: "332"},
		// Rows left from before the owner took every server again: nothing reads them.
		3: {inbounds: "311,321,322,323"},
	}
	seedServerChoices(ctx, t, s.DB, before)
	want := map[int64]chosenRows{
		1: {nodes: "31,32,34", inbounds: "331,351"},
		2: before[2],
		3: before[3],
	}
	check := func(when string) {
		t.Helper()
		for _, sc := range serverChoosers {
			for owner, w := range want {
				got, err := sc.read(ctx, s.DB, owner)
				if err != nil || got != w {
					t.Errorf("%s: %s %d: %+v (%v), want %+v", when, sc.name, owner, got, err, w)
				}
			}
		}
	}
	if _, err := p.UpTo(ctx, migration); err != nil {
		t.Fatal(err)
	}
	check("up")
	if _, err := p.DownTo(ctx, migration-1); err != nil {
		t.Fatal(err)
	}
	check("down")
	if _, err := p.UpTo(ctx, migration); err != nil {
		t.Fatal(err)
	}
	check("up again")
}

// seedServerChoices makes the nodes, their protocols and the owners of serverChoosers with the
// rows of choices: node 31 has one protocol, 32 three, 33, 34 and 35 two; 323 and 352 are off.
func seedServerChoices(ctx context.Context, t *testing.T, conn *sql.DB, choices map[int64]chosenRows) {
	t.Helper()
	must := func(q string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must("INSERT INTO nodes(id,name,created_at,updated_at) VALUES (31,'one',1,1), (32,'all',1,1), (33,'some',1,1), (34,'whole',1,1), (35,'off',1,1)")
	must(`INSERT INTO inbounds(id,node_id,name,preset,port,enabled,created_at,updated_at) VALUES
	 (311,31,'a','custom','1',1,1,1),
	 (321,32,'a','custom','1',1,1,1), (322,32,'b','custom','2',1,1,1), (323,32,'c','custom','3',0,1,1),
	 (331,33,'a','custom','1',1,1,1), (332,33,'b','custom','2',1,1,1),
	 (341,34,'a','custom','1',1,1,1), (342,34,'b','custom','2',1,1,1),
	 (351,35,'a','custom','1',1,1,1), (352,35,'b','custom','2',0,1,1)`)
	for _, sc := range serverChoosers {
		must(sc.owners)
		for owner, c := range choices {
			if err := sc.write(ctx, conn, owner, c); err != nil {
				t.Fatalf("%s %d: %v", sc.name, owner, err)
			}
		}
	}
}
