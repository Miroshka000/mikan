package v3store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// inForce names the manifest of the world's build in force.
func inForce() string { return sha256Hex(manifestBody(worldRef, "1.4.0")) }

// saveSettings saves in for the world's installation by the admin 1 in a transaction of its own.
func (w *grantWorld) saveSettings(in SettingsSave) (v3auth.SavedSettings, error) {
	var saved v3auth.SavedSettings
	err := w.tx(func(q *db.Queries) error {
		var err error
		saved, err = w.putSettings(q, in)
		return err
	})
	return saved, err
}

// putSettings is saveSettings in q. What in leaves out is of a first save the addon took.
func (w *grantWorld) putSettings(q *db.Queries, in SettingsSave) (v3auth.SavedSettings, error) {
	in.IID, in.By = worldIID, 1
	if in.ManifestSHA256 == "" {
		in.ManifestSHA256 = inForce()
	}
	if in.Verified == "" {
		in.Verified = v3auth.VerifiedOK
	}
	return NewSettings(w.st.Q, w.clock).Save(context.Background(), q, in)
}

// settings is what the admin's side reads of the world's installation.
func (w *grantWorld) settings() FormState {
	w.t.Helper()
	state, err := NewSettings(w.st.Q, w.clock).State(context.Background(), worldIID)
	if err != nil {
		w.t.Fatal(err)
	}
	return state
}

// A save takes the place of the one its admin read, with a rev of its own; of two over one, the
// second is refused, and so is one from before an installation anew. The numbers stay as they were
// written, an id past what a float64 holds too. The addon is due to hear of the last save alone.
func TestSettingsAreSavedOverWhatWasRead(t *testing.T) {
	w := newGrantWorld(t)
	if state := w.settings(); state.Saved.Rev != 0 || state.Saved.Values != nil || state.Saved.Verified != v3auth.VerifiedUnchecked {
		t.Fatalf("before the first save %+v", state.Saved)
	}
	first := map[string]any{"days": json.Number("7"), "id": json.Number("9007199254740993"), "hosts": []any{"acme.dev"}, "on": true}
	saved, err := w.saveSettings(SettingsSave{Values: first})
	want := v3auth.SavedSettings{Rev: 1, Values: first, GrantRev: 1, Verified: v3auth.VerifiedOK, SavedAt: worldStart}
	if err != nil || !reflect.DeepEqual(saved, want) {
		t.Fatalf("the first save %+v, %v, want %+v", saved, err, want)
	}
	want.Problems = []v3auth.AddonProblem{}
	if got := w.settings().Saved; !reflect.DeepEqual(got, want) {
		t.Fatalf("read back %+v, want %+v", got, want)
	}

	w.wait(time.Minute)
	if _, err := w.saveSettings(SettingsSave{BaseRev: 1, Values: map[string]any{"days": json.Number("9")}}); err != nil {
		t.Fatal(err)
	}
	for _, base := range []int64{0, 1, 3} {
		if _, err := w.saveSettings(SettingsSave{BaseRev: base, Values: map[string]any{}}); !errors.Is(err, v3auth.ErrSettingsChanged) {
			t.Errorf("a save over rev %d: %v", base, err)
		}
	}
	got := w.settings().Saved
	if got.Rev != 2 || got.Values["days"] != json.Number("9") || len(got.Values) != 1 || !got.SavedAt.Equal(worldStart.Add(time.Minute)) {
		t.Errorf("after the second save %+v", got)
	}
	if due := dueOnly(t, NewRuntimes(w.st.Q), worldIID); due.SettingsRev != 2 {
		t.Errorf("the addon is to hear of rev %d", due.SettingsRev)
	}
}

