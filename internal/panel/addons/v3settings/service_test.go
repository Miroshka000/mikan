package v3settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/storetest"
)

const (
	daysField = `"days": {"type": "integer", "minimum": 1, "maximum": 30, "default": 7, "title": {"en": "Days"}}`
	crmField  = `"crm": {"type": "string", "format": "host", "x-mikan-egress": true, "title": {"en": "CRM"}}`
)

// The addon looks at the values before they are saved, and they are saved by what it says (§12.5):
// it takes them, or takes no work, is silent or fails the item, and they are unchecked then. The
// next save is over this one, with a rev of its own, and each leaves the addon the word of it.
func TestSaveGoesByTheAddon(t *testing.T) {
	w := newWorld(t, daysField)
	for i, c := range []struct {
		name string
		err  error
		want v3auth.Verified
	}{
		{"it takes them", nil, v3auth.VerifiedOK},
		{"it takes no work", inbox.ErrUnavailable, v3auth.VerifiedUnchecked},
		{"it is silent", inbox.ErrTimeout, v3auth.VerifiedUnchecked},
		{"it fails the item", &inbox.AnswerError{Code: "partner_down"}, v3auth.VerifiedUnchecked},
	} {
		w.addon.err = c.err
		saved, err := w.save(`{"days": 9}`, false)
		if err != nil || saved.Verified != c.want || saved.Rev != int64(i+1) || text(t, saved.Values) != `{"days":9}` || saved.GrantRev != 7 {
			t.Errorf("%s: %+v, %v", c.name, saved, err)
		}
		if w.addon.wakes != i+1 || w.count(`SELECT settings_rev_due FROM addon_runtime`) != i+1 {
			t.Errorf("%s: the addon is not told", c.name)
		}
	}
	if view := w.read(); view.Saved.Rev != 4 || !view.Saved.SavedAt.Equal(start) || view.HostDanger != 0 || !strings.Contains(string(view.Form), `"default":7`) {
		t.Errorf("the form %+v, %s", view.Saved, view.Form)
	}
}

// The addon's problems keep the values from being saved until the admin saves them over the
// problems, which stay with them (§12.5). An addon that says nothing of what is wrong is one with
// problems all the same, and force over an addon that takes the values forces nothing.
func TestSaveOverTheAddonsProblems(t *testing.T) {
	w := newWorld(t, daysField)
	problems := []v3auth.AddonProblem{{Field: "days", Code: "too_big", Message: map[string]string{"en": "At most 14"}}}
	w.addon.verdict = inbox.Verdict{Problems: problems}
	var refused *RefusedError
	if _, err := w.save(`{"days": 20}`, false); !errors.As(err, &refused) || !reflect.DeepEqual(refused.Problems, problems) {
		t.Fatalf("problems: %v", err)
	}
	if view := w.read(); view.Saved.Rev != 0 || w.addon.wakes != 0 || w.count(`SELECT count(*) FROM audit_log`) != 0 {
		t.Fatalf("saved for all the problems: %+v", view.Saved)
	}
	saved, err := w.save(`{"days": 20}`, true)
	if err != nil || saved.Verified != v3auth.VerifiedForced || !reflect.DeepEqual(w.read().Saved.Problems, problems) {
		t.Fatalf("forced %+v, %v", saved, err)
	}
	w.addon.verdict = inbox.Verdict{}
	if _, err := w.save(`{"days": 21}`, false); !errors.As(err, &refused) || len(refused.Problems) != 0 {
		t.Errorf("no word of what is wrong: %v", err)
	}
	w.addon.verdict = inbox.Verdict{Problems: []v3auth.AddonProblem{{Field: "made_up", Code: "odd"}}}
	if _, err := w.save(`{"days": 21}`, false); !errors.As(err, &refused) || refused.Problems[0].Field != "" || w.addon.verdict.Problems[0].Field == "" {
		t.Errorf("a problem of a field there is not: %v", err)
	}
	w.addon.verdict = inbox.Verdict{OK: true}
	if saved, err := w.save(`{"days": 2}`, true); err != nil || saved.Verified != v3auth.VerifiedOK || len(w.read().Saved.Problems) != 0 {
		t.Errorf("force over no problem: %+v, %v", saved, err)
	}
}

