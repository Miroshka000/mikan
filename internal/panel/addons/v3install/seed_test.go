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

// refusingHost takes what it is asked to run with err.
type refusingHost struct {
	v3auth.Host // the rest is not asked
	err         error
}

func (h *refusingHost) Apply(context.Context, v3auth.HostApply) error { return h.err }

func (h *refusingHost) Retract(context.Context, string) error { return nil }

// A new installation is seeded once its grant is there, and an approval of the build it has is not: the
// admin's settings are its own by then. What the host does not take gives back what the seed took, and
// a seed that fails installs nothing.
func TestNewInstallationsAreSeeded(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`); err != nil {
		t.Fatal(err)
	}
	now, log := func() time.Time { return time.Unix(1_800_000_000, 0) }, slog.New(slog.DiscardHandler)
	host := &refusingHost{}
	var seedErr error
	seeded := 0
	put := func(q *db.Queries, value string) error {
		return q.SetSetting(ctx, db.SetSettingParams{Key: "addon.old", Value: value})
	}
	left := func() string {
		value, err := st.Q.GetSetting(ctx, "addon.old")
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	s := New(Deps{Store: st, Grants: v3store.NewGrants(v3auth.Hooks{}, v3store.NewHostTable(), now), Host: host,
		HostFeatures: func() []string { return slices.Collect(maps.Keys(spec.HostFeatures)) }, Log: log, Now: now,
		Bot: holder.New(holder.Deps{Store: st, Settings: settings.New(st.Q), LinkCode: func(string) bool { return false }, Log: log, Now: now}),
		Seed: func(ctx context.Context, q *db.Queries, iid string) (Unseed, error) {
			if _, err := q.GetAddonGrantSlot(ctx, db.GetAddonGrantSlotParams{Iid: iid, Slot: string(v3auth.SlotCurrent)}); err != nil {
				t.Errorf("seeded without a grant: %v", err)
			}
			seeded++
			if err := put(q, "taken"); err != nil {
				return nil, err
			}
			return func(_ context.Context, q *db.Queries) error { return put(q, "given back") }, seedErr
		}})
	if err := put(st.Q, "keys"); err != nil {
		t.Fatal(err)
	}
	doc := v3trusttest.Manifest("local/mine", "1.0.0", v3trusttest.Key("me"))
	delete(doc, "publisher")
	doc["runtime"] = v3trusttest.Doc{"type": "external"}
	v, err := v3trust.LinkLocal(v3trusttest.Write(doc), nil)
	if err != nil {
		t.Fatal(err)
	}
	install := func() error {
		o := Order{Request: Request{Version: v, By: 1}, Ack: true, Confirm: func(context.Context, spec.Danger) error { return nil }}
		win, err := s.Window(ctx, o.Request, spec.LangEn)
		if err != nil {
			t.Fatal(err)
		}
		o.ConsentSHA256 = win.ConsentSHA256
		_, err = s.Install(ctx, o)
		return err
	}
	failed := errors.New("no key to seal them with")
	for _, step := range []struct {
		name          string
		seed, host    error
		want          error
		left          string
		seeded, stand int
	}{
		{"a seed that fails", failed, nil, failed, "keys", 1, 0},
		{"a host that does not take it", nil, errors.New("the disk is full"), ErrHostFailed, "given back", 2, 0},
		{"installed", nil, nil, nil, "taken", 3, 1},
		{"approved again", nil, nil, nil, "taken", 3, 1},
	} {
		seedErr, host.err = step.seed, step.host
		if err := install(); !errors.Is(err, step.want) {
			t.Fatalf("%s: %v", step.name, err)
		}
		var stand int
		if err := st.DB.QueryRowContext(ctx, `SELECT count(*) FROM addon_installs`).Scan(&stand); err != nil {
			t.Fatal(err)
		}
		if left() != step.left || seeded != step.seeded || stand != step.stand {
			t.Errorf("%s: the settings of v1 are %q, seeded %d times, %d installations", step.name, left(), seeded, stand)
		}
	}
}
