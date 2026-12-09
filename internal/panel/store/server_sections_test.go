package store

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"testing"

	"mikan/internal/panel/store/db"
)

// Migration 0098 gives the addresses for clients a section (#347): a panel that updates has its
// servers in none, two sections may not differ by case alone, a section that is deleted lets
// its servers go back to none, and down again the column and the table go.
func TestServerSectionsMigration(t *testing.T) {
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
	const migration = 98
	if _, err := p.DownTo(ctx, migration-1); err != nil {
		t.Fatal(err)
	}
	exists := func() (table, column bool) {
		t.Helper()
		if err := s.DB.QueryRowContext(ctx, "SELECT to_regclass('server_sections') IS NOT NULL").Scan(&table); err != nil {
			t.Fatal(err)
		}
		if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='inbound_hosts' AND column_name='section_id')").Scan(&column); err != nil {
			t.Fatal(err)
		}
		return table, column
	}
	if table, column := exists(); table || column {
		t.Fatalf("before the migration: table %v, column %v", table, column)
	}
	exec := func(q string, args ...any) error {
		_, err := s.DB.ExecContext(ctx, q, args...)
		return err
	}
	must := func(q string, args ...any) {
		t.Helper()
		if err := exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must("INSERT INTO nodes(id,name,created_at,updated_at) VALUES (20,'a',1,1)")
	must("INSERT INTO inbounds(id,node_id,name,preset,port,created_at,updated_at) VALUES (110,20,'x','custom','1',1,1)")
	must("INSERT INTO inbound_hosts(id,inbound_id,position) VALUES (501,110,0), (502,110,1)")
	if _, err := p.UpTo(ctx, migration); err != nil {
		t.Fatal(err)
	}
	if table, column := exists(); !table || !column {
		t.Fatalf("after the migration: table %v, column %v", table, column)
	}
	section := func(id int64) sql.NullInt64 {
		t.Helper()
		var v sql.NullInt64
		if err := s.DB.QueryRowContext(ctx, "SELECT section_id FROM inbound_hosts WHERE id = $1", id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if section(501).Valid || section(502).Valid {
		t.Fatal("the servers of a panel that updates are in a section")
	}

	must("INSERT INTO server_sections(id,name,created_at) VALUES (7,'Fast',1)")
	if err := exec("INSERT INTO server_sections(id,name,created_at) VALUES (8,'FAST',1)"); !IsUnique(err) {
		t.Fatalf("a name differing by case alone: %v", err)
	}
	if err := exec("UPDATE inbound_hosts SET section_id = 99 WHERE id = 501"); !IsForeignKey(err) {
		t.Fatalf("a section that is not there: %v", err)
	}
	must("UPDATE inbound_hosts SET section_id = 7 WHERE id IN (501, 502)")
	must("DELETE FROM server_sections WHERE id = 7")
	if section(501).Valid || section(502).Valid {
		t.Fatal("a deleted section's servers are still in it")
	}
	var hosts int
	if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM inbound_hosts WHERE inbound_id = 110").Scan(&hosts); err != nil || hosts != 2 {
		t.Fatalf("a deleted section took its servers: %d %v", hosts, err)
	}

	must("INSERT INTO server_sections(id,name,created_at) VALUES (9,'Games',1)")
	must("UPDATE inbound_hosts SET section_id = 9 WHERE id = 501")
	if _, err := p.DownTo(ctx, migration-1); err != nil {
		t.Fatal(err)
	}
	if table, column := exists(); table || column {
		t.Fatalf("after the rollback: table %v, column %v", table, column)
	}
}

// The queries of the sections: a new one goes last, the list is in their order; a host is
// given one when it is added, a copy's hosts take the original's, and the servers saved with
// their order get theirs in one statement that writes only those whose section moves.
func TestServerSectionQueries(t *testing.T) {
	ctx := context.Background()
	s, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := s.Q
	create := func(name, prefix string) db.ServerSection {
		t.Helper()
		sec, err := q.CreateServerSection(ctx, db.CreateServerSectionParams{Name: name, Prefix: prefix, CreatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		return sec
	}
	fast, games := create("Быстрые", "⚡ "), create("Игры", "")
	if fast.Sort != 1 || games.Sort != 2 || fast.Prefix != "⚡ " {
		t.Fatalf("new sections go last, the prefix as typed: %+v %+v", fast, games)
	}
	if err := q.SetServerSectionSort(ctx, db.SetServerSectionSortParams{Sort: 1, ID: games.ID}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetServerSectionSort(ctx, db.SetServerSectionSortParams{Sort: 2, ID: fast.ID}); err != nil {
		t.Fatal(err)
	}
	list, err := q.ListServerSections(ctx)
	if err != nil || len(list) != 2 || list[0].ID != games.ID || list[1].ID != fast.ID {
		t.Fatalf("the sections in their order: %+v %v", list, err)
	}
	locked, err := q.LockServerSections(ctx, []int64{fast.ID, 1 << 40, games.ID})
	if err != nil || !slices.Equal(locked, []int64{min(fast.ID, games.ID), max(fast.ID, games.ID)}) {
		t.Fatalf("the sections there are, in id order: %v %v", locked, err)
	}

	n, err := q.CreateNode(ctx, db.CreateNodeParams{Name: "nl", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	inbound := func(name string) db.Inbound {
		t.Helper()
		in, err := q.CreateInbound(ctx, db.CreateInboundParams{NodeID: n.ID, Name: name, Preset: "custom", Port: "443", Config: "{}", CreatedAt: 1, UpdatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := q.SetDefaultInboundHost(ctx, DefaultHost(in.ID, in.Config)); err != nil {
			t.Fatal(err)
		}
		return in
	}
	a := inbound("a")
	in := sql.NullInt64{Int64: fast.ID, Valid: true}
	added, err := q.AddInboundHost(ctx, db.AddInboundHostParams{InboundID: a.ID, Address: "a1.example.com", SectionID: in})
	if err != nil || added.SectionID != in {
		t.Fatalf("a host added into a section: %+v %v", added, err)
	}
	hosts, err := q.ListInboundHosts(ctx, a.ID)
	if err != nil || len(hosts) != 2 {
		t.Fatalf("hosts: %+v %v", hosts, err)
	}
	def := hosts[0]
	if err := q.SetHostSection(ctx, db.SetHostSectionParams{SectionID: sql.NullInt64{Int64: games.ID, Valid: true}, ID: def.ID, InboundID: a.ID}); err != nil {
		t.Fatal(err)
	}

	cp := inbound("a-copy")
	if err := q.CopyInboundHosts(ctx, db.CopyInboundHostsParams{ToInbound: cp.ID, FromInbound: a.ID}); err != nil {
		t.Fatal(err)
	}
	if err := q.CopyDefaultHostOptions(ctx, db.CopyDefaultHostOptionsParams{FromInbound: a.ID, ToInbound: cp.ID}); err != nil {
		t.Fatal(err)
	}
	copied, err := q.ListInboundHosts(ctx, cp.ID)
	if err != nil || len(copied) != 2 || copied[0].SectionID.Int64 != games.ID || copied[1].SectionID != in {
		t.Fatalf("a copy's hosts keep their sections: %+v %v", copied, err)
	}

	sections := func() map[int64]int64 {
		t.Helper()
		rows, err := q.ListHostsInOrder(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[int64]int64{}
		for _, r := range rows {
			out[r.InboundHost.ID] = r.InboundHost.SectionID.Int64
		}
		return out
	}
	// A row's xmin is the transaction that wrote it last: one the batch leaves keeps its own.
	writtenBy := func(id int64) string {
		t.Helper()
		var xmin string
		if err := s.DB.QueryRowContext(ctx, "SELECT xmin::text FROM inbound_hosts WHERE id = $1", id).Scan(&xmin); err != nil {
			t.Fatal(err)
		}
		return xmin
	}
	kept := writtenBy(added.ID)
	// def and the copy's default go to none, added stays in fast, the copy's other one to games.
	err = q.SetHostSections(ctx, db.SetHostSectionsParams{Ids: []int64{def.ID, added.ID, copied[0].ID, copied[1].ID}, SectionIds: []int64{0, fast.ID, 0, games.ID}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]int64{def.ID: 0, added.ID: fast.ID, copied[0].ID: 0, copied[1].ID: games.ID}
	if got := sections(); !maps.Equal(got, want) {
		t.Fatalf("sections after the batch: %v, want %v", got, want)
	}
	if writtenBy(added.ID) != kept {
		t.Fatal("the batch wrote a host whose section stays")
	}
	if n, err := q.CountSectionHosts(ctx, fast.ID); err != nil || n != 1 {
		t.Fatalf("the servers of fast: %d %v", n, err)
	}
}
