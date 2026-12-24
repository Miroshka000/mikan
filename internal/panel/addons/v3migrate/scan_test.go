package v3migrate

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

// scanWorld is a panel the addons of v2 left their data in: a run of the move, an admin, a clock.
type scanWorld struct {
	*Scanner
	t   *testing.T
	now time.Time
}

const scanRun = "0123456789abcdef0123456789abcdef"

func newScanWorld(t *testing.T) *scanWorld {
	t.Helper()
	st, err := storetest.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &scanWorld{t: t, now: time.Unix(1_800_000_000, 0)}
	w.Scanner = NewScanner(st, func() time.Time { return w.now })
	w.exec(`INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'root', 'x', 1)`)
	w.exec(`INSERT INTO addon_migration_runs (id, release, basis, ack, holder, started_at) VALUES ($1, '0.6.0.0', 'update', 'none', 'keep', 1)`, scanRun)
	return w
}

func (w *scanWorld) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

// lines are the rows of a query of one column of text.
func (w *scanWorld) lines(query string, args ...any) []string {
	w.t.Helper()
	rows, err := w.st.DB.QueryContext(context.Background(), query, args...)
	if err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *scanWorld) want(what string, got []string, want ...string) {
	w.t.Helper()
	if !slices.Equal(got, want) {
		w.t.Fatalf("%s:\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// moves gives the move a row for the addon iid of v2.
func (w *scanWorld) moves(iid string) {
	w.exec(`INSERT INTO addon_migrations (iid, run_id, outcome, protocol, at) VALUES ($1, $2, 'stopped', 2, 1)`, iid, scanRun)
}

// installed gives iid an installation of protocol.
func (w *scanWorld) installed(iid, tier string, protocol int) {
	var manifest any
	if protocol == 3 {
		body := `{"ref": "acme/` + iid + `"}`
		manifest = secure.SHA256Hex(body)
		w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
			VALUES ($1, $2, $3, 'acme/' || $4::TEXT, '1.0.0', $5, 1)`, manifest, []byte(body), make([]byte, 64), iid, scanPublisher)
	}
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
		VALUES ($1, 'acme/' || $1::TEXT, $2, $3, $4, '1.0.0', 'sha256:build', 'stopped', 'registry', $5, 1, 1)`, iid, scanPublisher, tier, protocol, manifest)
}

var scanPublisher = "SHA256:" + strings.Repeat("A", 43)

// apiKey makes a key of the API as the panel does and gives it.
func (w *scanWorld) apiKey(name, scope, lastIP string) string {
	key := "mk_" + secure.Token(40)
	w.exec(`INSERT INTO api_keys (admin_id, name, prefix, hash, scope, created_at, last_ip) VALUES (1, $1, $2, $3, $4, 1, $5)`,
		name, key[:10], secure.SHA256Hex(key), scope, lastIP)
	return key
}

// keep puts a value in the KV of iid as its version.
func (w *scanWorld) keep(iid, key, value string, version int64) {
	w.exec(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at) VALUES ($1, $2, $3, $4, 1)`, iid, key, []byte(value), version)
}

func (w *scanWorld) kept(iid string) []string {
	return w.lines(`SELECT key || ' = ' || convert_from(value, 'UTF8') || ' @' || version || COALESCE(' until ' || expires_at, '')
		FROM addon_kv WHERE addon_id = $1 ORDER BY key`, iid)
}

func (w *scanWorld) found() []string {
	return w.lines(`SELECT concat_ws('|', iid, source, kind, key_prefix, key_name, key_scope, api_key_id IS NOT NULL, count, decision)
		FROM addon_found_credentials ORDER BY iid, kind, key_name`)
}

func (w *scanWorld) journal() []string {
	return w.lines(`SELECT concat_ws('|', action, target_type, target_id, details) FROM audit_log ORDER BY id`)
}

func (w *scanWorld) scan(iid string) {
	w.t.Helper()
	if err := w.Scan(w.t.Context(), iid); err != nil {
		w.t.Fatal(err)
	}
}

func (w *scanWorld) scanned(iid string) bool {
	return len(w.lines(`SELECT iid FROM addon_migrations WHERE iid = $1 AND kv_scanned_at IS NOT NULL`, iid)) == 1
}

// The example of §16.6: the key of the panel goes out of the data of subs-bot, whatever stands beside
// it stays, and what was found names the key by what the list of keys shows of it. No value and no
// name of a key of the KV is told anywhere.
func TestScanTakesThePanelsCredentialsOut(t *testing.T) {
	var logged bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(before) })
	w := newScanWorld(t)
	w.moves("subs-bot")
	key, webhook := w.apiKey("subs-bot", "full", ""), "whsec_"+secure.Token(40)
	revoked, over := "mk_"+secure.Token(40), w.apiKey("old", "read", "")
	w.exec(`UPDATE api_keys SET expires_at = $1 WHERE name = 'old'`, w.now.Unix())
	w.keep("subs-bot", "panel_key", key, 3)
	w.keep("subs-bot", "config", `{"panel": {"key": "`+key+`"},  "n": 1.0}`, 1)
	w.keep("subs-bot", "menu", `{"a": 1,  "a": 2}`, 7)
	w.keep("subs-bot", "past", revoked+" "+over, 1)
	w.exec(`UPDATE addon_kv SET expires_at = 5 WHERE key = 'past'`)
	w.keep("subs-bot", "whsec", webhook, 1)
	w.keep("other", "panel_key", key, 1)

	w.scan("subs-bot")

	want := []string{
		`config = {"panel": {"key": "` + credscan.Marker + `"},  "n": 1.0} @2`,
		`menu = {"a": 1,  "a": 2} @7`,
		"panel_key = " + credscan.Marker + " @4",
		"past = " + credscan.Marker + " " + credscan.Marker + " @2 until 5",
		"whsec = " + credscan.Marker + " @2",
	}
	w.want("the KV", w.kept("subs-bot"), want...)
	w.want("the KV of another", w.kept("other"), "panel_key = "+key+" @1")
	found := []string{
		"subs-bot|kv|api_key||||f|1|",
		"subs-bot|kv|api_key|" + over[:10] + "|old|read|t|1|",
		"subs-bot|kv|api_key|" + key[:10] + "|subs-bot|full|t|2|pending",
		"subs-bot|kv|webhook_secret||||f|1|",
	}
	w.want("found", w.found(), found...)
	line := `credential.found|addon|subs-bot|{"kinds":{"api_key":4,"webhook_secret":1},"source":"kv"}`
	w.want("the journal", w.journal(), line)
	if !w.scanned("subs-bot") {
		t.Fatal("the KV is not marked as searched")
	}
	w.scan("subs-bot")
	w.want("found by a second search", w.found(), found...)
	w.want("the journal after it", w.journal(), line)

	told := logged.String() + strings.Join(append(w.found(), w.journal()...), "\n")
	for _, secret := range []string{key, revoked, over, webhook, "panel_key", "whsec|", "config"} {
		if strings.Contains(told, secret) {
			t.Fatalf("%q is told:\n%s", secret, told)
		}
	}
}

// The names of keys hold tokens of subscriptions as often as the values do: each such key gets a
// name of its own, and none is lost, an empty value (a mark that something was done) neither.
func TestScanKeepsEachKeyNamedByAToken(t *testing.T) {
	const n = 1000
	w := newScanWorld(t)
	w.moves("subs-bot")
	tokens := make([]string, n)
	for i := range tokens {
		tokens[i] = secure.Token(24)
	}
	w.exec(`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at)
		SELECT n, 'u', token, 1, 1, 1 FROM unnest($1::TEXT[]) WITH ORDINALITY AS u(token, n)`, pq.Array(tokens))
	w.exec(`INSERT INTO addon_kv (addon_id, key, value, version, updated_at)
		SELECT 'subs-bot', 'seen:' || token, CASE WHEN n % 2 = 0 THEN ''::BYTEA ELSE n::TEXT::BYTEA END, n, 1
		FROM unnest($1::TEXT[]) WITH ORDINALITY AS u(token, n)`, pq.Array(tokens))
	w.scan("subs-bot")
	w.want("the rows by version", w.lines(`SELECT concat_ws('|', count(DISTINCT key), count(DISTINCT version), min(version), max(version),
			count(*) FILTER (WHERE convert_from(value, 'UTF8') = CASE WHEN version % 2 = 0 THEN '' ELSE version::TEXT END))
		FROM addon_kv WHERE key ~ '^seen:removed-panel-credential-[A-Za-z0-9]+$'`), "1000|1000|1|1000|1000")
	w.want("found", w.found(), "subs-bot|kv|subscription_token||||f|1000|")
}

// beside gives the scanner a database whose statements fault sees first.
func (w *scanWorld) beside(fault func(query string) error) {
	w.t.Helper()
	st, err := storetest.WithFault(w.t.Context(), w.st, fault)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { st.Close() })
	w.Scanner = NewScanner(st, w.Scanner.now)
}

// Stopped anywhere, the search leaves what it found and what it took out in step, no mark of its end,
// and the next one finds the rest: nothing twice and nothing left.
func TestScanGoesOnAfterAFailure(t *testing.T) {
	const values = 2*scanRows + 50
	for query, nth := range map[string]int{"CleanAddonKV": 2, "AddFoundCredentials": 2, "ListAddonKVToScan": 3, "FinishAddonKVScan": 1, "InsertAudit": 1} {
		t.Run(query, func(t *testing.T) {
			w := newScanWorld(t)
			w.moves("subs-bot")
			key := w.apiKey("subs-bot", "full", "")
			for i := range values {
				w.keep("subs-bot", fmt.Sprintf("chat:%03d", i), key, 1)
			}
			sound, failed := w.Scanner, errors.New("the panel stopped")
			calls := 0
			w.beside(func(text string) error {
				if strings.HasPrefix(text, "-- name: "+query+" ") {
					if calls++; calls == nth {
						return failed
					}
				}
				return nil
			})
			if err := w.Scan(t.Context(), "subs-bot"); !errors.Is(err, failed) {
				t.Fatalf("the search: %v", err)
			}
			w.Scanner = sound
			if w.scanned("subs-bot") || len(w.journal()) != 0 {
				t.Fatalf("a search that failed left its mark or a line: %v", w.journal())
			}
			w.want("found and taken out", w.lines(`SELECT count::TEXT FROM addon_found_credentials`),
				w.lines(`SELECT count(*)::TEXT FROM addon_kv WHERE convert_from(value, 'UTF8') = $1`, credscan.Marker)...)
			w.scan("subs-bot")
			w.want("found", w.found(), "subs-bot|kv|api_key|"+key[:10]+"|subs-bot|full|t|250|pending")
			w.want("left", w.lines(`SELECT DISTINCT convert_from(value, 'UTF8') || version FROM addon_kv`), credscan.Marker+"2")
			w.want("the journal", w.journal(), `credential.found|addon|subs-bot|{"kinds":{"api_key":250},"source":"kv"}`)
		})
	}
}

// once runs do before the first statement of query, as somebody else's work beside the search.
func (w *scanWorld) once(query string, do func()) {
	done := false
	w.beside(func(text string) error {
		if !done && strings.HasPrefix(text, "-- name: "+query+" ") {
			done = true
			do()
		}
		return nil
	})
}

// A value written while its page is searched is not written over: the page is read again, and the
// new value searched in its turn.
func TestScanReadsAPageWrittenSinceAgain(t *testing.T) {
	w := newScanWorld(t)
	w.moves("subs-bot")
	key := w.apiKey("subs-bot", "full", "")
	w.keep("subs-bot", "a", key, 1)
	w.keep("subs-bot", "b", "key "+key, 1)
	w.keep("subs-bot", "c", key, 1)
	db := w.st
	w.once("CleanAddonKV", func() {
		mustExec(t, db, `UPDATE addon_kv SET value = 'new ' || value, version = 2 WHERE key = 'b'`)
		mustExec(t, db, `DELETE FROM addon_kv WHERE key = 'c'`)
	})
	w.scan("subs-bot")
	w.want("the KV", w.kept("subs-bot"), "a = "+credscan.Marker+" @2", "b = new key "+credscan.Marker+" @3")
	w.want("found", w.found(), "subs-bot|kv|api_key|"+key[:10]+"|subs-bot|full|t|2|pending")
}

func mustExec(t *testing.T, st *store.Store, query string) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(), query); err != nil {
		t.Errorf("%s: %v", query, err)
	}
}

// What an installation of protocol 3 keeps is its own, a key the admin gave it too, whether it was
// there first or came while the search went on. An addon the move knows nothing of is refused.
func TestScanLeavesProtocol3Alone(t *testing.T) {
	for name, arrive := range map[string]func(*scanWorld){
		"there first": func(w *scanWorld) { w.installed("subs", "community", 3) },
		"during the search": func(w *scanWorld) {
			installed := *w
			w.once("CleanAddonKV", func() { installed.installed("subs", "community", 3) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newScanWorld(t)
			w.moves("subs")
			key := w.apiKey("mine", "full", "")
			w.keep("subs", "key", key, 1)
			arrive(w)
			w.scan("subs")
			w.want("the KV", w.kept("subs"), "key = "+key+" @1")
			w.want("found", w.found())
			if !w.scanned("subs") {
				t.Fatal("the search has no end")
			}
		})
	}
	w := newScanWorld(t)
	w.keep("subs", "key", "mk_"+secure.Token(40), 1)
	if err := w.Scan(t.Context(), "subs"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("an addon the move has no row of: %v", err)
	}
}
