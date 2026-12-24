package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// transitionFactsFile is what the installer asks of the database before the move to addons v3
// (installer/src/transition/facts.rs).
const transitionFactsFile = "../../../installer/src/transition/facts.sql"

// transitionFacts is its answer; Facts in facts.rs has the same keys.
type transitionFacts struct {
	Schema   int64             `json:"schema"`
	Settings map[string]string `json:"settings"`
	Versions map[string]string `json:"versions"`
	Repos    map[string]string `json:"repos"`
	Sourced  []string          `json:"sourced"`
}

// The installer's question is answered on the oldest schema with addons, on that of the last release before
// v3 and on this one, and nothing can be written in the session it was asked in.
func TestTransitionFacts(t *testing.T) {
	ctx := context.Background()
	newest, err := OpenTest(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { newest.Close() })
	latest, err := LatestMigration(ctx, newest.DB)
	if err != nil {
		t.Fatal(err)
	}
	const withoutCommunity = 31
	stores := map[int64]*Store{latest: newest}
	for _, version := range []int64{withoutCommunity, 98} {
		stores[version] = openAtVersion(ctx, t, version)
	}
	for version, s := range stores {
		want := transitionFacts{Schema: version, Settings: map[string]string{}, Versions: map[string]string{}, Repos: map[string]string{}, Sourced: []string{}}
		if got := askTransitionFacts(ctx, t, s.DB); !reflect.DeepEqual(got, want) {
			t.Fatalf("schema %d, nothing in it: %+v, want %+v", version, got, want)
		}
		fill := []string{
			`INSERT INTO settings (key, value) VALUES ('tg_enabled', 'true'), ('addons.bot', '"shop-bot"'), ('addons.bot_auto', 'false'), ('tg_token', '"secret"')`,
			`INSERT INTO addon_grants (addon_id, version, permissions, approved_at) VALUES ('shop-bot', '1.2.0', '[]', 1), ('odd', E'1\x1b[2J\n', '[]', 1)`,
			`INSERT INTO addon_sources (id, url, title, added_at) VALUES (1, 'https://example.com/index.json', 'mine', 1)`,
			`INSERT INTO addon_origins (addon_id, source_id) VALUES ('odd', 1)`,
		}
		want.Settings = map[string]string{"tg_enabled": "true", "addons.bot": `"shop-bot"`, "addons.bot_auto": "false"}
		want.Versions = map[string]string{"shop-bot": "1.2.0", "odd": "1\x1b[2J\n"}
		want.Sourced = []string{"odd"}
		if version > withoutCommunity {
			fill = append(fill, `INSERT INTO addon_community (addon_id, repo) VALUES ('shop-bot', 'github.com/acme/shop-bot')`)
			want.Repos["shop-bot"] = "github.com/acme/shop-bot"
		}
		for _, q := range fill {
			if _, err := s.DB.ExecContext(ctx, q); err != nil {
				t.Fatalf("schema %d: %s: %v", version, q, err)
			}
		}
		if got := askTransitionFacts(ctx, t, s.DB); !reflect.DeepEqual(got, want) {
			t.Fatalf("schema %d: %+v, want %+v", version, got, want)
		}
	}
}

// askTransitionFacts asks twice in a session of its own, as only the second time is all of the file in a
// transaction that may not write, and then tries to write there.
func askTransitionFacts(ctx context.Context, t *testing.T, conn *sql.DB) transitionFacts {
	t.Helper()
	text, err := os.ReadFile(transitionFactsFile)
	if err != nil {
		t.Fatal(err)
	}
	session, err := conn.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	var line string
	err = session.Raw(func(driver any) error {
		pg := driver.(*stdlib.Conn).Conn().PgConn()
		for range 2 {
			results, err := pg.Exec(ctx, string(text)).ReadAll()
			if err != nil {
				return err
			}
			line = string(results[len(results)-1].Rows[0][0])
		}
		_, err := pg.Exec(ctx, "DELETE FROM settings").ReadAll()
		var refused *pgconn.PgError
		if !errors.As(err, &refused) || refused.Code != "25006" {
			t.Errorf("a write in the session of the question: %v, want read_only_sql_transaction", err)
		}
		_, err = pg.Exec(ctx, "DISCARD ALL").ReadAll()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(line, "\n") {
		t.Errorf("the answer is not one line: %q", line)
	}
	var facts transitionFacts
	if err := json.Unmarshal([]byte(line), &facts); err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	return facts
}
