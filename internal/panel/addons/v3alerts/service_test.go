package v3alerts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

// world is a Service over the panel's database with two installations and a clock a test moves.
type world struct {
	*Service
	t    *testing.T
	st   *store.Store
	at   time.Time
	told []Notice
}

func newWorld(t *testing.T) *world {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, st: st, at: time.Unix(1_800_000_000, 0)}
	w.start()
	w.exec(`INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	for _, iid := range []string{"crm", "notes"} {
		w.exec(`INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
			VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), convert_to($1, 'UTF8'), 'local/' || $1, '1.0.0', 1)`, iid)
		w.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT $1, ref, 'local', 3, '1.0.0', 'd', sha256, 'local', 'running', 1, 1 FROM addon_manifests WHERE ref = 'local/' || $1`, iid)
	}
	return w
}

// start is the panel started: a Service that remembers nothing.
func (w *world) start() {
	w.Service = New(Options{Store: w.st, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return w.at },
		Tell: func(_ context.Context, n Notice) { w.told = append(w.told, n) }})
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

func (w *world) send(iid string, level Level, text string) {
	w.t.Helper()
	if err := w.Send(context.Background(), iid, level, text); err != nil {
		w.t.Fatal(err)
	}
}

// goesOut makes a pass and holds what it told to want.
func (w *world) goesOut(name string, next time.Duration, want ...Notice) {
	w.t.Helper()
	w.told = nil
	wait, err := w.pass(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	if fmt.Sprint(w.told) != fmt.Sprint(want) || wait != next {
		w.t.Errorf("%s: told %+v, the next look in %v; want %+v in %v", name, w.told, wait, want, next)
	}
}

func (w *world) texts(iid string) (texts []string, out bool) {
	w.t.Helper()
	alerts, out, err := w.List(context.Background(), iid)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, a := range alerts {
		texts = append(texts, a.Text)
	}
	return texts, out
}

// An alert is plain text: what hides or reorders characters goes, markup stays the characters it is.
func TestSendTakesPlainText(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct{ name, text, want string }{
		{"markup and addresses", `<b>x</b> https://a.example @name`, `<b>x</b> https://a.example @name`},
		{"control and hidden characters", "a\x00\x1b[31mb\u202ec\u200bd", "a[31mbcd"},
		{"lines", "\n one\r\n\n\n\ntwo\t2 \n\n", "one\n\ntwo 2"},
		{"the longest", strings.Repeat("я", TextMax), strings.Repeat("я", TextMax)},
	} {
		w.send("crm", Warn, c.text)
		if got, _ := w.texts("crm"); got[0] != c.want {
			t.Errorf("%s: kept %q, want %q", c.name, got[0], c.want)
		}
	}
	for name, err := range map[string]error{
		"1001 characters":    w.Send(context.Background(), "crm", Info, strings.Repeat("я", TextMax+1)),
		"nothing to read":    w.Send(context.Background(), "crm", Info, " \n\u200b"),
		"another level":      w.Send(context.Background(), "crm", "fatal", "x"),
		"a level of nothing": w.Send(context.Background(), "crm", "", "x"),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Ten alerts of a minute are one message: the gravest of them, the latest of equals. Each installation
// has its own minute, and a restart of the panel loses none that wait.
func TestAlertsGoOutOnceAMinute(t *testing.T) {
	w := newWorld(t)
	for i := range 10 {
		level := Info
		if i == 3 || i == 5 {
			level = Error
		}
		w.send("crm", level, fmt.Sprint("alert ", i))
	}
	w.goesOut("ten at once", outEvery, Notice{"crm", Error, "alert 5", 9})
	w.send("crm", Warn, "soon")
	w.send("notes", Info, "hello")
	w.at = w.at.Add(20 * time.Second)
	w.goesOut("within the minute", 40*time.Second, Notice{"notes", Info, "hello", 0})
	w.at = w.at.Add(40 * time.Second)
	w.goesOut("a minute later", 20*time.Second, Notice{"crm", Warn, "soon", 0})
	w.at = w.at.Add(time.Hour)
	w.goesOut("nothing waits", lookEvery)
	w.send("crm", Info, "before the stop")
	w.start()
	w.goesOut("after a restart", outEvery, Notice{"crm", Info, "before the stop", 0})
}

// The admin keeps the alerts of an addon in the panel: none goes out, those that wait included, and the
// journal has a line for the change alone.
func TestAlertsStayInThePanel(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.send("crm", Error, "waits")
	for range 2 {
		if err := w.SetOut(ctx, "crm", false, 1); err != nil {
			t.Fatal(err)
		}
	}
	w.send("crm", Error, "comes later")
	w.goesOut("kept in the panel", lookEvery)
	if got, out := w.texts("crm"); len(got) != 2 || out {
		t.Errorf("the panel has %q, out %v", got, out)
	}
	var lines int
	if err := w.st.DB.QueryRow(`SELECT count(*) FROM audit_log WHERE action = 'addon.alerts_out' AND admin_id = 1`).Scan(&lines); err != nil || lines != 1 {
		t.Errorf("%d lines of the journal, %v", lines, err)
	}
	if err := w.SetOut(ctx, "crm", true, 1); err != nil {
		t.Fatal(err)
	}
	w.goesOut("let out again", lookEvery)
	w.send("crm", Info, "new")
	w.goesOut("a new one", outEvery, Notice{"crm", Info, "new", 0})
}

// An installation has its last 200 alerts, unread until the admin saw them; a removed one takes none.
func TestAlertsKept(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.send("notes", Info, "of another")
	for i := range 203 {
		w.send("crm", Info, fmt.Sprint(i))
	}
	alerts, _, err := w.List(ctx, "crm")
	if err != nil || len(alerts) != 200 || alerts[0].Text != "202" || alerts[199].Text != "3" {
		t.Fatalf("%d alerts, %v", len(alerts), err)
	}
	if err := w.Seen(ctx, "crm", alerts[2].ID); err != nil {
		t.Fatal(err)
	}
	unread, err := w.Unread(ctx)
	if err != nil || len(unread) != 2 || unread[0].Iid != "crm" || unread[0].Unread != 2 || unread[1].Unread != 1 {
		t.Errorf("unread %+v, %v", unread, err)
	}
	w.exec(`UPDATE addon_installs SET state = 'removed', removed_at = 1 WHERE iid = 'crm'`)
	_, _, listed := w.List(ctx, "crm")
	for name, err := range map[string]error{"send": w.Send(ctx, "crm", Info, "x"), "list": listed, "set": w.SetOut(ctx, "crm", false, 1)} {
		if !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("%s of a removed one: %v", name, err)
		}
	}
}
