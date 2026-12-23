package v3store

import (
	"context"
	"slices"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

func TestObjectSources(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "other", 3)
	access := NewObjectAccess(st.Q)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	exec(t, st, `INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at) VALUES
		('subs', 'user', '10', 'interaction', $1), ('subs', 'user', '10', 'slot', $2), ('subs', 'user', '11', 'interaction', $2)`,
		now.Unix()+60, now.Unix())
	// Recorded twice, as a retried transaction would: one row, no error.
	for range 2 {
		if err := st.Tx(ctx, func(q *db.Queries) error {
			return access.RecordOwn(ctx, q, "subs", []v3auth.ObjectKey{{Kind: "user", ID: "10"}})
		}); err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range []struct {
		iid, id string
		want    []v3auth.AccessSource
	}{
		{"subs", "10", []v3auth.AccessSource{v3auth.AccessInteraction, v3auth.AccessOwn}}, // the slot ended at now
		{"subs", "11", []v3auth.AccessSource{}},                                           // the interaction ended at now
		{"other", "10", []v3auth.AccessSource{}},                                          // another installation's access is not its
	} {
		got, err := access.Sources(ctx, c.iid, "user", c.id, now)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s user %s: sources = %v, want %v", c.iid, c.id, got, c.want)
		}
	}
	got, err := access.Sources(ctx, "subs", "account", "10", now)
	if err != nil || len(got) != 0 {
		t.Fatalf("another kind with the same id: %v, %v", got, err)
	}
}

// An own object stays open only while the transaction that created it stands.
func TestRecordOwnRollsBackWithTheAction(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	access := NewObjectAccess(st.Q)
	ctx := context.Background()
	err := st.Tx(ctx, func(q *db.Queries) error {
		if err := access.RecordOwn(ctx, q, "subs", []v3auth.ObjectKey{{Kind: "user", ID: "12"}}); err != nil {
			return err
		}
		return context.Canceled // the action failed after the record
	})
	if err == nil {
		t.Fatal("the transaction did not fail")
	}
	got, err := access.Sources(ctx, "subs", "user", "12", time.Now())
	if err != nil || len(got) != 0 {
		t.Fatalf("sources = %v, %v; want none", got, err)
	}
}

func TestIsContactWithinWindow(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "other", 3)
	exec(t, st, `INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ('subs', 42, 100, 1000)`)
	access := NewObjectAccess(st.Q)
	ctx := context.Background()
	for _, c := range []struct {
		iid   string
		tg    int64
		since int64
		want  bool
	}{
		{"subs", 42, 1000, true},
		{"subs", 42, 1001, false}, // wrote before the window
		{"subs", 43, 0, false},
		{"other", 42, 0, false}, // wrote to another addon
	} {
		got, err := access.IsContact(ctx, c.iid, c.tg, time.Unix(c.since, 0))
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s tg %d since %d: %v, want %v", c.iid, c.tg, c.since, got, c.want)
		}
	}
}