// An admin gone while the addon looks saves nothing: what came of it he never saw.
func TestSaveEndsWithItsRequest(t *testing.T) {
	w := newWorld(t, daysField)
	c, err := w.propose(`{"days": 9}`)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	w.addon.before, w.addon.err = cancel, context.Canceled
	if _, err := w.settings.Save(ctx, c, owner, true); !errors.Is(err, context.Canceled) {
		t.Errorf("gone while the addon looks: %v", err)
	}
	w.addon.err = nil
	if _, err := w.settings.Save(ctx, c, owner, true); !errors.Is(err, context.Canceled) {
		t.Errorf("gone as it answered: %v", err)
	}
	if w.read().Saved.Rev != 0 {
		t.Error("saved for nobody")
	}
}

// The addon may take half a minute, and no connection of the database, let alone a transaction,
// waits for it.
func TestNoTransactionWaitsForTheAddon(t *testing.T) {
	w := newWorld(t, daysField+","+crmField)
	inUse := -1
	w.addon.before = func() { inUse = w.st.DB.Stats().InUse }
	w.mustSave(`{"days": 9, "crm": "crm.acme.dev"}`, "crm.acme.dev")
	if inUse != 0 {
		t.Errorf("%d connections in use while the addon looks at the values", inUse)
	}
}

// What the values were checked by may change while the addon looks at them: another save, the build
// whose form they are of, and the approved update, whose form may open a host in them the admin
// approved nowhere (§4.8), refuse this one. A change of either grant alone does not, unless the save
// opens a host: then the level the admin confirmed is of a grant that is no more.
func TestSaveOfWhatChangedMeanwhile(t *testing.T) {
	const fields = daysField + "," + crmField + `, "site": {"type": "string", "format": "url", "title": {"en": "Site"}}`
	const siteOpens = `"site": {"type": "string", "format": "url", "x-mikan-egress": true, "title": {"en": "Site"}}`
	approve := func(w *world) {
		w.exec(`DELETE FROM addon_grants_v3 WHERE slot = 'next'`)
		w.slot(v3auth.SlotNext, "1.6.0", w.manifest("1.6.0", formOf(siteOpens)), 9)
	}
	for name, c := range map[string]struct {
		meanwhile func(w *world)
		values    string
		want      error
	}{
		"another save": {func(w *world) {
			w.exec(`INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, updated_at) VALUES ('subs', 1, '{}', 7, 'ok', 1)`)
		}, `{"days": 9}`, v3auth.ErrSettingsChanged},
		"another build": {(*world).takeOver, `{"days": 9}`, v3auth.ErrStale},
		"another grant of the build": {func(w *world) { w.exec(`UPDATE addon_grants_v3 SET rev = rev + 1`) },
			`{"days": 9}`, nil},
		"another grant of the build and a host": {func(w *world) { w.exec(`UPDATE addon_grants_v3 SET rev = rev + 1`) },
			`{"days": 9, "crm": "crm.acme.dev"}`, v3auth.ErrStale},
		"another grant of the update": {func(w *world) { w.exec(`UPDATE addon_grants_v3 SET rev = rev + 1 WHERE slot = 'next'`) },
			`{"days": 9}`, nil},
		"another grant of the update and a host": {func(w *world) { w.exec(`UPDATE addon_grants_v3 SET rev = rev + 1 WHERE slot = 'next'`) },
			`{"days": 9, "crm": "crm.acme.dev"}`, v3auth.ErrStale},
		"another update": {approve, `{"site": "https://crm.dev"}`, v3auth.ErrStale},
		"a removal": {func(w *world) {
			w.exec(`DELETE FROM addon_grants_v3`)
			w.exec(`UPDATE addon_installs SET state = 'removed', removed_at = 1`)
		}, `{"days": 9}`, v3auth.ErrNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, fields)
			w.slot(v3auth.SlotNext, "1.5.0", w.manifest("1.5.0", formOf(fields)), 8)
			w.addon.before = func() { c.meanwhile(w) }
			if _, err := w.save(c.values, false, "crm.acme.dev"); !errors.Is(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
			if n := w.count(`SELECT count(*) FROM audit_log`); (n == 0) != (c.want != nil) {
				t.Errorf("%d lines of the journal", n)
			}
		})
	}
}

