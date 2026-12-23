package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"mikan/internal/panel/events"
	"mikan/internal/panel/store/db"
)

// A folder or a group that is deleted leaves its subscriptions changed, and the addons are told
// of each: a group's are those of its tariffs too, but not one with a group of its own.
func TestDeletedPlacesAreTold(t *testing.T) {
	w := newBareV3World(t)
	ctx := context.Background()
	in, ofTariff, elsewhere := w.addUser("in"), w.addUser("of the tariff"), w.addUser("elsewhere")
	folder := w.insertID(`INSERT INTO user_folders (name, created_at) VALUES ('f', 1) RETURNING id`)
	group := w.insertID(`INSERT INTO user_groups (name, created_at) VALUES ('g', 1) RETURNING id`)
	other := w.insertID(`INSERT INTO user_groups (name, created_at) VALUES ('o', 1) RETURNING id`)
	w.exec(`UPDATE users SET folder_id = $1 WHERE id = $2`, folder, in)
	w.exec(`INSERT INTO user_group_tariffs (tariff_id, group_id) SELECT tariff_id, $1 FROM users WHERE id = $2`, group, ofTariff)
	w.exec(`INSERT INTO user_group_members (user_id, group_id) VALUES ($1, $2), ($3, $4)`, in, group, elsewhere, other)
	var after int64
	for _, c := range []struct {
		path, changed string
		users         []int64
	}{
		{fmt.Sprintf("/api/v1/folders/%d", folder), "folder", []int64{in}},
		{fmt.Sprintf("/api/v1/groups/%d", group), "groups", []int64{in, ofTariff}},
	} {
		if got := w.admin(http.MethodDelete, c.path, ""); got.status != http.StatusNoContent {
			t.Fatalf("%s: %+v", c.path, got)
		}
		evs, err := w.st.Q.ListAddonEvents(ctx, db.ListAddonEventsParams{After: after, Types: []string{events.UserUpdated}, Lim: 10})
		if err != nil || len(evs) != len(c.users) {
			t.Fatalf("%s: %d events, %v", c.path, len(evs), err)
		}
		for i, e := range evs {
			if after = e.ID; e.UserID.Int64 != c.users[i] || e.Data != `{"changed":["`+c.changed+`"],"by":"admin"}` {
				t.Errorf("%s: %+v", c.path, e)
			}
		}
	}
}