// The line of a save says who saved what of the form and what it opens, never a value; a save that
// is refused writes neither.
func TestSettingsAreInTheJournal(t *testing.T) {
	w := newGrantWorld(t)
	problems := []v3auth.AddonProblem{{Field: "days", Code: "too_big", Message: map[string]string{"en": "At most 30"}}}
	if _, err := w.saveSettings(SettingsSave{Values: map[string]any{"days": json.Number("31"), "crm": "crm.acme.dev"}, Verified: v3auth.VerifiedForced,
		Problems: problems, Fields: []string{"crm", "days"}, Hosts: []string{"crm.acme.dev"}}); err != nil {
		t.Fatal(err)
	}
	if got := w.settings().Saved; got.Verified != v3auth.VerifiedForced || !reflect.DeepEqual(got.Problems, problems) {
		t.Errorf("a forced save %+v", got)
	}
	if _, err := w.saveSettings(SettingsSave{BaseRev: 1, Values: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.saveSettings(SettingsSave{BaseRev: 1, Values: map[string]any{}}); err == nil {
		t.Fatal("a save over an old rev")
	}
	want := []string{`1 addon subs {"fields":["crm","days"],"hosts":["crm.acme.dev"],"rev":1,"verified":"forced"}`,
		`1 addon subs {"fields":[],"rev":2,"verified":"ok"}`}
	if got := auditLines(t, w.st, "addon.settings_saved"); !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
}

// The values are saved by the form they were checked by: once an update's build is in force, or
// another change of the grant took the rev on, the save goes by what is there under the lock.
func TestSettingsGoByTheBuildInForce(t *testing.T) {
	w := newGrantWorld(t)
	next := addManifest(t, w.st, worldRef, "1.5.0")
	w.approve(v3auth.SlotNext, "sha256:next", next, readAll())
	state := w.settings()
	if state.Install.Grant.ManifestSHA256 != inForce() || string(state.Manifest) != string(manifestBody(worldRef, "1.4.0")) ||
		state.Install.Next == nil || string(state.NextManifest) != string(manifestBody(worldRef, "1.5.0")) {
		t.Fatalf("with an update approved: %+v", state)
	}
	raised, err := w.change(true, 1, readAll())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.saveSettings(SettingsSave{Values: map[string]any{}}); !errors.Is(err, v3auth.ErrStale) {
		t.Fatalf("by the form in force alone: %v", err)
	}
	if saved, err := w.saveSettings(SettingsSave{Next: state.Install.Next, Values: map[string]any{}}); err != nil || saved.GrantRev != raised {
		t.Fatalf("after a raise to %d: %+v, %v", raised, saved, err)
	}
	w.run(2, "sha256:next")
	w.session(2)
	if _, err := w.saveSettings(SettingsSave{BaseRev: 1, Values: map[string]any{}}); !errors.Is(err, v3auth.ErrStale) {
		t.Fatalf("by the form of the build before: %v", err)
	}
	if _, err := w.saveSettings(SettingsSave{BaseRev: 1, ManifestSHA256: next, Values: map[string]any{}}); err != nil {
		t.Fatalf("by the form in force: %v", err)
	}
	if state := w.settings(); string(state.Manifest) != string(manifestBody(worldRef, "1.5.0")) || state.NextManifest != nil {
		t.Fatalf("with the update in force: %+v", state)
	}
}

// The addon reads the values with the manifest of the build in force, and before the first save
// none, of rev 0. A removed installation has neither, on either side, nor has one of protocol 2.
func TestRunningSettings(t *testing.T) {
	w := newGrantWorld(t)
	ctx, s := context.Background(), NewSettings(w.st.Q, w.clock)
	want := RunningSettings{Values: "{}", Verified: v3auth.VerifiedUnchecked, ManifestSHA256: inForce()}
	if got, err := s.Running(ctx, worldIID); err != nil || got != want {
		t.Fatalf("before the first save %+v, %v", got, err)
	}
	if body, err := s.Manifest(ctx, want.ManifestSHA256); err != nil || string(body) != string(manifestBody(worldRef, "1.4.0")) {
		t.Fatalf("its manifest %s, %v", body, err)
	}
	if _, err := w.saveSettings(SettingsSave{Values: map[string]any{"id": json.Number("9007199254740993")}, Verified: v3auth.VerifiedForced}); err != nil {
		t.Fatal(err)
	}
	want = RunningSettings{Rev: 1, Values: `{"id": 9007199254740993}`, Verified: v3auth.VerifiedForced, ManifestSHA256: inForce()}
	if got, err := s.Running(ctx, worldIID); err != nil || got != want {
		t.Fatalf("saved %+v, %v", got, err)
	}
	addInstall(t, w.st, "legacy", 2)
	if err := w.tx(func(q *db.Queries) error { return removeInWorld(w, q) }); err != nil {
		t.Fatal(err)
	}
	for _, iid := range []string{worldIID, "legacy", "none"} {
		if _, err := s.Running(ctx, iid); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("the addon %s: %v", iid, err)
		}
		if _, err := s.State(ctx, iid); !errors.Is(err, v3auth.ErrNotFound) {
			t.Errorf("the form of %s: %v", iid, err)
		}
	}
	if _, err := w.saveSettings(SettingsSave{Values: map[string]any{}}); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("a save of a removed one: %v", err)
	}
}