// The first update approved while the addon looks refuses the save as another one does: nobody
// approved the host its form opens in the values.
func TestSaveBesideAnUpdateApprovedMeanwhile(t *testing.T) {
	w := newWorld(t, `"site": {"type": "string", "format": "url", "title": {"en": "Site"}}`)
	w.addon.before = func() {
		w.slot(v3auth.SlotNext, "1.5.0", w.manifest("1.5.0", formOf(`"site": {"type": "string", "format": "url", "x-mikan-egress": true, "title": {"en": "Site"}}`)), 8)
	}
	if _, err := w.save(`{"site": "https://crm.dev"}`, false); !errors.Is(err, v3auth.ErrStale) {
		t.Fatalf("%v, want %v", err, v3auth.ErrStale)
	}
	if n := w.count(`SELECT count(*) FROM audit_log`); n != 0 || w.read().Saved.Rev != 0 {
		t.Errorf("%d lines of the journal, saved %+v", n, w.read().Saved)
	}
	w.addon.before = nil
	if _, err := w.save(`{"site": "https://crm.dev"}`, false); !slices.Equal(waiting(t, err), []string{"site:crm.dev"}) {
		t.Errorf("sent again: %v, want the host to approve", err)
	}
}

// A change of settings that are no longer those the admin read is refused before the addon hears of
// it.
func TestProposalOverAnotherSave(t *testing.T) {
	w := newWorld(t, daysField)
	w.mustSave(`{"days": 9}`)
	for _, rev := range []int64{0, 2} {
		_, err := w.settings.Propose(t.Context(), Proposal{IID: iid, Rev: rev, Values: object(t, `{"days": 8}`)})
		if !errors.Is(err, v3auth.ErrSettingsChanged) {
			t.Errorf("over rev %d: %v", rev, err)
		}
	}
	if len(w.addon.offered) != 1 {
		t.Errorf("the addon was offered %q", w.addon.offered)
	}
}

