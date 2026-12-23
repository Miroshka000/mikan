package store

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

// Migration 106 takes the fingerprint off the client addresses: an extra address's own one
// goes to the journal first, one line each with its address and value, and the default
// address's (its template's) goes with the column alone. Down puts the logged ones back.
func TestHostFingerprintMigration(t *testing.T) {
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
	const version = 106
	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO nodes(id,name,address,created_at,updated_at) VALUES(7,'n','198.51.100.7:40000',1,1)",
		"INSERT INTO inbounds(id,node_id,name,preset,port,config,created_at,updated_at) VALUES(71,7,'NL','custom','443','type: vless',1,1)",
		"INSERT INTO inbound_hosts(id,inbound_id,position,address,fingerprint) VALUES(701,71,0,'','firefox'),(702,71,1,'cdn.example.com','ios'),(703,71,2,'plain.example.com','')",
	} {
		if _, err := s.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	column := func() bool {
		t.Helper()
		var ok bool
		if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'inbound_hosts' AND column_name = 'fingerprint')").Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if _, err := p.UpTo(ctx, version); err != nil {
		t.Fatal(err)
	}
	if column() {
		t.Fatal("inbound_hosts.fingerprint after the migration")
	}
	type line struct {
		HostID    int64  `json:"host_id"`
		InboundID int64  `json:"inbound_id"`
		Address   string `json:"address"`
		Port      int64  `json:"port"`
		Print     string `json:"fingerprint"`
	}
	journal := func() []line {
		t.Helper()
		rows, err := s.DB.QueryContext(ctx, "SELECT admin_id IS NULL, target_type, target_id, details FROM audit_log WHERE action = 'inbound.host_fingerprint_dropped' ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []line
		for rows.Next() {
			var system bool
			var targetType, targetID, details string
			if err := rows.Scan(&system, &targetType, &targetID, &details); err != nil {
				t.Fatal(err)
			}
			if !system || targetType != "inbound" || targetID != "NL" {
				t.Errorf("journal line: by an admin %v, about %s %q", !system, targetType, targetID)
			}
			var l line
			if err := json.Unmarshal([]byte(details), &l); err != nil {
				t.Fatalf("details %q: %v", details, err)
			}
			got = append(got, l)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := journal()
	if want := (line{HostID: 702, InboundID: 71, Address: "cdn.example.com", Print: "ios"}); len(got) != 1 || got[0] != want {
		t.Fatalf("journal: %+v, want only %+v", got, want)
	}

	if _, err := p.DownTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	prints := func() map[int64]string {
		t.Helper()
		rows, err := s.DB.QueryContext(ctx, "SELECT id, fingerprint FROM inbound_hosts WHERE inbound_id = 71")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[int64]string{}
		for rows.Next() {
			var id int64
			var fp string
			if err := rows.Scan(&id, &fp); err != nil {
				t.Fatal(err)
			}
			out[id] = fp
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}()
	// The default address is its template's again with the template's next write.
	if want := map[int64]string{701: "", 702: "ios", 703: ""}; !reflect.DeepEqual(prints, want) {
		t.Fatalf("down: %v, want %v", prints, want)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
}