// Two saves at once over one rev: one is written, and the other told so.
func TestSettingsSavedTwiceAtOnce(t *testing.T) {
	w := newGrantWorld(t)
	done := make(chan error, 2)
	for _, days := range []string{"1", "2"} {
		go func() {
			_, err := w.saveSettings(SettingsSave{Values: map[string]any{"days": json.Number(days)}})
			done <- err
		}()
	}
	errs := []error{<-done, <-done}
	slices.SortFunc(errs, func(a, b error) int {
		if a == nil {
			return -1
		}
		return 1
	})
	if errs[0] != nil || !errors.Is(errs[1], v3auth.ErrSettingsChanged) {
		t.Fatalf("two at once: %v", errs)
	}
	if got := w.settings().Saved; got.Rev != 1 {
		t.Fatalf("rev %d", got.Rev)
	}
}

// Settings saved while the installation is being removed wait for the removal and find it done, and
// a removal that comes while they are saved waits for them and takes them along (§9.4): nothing is
// left for the pair installed again.
func TestSettingsAndARemovalAtOnce(t *testing.T) {
	save := func(w *grantWorld, q *db.Queries) error {
		_, err := w.putSettings(q, SettingsSave{Values: map[string]any{}})
		return err
	}
	for name, c := range map[string]struct {
		first, second func(*grantWorld, *db.Queries) error
		want          error
	}{
		"the removal first": {removeInWorld, save, v3auth.ErrNotFound},
		"the save first":    {save, removeInWorld, nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := newGrantWorld(t)
			tx := beginSerializable(t, w.st)
			if err := c.first(w, w.st.Q.WithTx(tx)); err != nil {
				t.Fatal(err)
			}
			second := make(chan error, 1)
			go func() { second <- w.tx(func(q *db.Queries) error { return c.second(w, q) }) }()
			waitBlocked(t, w.st, tx, second)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-second; !errors.Is(err, c.want) {
				t.Errorf("the second: %v, want %v", err, c.want)
			}
			if n := countRows(t, w.st, `SELECT count(*) FROM addon_settings_v3`); n != 0 {
				t.Errorf("%d settings of a removed installation", n)
			}
		})
	}
}

// The kinds of x-mikan-ref name objects of the panel's own tables: an id that is there is not
// missing, and neither another id nor an object of another kind stands for it.
func TestMissingPanelObjects(t *testing.T) {
	st := openStore(t)
	exec(t, st, `INSERT INTO tariffs (id, name, duration_days, created_at) VALUES (11, 'Month', 30, 1)`)
	exec(t, st, `INSERT INTO user_groups (id, name, created_at) VALUES (12, 'Friends', 1)`)
	exec(t, st, `INSERT INTO user_folders (id, name, created_at) VALUES (13, 'Work', 1)`)
	exec(t, st, `INSERT INTO nodes (id, name, created_at, updated_at) VALUES (14, 'Paris', 1, 1)`)
	exec(t, st, `INSERT INTO inbounds (id, node_id, name, preset, port, created_at, updated_at) VALUES (15, 14, 'tls', 'vless', '443', 1, 1)`)
	kinds := []string{"tariff", "group", "folder", "node", "inbound"}
	missing := func(ids ...int64) []db.ListMissingPanelObjectsRow {
		t.Helper()
		rows, err := st.Q.ListMissingPanelObjects(context.Background(), db.ListMissingPanelObjectsParams{Kinds: kinds, Ids: ids})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if got := missing(11, 12, 13, 14, 15); len(got) != 0 {
		t.Errorf("missing of those there are: %+v", got)
	}
	if got := missing(12, 13, 14, 15, 11); len(got) != len(kinds) {
		t.Errorf("missing of the ids of other kinds: %+v", got)
	}
	kinds = []string{"segment"}
	if got := missing(11); len(got) != 1 {
		t.Errorf("a kind without objects: %+v", got)
	}
}