// The journal says which fields a save changed and what it opened, never what to (§10.5).
func TestJournalOfASave(t *testing.T) {
	w := newWorld(t, daysField+","+crmField+`, "text": {"type": "string", "title": {"en": "Text"}}, "gone": {"type": "string", "title": {"en": "Gone"}}`)
	w.mustSave(`{"days": 9, "text": "Hello, Anna", "gone": "x"}`)
	w.mustSave(`{"days": 9, "text": "Hello", "crm": "CRM.acme.dev."}`, "crm.acme.dev")
	rows, err := w.st.DB.Query(`SELECT action, details FROM audit_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var action string
		var details sql.NullString
		if err := rows.Scan(&action, &details); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, action+" "+details.String)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`addon.settings_saved {"fields":["days","gone","text"],"rev":1,"verified":"ok"}`,
		`addon.grant_raised {"consent_sha256":"` + strings.Repeat("c", 64) + `","denied_optional":[],"rev":8}`,
		`addon.settings_saved {"fields":["crm","gone","text"],"hosts":["crm.acme.dev"],"rev":2,"verified":"ok"}`,
	}
	if !slices.Equal(lines, want) {
		t.Errorf("the journal\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// After an update both sides read what the form of the new version takes of what was saved under the
// one before: a field that is gone, of another type or out of its new bounds is empty (§12.5). The
// row stays as it was until the next save.
func TestSettingsUnderAnotherForm(t *testing.T) {
	w := newWorld(t, daysField+`, "mode": {"enum": ["a", "b"], "title": {"en": "Mode"}}, "note": {"type": "string", "title": {"en": "Note"}},
		"tags": {"type": "array", "items": {"type": "string"}, "title": {"en": "Tags"}}`)
	const saved = `{"days":21,"mode":"a","note":"n","tags":["x","y"]}`
	w.mustSave(saved)
	running := func() string {
		t.Helper()
		got, err := w.settings.Running(t.Context(), iid)
		if err != nil || got.Rev != 1 || got.Verified != v3auth.VerifiedOK {
			t.Fatalf("the addon reads %+v, %v", got, err)
		}
		return text(t, got.Values)
	}
	if got := running(); got != saved || text(t, w.read().Saved.Values) != saved {
		t.Fatalf("under its own form: %s", got)
	}
	w.slot(v3auth.SlotNext, "1.5.0", w.manifest("1.5.0", formOf(`"days": {"type": "integer", "maximum": 14, "title": {"en": "Days"}},
		"mode": {"type": "boolean", "title": {"en": "Mode"}}, "tags": {"type": "array", "items": {"type": "string"}, "title": {"en": "Tags"}},
		"fresh": {"type": "string", "title": {"en": "Fresh"}}`, "fresh")), 8)
	if got := running(); got != saved {
		t.Fatalf("while the update waits: %s", got)
	}
	w.takeOver()
	if got := running(); got != `{"tags":["x","y"]}` || text(t, w.read().Saved.Values) != got {
		t.Errorf("under the update's form: %s, the admin %s", got, text(t, w.read().Saved.Values))
	}
	if n := w.count(`SELECT count(*) FROM addon_settings_v3 WHERE values = $1::TEXT::JSONB`, saved); n != 1 {
		t.Error("the row changed without a save")
	}
	w.mustSave(`{"fresh": "new", "tags": []}`)
	if got, err := w.settings.Running(t.Context(), iid); err != nil || text(t, got.Values) != `{"fresh":"new","tags":[]}` {
		t.Errorf("saved under the update's form: %+v, %v", got, err)
	}
}

// What an addon reads is worked out once for a save and a build, however often it asks, and anew for
// another of either: the manifest is read from the database only then.
func TestRunningSettingsAreWorkedOutOnce(t *testing.T) {
	w := newWorld(t, daysField)
	manifests := 0
	watched, err := storetest.WithFault(t.Context(), w.st, func(query string) error {
		if strings.HasPrefix(query, "-- name: GetAddonGrantManifest ") {
			manifests++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer watched.Close()
	s := New(watched, nil, nil, func() time.Time { return start })
	reads := func(want string, worked int) {
		t.Helper()
		manifests = 0
		for range 3 {
			if got, err := s.Running(t.Context(), iid); err != nil || text(t, got.Values) != want {
				t.Fatalf("the addon reads %+v, %v, want %s", got, err, want)
			}
		}
		if manifests != worked {
			t.Errorf("%s: the manifest was read %d times, want %d", want, manifests, worked)
		}
	}
	reads(`{}`, 1)
	w.mustSave(`{"days": 21}`)
	reads(`{"days":21}`, 1)
	w.slot(v3auth.SlotNext, "1.5.0", w.manifest("1.5.0", formOf(`"days": {"type": "integer", "maximum": 14, "title": {"en": "Days"}}`)), 8)
	reads(`{"days":21}`, 0)
	w.takeOver()
	reads(`{}`, 1)
}

// An addon that asks many times at once right after a save, or a restart of the panel, has its values
// worked out once: matching them with the patterns of its form is long.
func TestRunningSettingsAreWorkedOutTogether(t *testing.T) {
	const together = 20
	w := newWorld(t, daysField)
	w.mustSave(`{"days": 21}`)
	var asked, manifests atomic.Int32
	all := make(chan struct{})
	watched, err := storetest.WithFault(t.Context(), w.st, func(query string) error {
		switch {
		case strings.HasPrefix(query, "-- name: GetAddonRunningSettings "):
			if asked.Add(1) == together {
				close(all)
			}
		case strings.HasPrefix(query, "-- name: GetAddonGrantManifest "):
			manifests.Add(1)
			<-all
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer watched.Close()
	s := New(watched, nil, nil, func() time.Time { return start })
	var asking sync.WaitGroup
	for range together {
		asking.Go(func() {
			if got, err := s.Running(t.Context(), iid); err != nil || fmt.Sprint(got.Values) != "map[days:21]" {
				t.Errorf("the addon reads %+v, %v", got, err)
			}
		})
	}
	asking.Wait()
	if n := manifests.Load(); n != 1 {
		t.Errorf("the values were worked out %d times", n)
	}
}

// Before the first save nobody reads a value: a default is the form's to show.
func TestSettingsBeforeTheFirstSave(t *testing.T) {
	w := newWorld(t, daysField)
	got, err := w.settings.Running(t.Context(), iid)
	if err != nil || got.Rev != 0 || got.Verified != v3auth.VerifiedUnchecked || text(t, got.Values) != "{}" {
		t.Errorf("the addon reads %+v, %v", got, err)
	}
	if saved := w.read().Saved; saved.Rev != 0 || text(t, saved.Values) != "{}" || !saved.SavedAt.IsZero() {
		t.Errorf("the admin reads %+v", saved)
	}
}

// An addon that asks its admin for nothing has no settings, and one with secrets alone has some,
// though no form: its values are none.
func TestSettingsOfAnAddonWithoutAForm(t *testing.T) {
	w := newWorld(t, daysField)
	bare := w.manifest("1.5.0", "")
	w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, bare)
	if _, err := w.settings.Read(t.Context(), iid); !errors.Is(err, ErrNoSettings) {
		t.Errorf("the form: %v", err)
	}
	if _, err := w.settings.Propose(t.Context(), Proposal{IID: iid}); !errors.Is(err, ErrNoSettings) {
		t.Errorf("a save: %v", err)
	}
	if _, err := w.settings.Check(t.Context(), iid); !errors.Is(err, ErrNoSettings) {
		t.Errorf("a check: %v", err)
	}
	if got, err := w.settings.Running(t.Context(), iid); err != nil || got.Rev != 0 || text(t, got.Values) != "{}" {
		t.Errorf("the addon reads %+v, %v", got, err)
	}

	w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, w.manifest("1.6.0", `, "secrets": {"token": {"title": {"en": "Token"}}}`))
	if view := w.read(); view.Form != nil || text(t, view.Saved.Values) != "{}" {
		t.Errorf("secrets alone: %s, %+v", view.Form, view.Saved)
	}
	var problems *ProblemsError
	if _, err := w.save(`{"days": 1}`, true); !errors.As(err, &problems) || problems.Problems[0] != (Problem{Path: "days", Code: "unknown"}) {
		t.Errorf("a value of no form: %v", err)
	}
	if saved := w.mustSave(`{}`); saved.Rev != 1 {
		t.Errorf("a save of no value: %+v", saved)
	}
}

// An installation that is not there, or is removed, has no form, no settings and nothing to check.
func TestSettingsOfNoInstallation(t *testing.T) {
	w := newWorld(t, daysField)
	if _, err := w.settings.Read(t.Context(), "none"); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("the form: %v", err)
	}
	if _, err := w.settings.Propose(t.Context(), Proposal{IID: "none"}); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("a save: %v", err)
	}
	if _, err := w.settings.Check(t.Context(), "none"); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("a check: %v", err)
	}
	if _, err := w.settings.Running(t.Context(), "none"); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("the addon: %v", err)
	}
}

// A manifest this panel's rules no longer take has no form to fill in, and the admin reads why; the
// addon, which runs, reads its values as they were saved.
func TestSettingsOfAManifestThePanelRefuses(t *testing.T) {
	w := newWorld(t, daysField)
	w.mustSave(`{"days": 9}`)
	w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1`, w.manifest("1.5.0", `, "later": true`))
	var refused *spec.InstallError
	if _, err := w.settings.Read(t.Context(), iid); !errors.As(err, &refused) || refused.Code != "manifest_invalid" {
		t.Errorf("the form: %v", err)
	}
	if got, err := w.settings.Running(t.Context(), iid); err != nil || text(t, got.Values) != `{"days":9}` {
		t.Errorf("the addon reads %+v, %v", got, err)
	}
}

