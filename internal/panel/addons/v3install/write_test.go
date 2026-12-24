package v3install

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// Nothing is approved, nor looked at, while the addons of before v3 are being moved (§16.5).
func TestNothingIsInstalledDuringTheMove(t *testing.T) {
	s := New(Deps{Moving: func() bool { return true }})
	if _, err := s.Install(t.Context(), Order{}); !errors.Is(err, v3auth.ErrMigrationPending) {
		t.Errorf("got %v", err)
	}
}

// The transaction writes no approval above the level the admin confirmed before it: his password is for
// the level he saw (Р10). The rest of what it judges anew is held by the tests of the admin's API.
func TestWriteRefusesAHigherLevelThanConfirmed(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Unix(1_800_000_000, 0) }
	log := slog.New(slog.DiscardHandler)
	bot := holder.New(holder.Deps{Store: st, Settings: settings.New(st.Q), LinkCode: func(string) bool { return false }, Log: log, Now: now})
	s := New(Deps{Store: st, Grants: v3store.NewGrants(v3auth.Hooks{}, v3store.NewHostTable(), now), Bot: bot,
		HostFeatures: func() []string { return slices.Collect(maps.Keys(spec.HostFeatures)) }, Log: log, Now: now})
	doc := v3trusttest.Manifest("local/mine", "1.0.0", v3trusttest.Key("me"))
	delete(doc, "publisher")
	doc["runtime"] = v3trusttest.Doc{"type": "external"}
	doc["permissions"] = []v3trusttest.Doc{{"scope": "bot:holder", "why": v3trusttest.Doc{"en": "Hold the bot"}}}
	v, err := v3trust.LinkLocal(v3trusttest.Write(doc), nil)
	if err != nil {
		t.Fatal(err)
	}
	o := Order{Request: Request{Version: v, By: 1}, Ack: true}
	win, err := s.Window(ctx, o.Request, spec.LangEn)
	if err != nil {
		t.Fatal(err)
	}
	o.ConsentSHA256 = win.ConsentSHA256
	write := func(confirmed spec.Danger) error {
		return st.Tx(ctx, func(q *db.Queries) error { return s.write(ctx, q, o, confirmed, nil, &written{}) })
	}
	if err := write(spec.DangerSens); !errors.Is(err, v3auth.ErrStale) {
		t.Errorf("crit by the confirmation of sens: %v", err)
	}
	if err := write(spec.DangerCrit); err != nil {
		t.Errorf("crit confirmed: %v", err)
	}
}
