package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// A client's own reset through the API: PATCH sets it and the next reset follows, a reset
// the panel does not know is refused at its field.
func TestUserResetThroughTheAPI(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	in := &createUserInput{}
	in.Body.Name, in.Body.TariffID = "a", tariffs[2].ID
	created, err := h.createUser(ctx, in)
	if err != nil || created.Body.ResetStrategy != "none" || created.Body.ResetsAt != nil {
		t.Fatalf("created on the tariff without limits: %+v %v", created, err)
	}
	patch := &patchUserInput{ID: created.Body.ID}
	month := "month_start"
	patch.Body.ResetStrategy = &month
	out, err := h.updateUser(ctx, patch)
	if err != nil || out.Body.ResetStrategy != month || out.Body.ResetsAt == nil {
		t.Fatalf("the client's own reset: %+v %v", out, err)
	}
	bad := "weekly"
	patch.Body.ResetStrategy = &bad
	if _, err := h.updateUser(ctx, patch); err == nil {
		t.Fatal("an unknown reset was taken")
	} else if status, location, code := refusalOf(err); status != http.StatusUnprocessableEntity || location != "body.reset_strategy" || code != "bad_reset_strategy" {
		t.Fatalf("an unknown reset: %d %s %s", status, location, code)
	}
}

// A user's PATCH: 0 takes the folder, the group or the billing day away; a rename goes to the
// journal with the name before; the own fields alone are written without the user's row and
// go to the journal by key; what is refused writes nothing.
func TestUserPatchThroughTheAPI(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	tariffs, _ := st.Q.ListTariffs(ctx)
	in := &createUserInput{}
	in.Body.Name, in.Body.TariffID = "a", tariffs[1].ID
	created, err := h.createUser(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	id := created.Body.ID
	f, err := st.Q.CreateFolder(ctx, db.CreateFolderParams{Name: "f", Color: "gray", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.Q.CreateGroup(ctx, db.CreateGroupParams{Name: "g", Color: "gray", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	folder, group := f.ID, g.ID
	for _, field := range []db.CreateCustomFieldParams{
		{Scope: "user", Key: "phone", Label: "Phone", Kind: "text", Class: fieldAdmin, CreatedAt: 1},
		{Scope: "user", Key: "order_no", Label: "Order", Kind: "text", Class: fieldAdmin, CreatedAt: 1},
	} {
		if _, err := st.Q.CreateCustomField(ctx, field); err != nil {
			t.Fatal(err)
		}
	}
	patch := func(user int64, set func(*patchUserInput)) (*userOutput, error) {
		in := &patchUserInput{ID: user}
		set(in)
		return h.updateUser(ctx, in)
	}
	// journal is how many updates of the user the journal holds and the details of the last
	// one, "-" without details.
	journal := func() (int, string) {
		t.Helper()
		rows, err := st.Q.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 100})
		if err != nil {
			t.Fatal(err)
		}
		n, last := 0, ""
		for _, r := range rows {
			if r.Action != "user.update" {
				continue
			}
			if r.TargetType.String != "user" || r.TargetID.String != strconv.FormatInt(id, 10) {
				t.Fatalf("an update of %s %s", r.TargetType.String, r.TargetID.String)
			}
			if n == 0 {
				last = "-"
				if r.Details.Valid {
					last = r.Details.String
				}
			}
			n++
		}
		return n, last
	}
	// written is when the user's row was written last.
	written := func() int64 {
		t.Helper()
		u, err := st.Q.GetUser(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return u.UpdatedAt
	}

	day, zero := int64(15), int64(0)
	out, err := patch(id, func(in *patchUserInput) {
		in.Body.FolderID, in.Body.GroupID, in.Body.BillingDay = &folder, &group, &day
	})
	if err != nil || out.Body.FolderID == nil || *out.Body.FolderID != folder || out.Body.GroupID == nil || *out.Body.GroupID != group ||
		out.Body.BillingDay == nil || *out.Body.BillingDay != day {
		t.Fatalf("into the folder and the group, paying on the 15th: %+v %v", out, err)
	}
	if n, last := journal(); n != 1 || last != "-" {
		t.Fatalf("the journal of the move: %d %s", n, last)
	}
	out, err = patch(id, func(in *patchUserInput) { in.Body.FolderID, in.Body.GroupID, in.Body.BillingDay = &zero, &zero, &zero })
	if err != nil || out.Body.FolderID != nil || out.Body.GroupID != nil || out.Body.BillingDay != nil {
		t.Fatalf("0 takes them away: %+v %v", out, err)
	}

	b := "b"
	if out, err := patch(id, func(in *patchUserInput) { in.Body.Name = &b }); err != nil || out.Body.Name != b {
		t.Fatalf("renamed: %+v %v", out, err)
	}
	if n, last := journal(); n != 3 || last != `{"name":"b","name_was":"a"}` {
		t.Fatalf("the journal of the rename: %d %s", n, last)
	}
	if _, err := patch(id, func(in *patchUserInput) { in.Body.Name = &b }); err != nil {
		t.Fatal(err)
	}
	if n, last := journal(); n != 4 || last != "-" {
		t.Fatalf("the same name again: %d %s", n, last)
	}

	// The own fields alone leave the user's row as it was.
	before := written()
	now = now.Add(time.Hour)
	fields := map[string]string{"phone": "+7 900", "order_no": "42"}
	out, err = patch(id, func(in *patchUserInput) { in.Body.CustomFields = fields })
	if err != nil || !maps.Equal(out.Body.CustomFields, fields) || written() != before {
		t.Fatalf("the own fields: %+v %v", out, err)
	}
	if n, last := journal(); n != 5 || last != `{"custom_fields":["order_no","phone"]}` {
		t.Fatalf("the journal of the own fields: %d %s", n, last)
	}
	if _, err := patch(id, func(in *patchUserInput) { in.Body.CustomFields = map[string]string{} }); err != nil || written() != before {
		t.Fatalf("no own fields: %v", err)
	}
	if n, last := journal(); n != 6 || last != "-" {
		t.Fatalf("the journal of no own fields: %d %s", n, last)
	}
	c := "c"
	out, err = patch(id, func(in *patchUserInput) { in.Body.Name, in.Body.CustomFields = &c, map[string]string{"phone": ""} })
	if err != nil || out.Body.Name != c || !maps.Equal(out.Body.CustomFields, map[string]string{"order_no": "42"}) || written() != now.Unix() {
		t.Fatalf("renamed with a field cleared: %+v %v", out, err)
	}
	if n, last := journal(); n != 7 || last != `{"custom_fields":["phone"],"name":"c","name_was":"b"}` {
		t.Fatalf("the journal of the rename with a field: %d %s", n, last)
	}
	// A body with nothing in it still writes the row.
	now = now.Add(time.Hour)
	if _, err := patch(id, func(*patchUserInput) {}); err != nil || written() != now.Unix() {
		t.Fatalf("an empty body: %v", err)
	}
	if n, last := journal(); n != 8 || last != "-" {
		t.Fatalf("the journal of an empty body: %d %s", n, last)
	}

	for name, r := range map[string]struct {
		user           int64
		set            func(*patchUserInput)
		status         int
		location, code string
	}{
		"an end after 9999": {id, func(in *patchUserInput) { in.Body.ExpiresAt = ptrTo(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)) },
			http.StatusUnprocessableEntity, "body.expires_at", "bad_expiry"},
		"an end before year 0": {id, func(in *patchUserInput) { in.Body.ExpiresAt = ptrTo(time.Date(-1, 1, 1, 0, 0, 0, 0, time.UTC)) },
			http.StatusUnprocessableEntity, "body.expires_at", "bad_expiry"},
		"an unknown field": {id, func(in *patchUserInput) { in.Body.Name, in.Body.CustomFields = &b, map[string]string{"nope": "1"} },
			http.StatusUnprocessableEntity, "body.custom_fields.nope", "unknown_field"},
		"an unknown user renamed":  {9999, func(in *patchUserInput) { in.Body.Name = &b }, http.StatusNotFound, "", "not_found"},
		"an unknown user's fields": {9999, func(in *patchUserInput) { in.Body.CustomFields = fields }, http.StatusNotFound, "", "not_found"},
	} {
		if _, err := patch(r.user, r.set); err == nil {
			t.Errorf("%s was taken", name)
		} else if status, location, code := refusalOf(err); status != r.status || location != r.location || code != r.code {
			t.Errorf("%s: %d %s %s", name, status, location, code)
		}
	}
	if n, _ := journal(); n != 8 || written() != now.Unix() {
		t.Fatalf("the refusals wrote: %d updates, the row at %d", n, written())
	}
	if got, err := h.getUser(ctx, &userIDInput{ID: id}); err != nil || got.Body.Name != c || !maps.Equal(got.Body.CustomFields, map[string]string{"order_no": "42"}) {
		t.Fatalf("after the refusals: %+v %v", got, err)
	}
}

// A rename fails before anything is written when the old name cannot be read: the journal
// would keep it as a rename from no name.
func TestUserRenameWithoutTheOldNameWritesNothing(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	h, st, _ := lifecycleEnv(t, &now)
	ctx := context.Background()
	tariffs, err := st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	in := &createUserInput{}
	in.Body.Name, in.Body.TariffID = "a", tariffs[1].ID
	created, err := h.createUser(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	id := created.Body.ID
	// Only the first read of the user fails, the one of the name it had: the update reads the
	// row again on its own transaction, and that read goes through.
	broken := errors.New("the database fails")
	reads := 0
	faulty, err := storetest.WithFault(ctx, st, func(query string) error {
		if strings.HasPrefix(query, "-- name: GetUser ") {
			reads++
			if reads == 1 {
				return broken
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer faulty.Close()
	h.d.Users = domain.NewUsers(faulty, domain.NewPool(faulty, h.d.Now), noChanges{}, h.d.Now)

	b := "b"
	patch := &patchUserInput{ID: id}
	patch.Body.Name = &b
	if _, err := h.updateUser(ctx, patch); !errors.Is(err, broken) {
		t.Fatalf("a rename without the old name: %v", err)
	}
	if u, err := st.Q.GetUser(ctx, id); err != nil || u.Name != "a" {
		t.Fatalf("the failed rename was written: %+v %v", u, err)
	}
	rows, err := st.Q.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Action == "user.update" {
			t.Fatalf("the failed rename was journaled: %s", r.Details.String)
		}
	}
}