// The button «Check» gives what the addon answered, and its silence as it is.
func TestCheckAsksTheAddon(t *testing.T) {
	w := newWorld(t, daysField)
	w.addon.check = v3auth.CheckOutcome{Status: v3auth.CheckWarn, Problems: []v3auth.AddonProblem{{Code: "slow"}, {Field: "days", Code: "few"}, {Field: "x", Code: "odd"}},
		At: start}
	want := v3auth.CheckOutcome{Status: v3auth.CheckWarn, Problems: []v3auth.AddonProblem{{Code: "slow"}, {Field: "days", Code: "few"}, {Code: "odd"}}, At: start}
	if got, err := w.settings.Check(t.Context(), iid); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	w.addon.err = inbox.ErrTimeout
	if _, err := w.settings.Check(t.Context(), iid); !errors.Is(err, inbox.ErrTimeout) {
		t.Errorf("a silent addon: %v", err)
	}
}

// A panel whose inbox does not run saves what nobody checks, and has nobody to ask.
func TestSettingsWithoutAnInbox(t *testing.T) {
	w := newWorld(t, daysField)
	w.settings.addon = New(w.st, nil, nil, nil).addon
	if saved := w.mustSave(`{"days": 9}`); saved.Verified != v3auth.VerifiedUnchecked {
		t.Errorf("saved %+v", saved)
	}
	if _, err := w.settings.Check(t.Context(), iid); !errors.Is(err, inbox.ErrUnavailable) {
		t.Errorf("a check: %v", err)
	}
}

// The form goes to the admin's page as its author ordered it, with the words made safe to show.
func TestFormIsShownAsItsAuthorWroteIt(t *testing.T) {
	w := newWorld(t, `"b": {"type": "string", "title": {"en": "B\u202e"}}, "a": {"type": "string", "title": {"en": "A"}}`)
	const want = `{"type":"object","properties":{"b":{"type":"string","title":{"en":"B"}},"a":{"type":"string","title":{"en":"A"}}},"required":[]}`
	var form json.RawMessage = w.read().Form
	if got := strings.ReplaceAll(string(form), " ", ""); got != want {
		t.Errorf("form %s, want %s", got, want)
	}
}
