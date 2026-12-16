package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/auth"
)

// adminGet is a read of the admin's session on the main listener.
func (w *v3World) adminGet(path string) addonAnswer {
	return call(w.via(v3Peer, false), http.MethodGet, path, "", "Cookie", auth.CookieName+"="+w.cookie)
}

// foundUsers are the ids and the total of an answer of GET /api/v1/users, failing the test
// on anything but 200.
func foundUsers(t *testing.T, name string, got addonAnswer) ([]int64, int) {
	t.Helper()
	if got.status != http.StatusOK {
		t.Fatalf("%s: %d %s", name, got.status, got.body)
	}
	var body struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal([]byte(got.body), &body); err != nil {
		t.Fatalf("%s: %v (%s)", name, err, got.body)
	}
	ids := []int64{}
	for _, u := range body.Items {
		ids = append(ids, u.ID)
	}
	return ids, body.Total
}

// usersPath is the users list searched by q.
func usersPath(q string) string { return "/api/v1/users?q=" + url.QueryEscape(q) }

// An addon's search of the users looks only through what its grant opens: the tags always,
// the name with pii. Contact, note and the values of the users' own fields are class admin:
// the total and the ids found would tell them past the projection, a character at a time
// (operations/users.yaml, list-users). The admin searches them as before.
func TestAddonV3SearchSkipsAdminFields(t *testing.T) {
	w := newV3World(t)
	alice, bob := w.addUser("alice", "vip"), w.addUser("bob")
	w.exec(`UPDATE users SET contact = 'alice.buyer@mail.example', note = 'owes 500 rub' WHERE id = $1`, alice)
	passport := w.insertID(`INSERT INTO custom_fields (scope, key, label, kind, created_at) VALUES ('user', 'passport', 'Passport', 'text', 1) RETURNING id`)
	w.exec(`INSERT INTO user_field_values (user_id, field_id, value) VALUES ($1, $2, '4510 123456')`, bob, passport)

	w.grant(readUsers(addonauth.ClassPII), nil)
	// "alice alice.buyer@" is the name as an anchor, then the contact's start.
	for q, holder := range map[string]int64{"owes 500": alice, "alice.buyer@": alice, "mail.example": alice, "alice alice.buyer@": alice, "4510 1234": bob} {
		if ids, total := foundUsers(t, "addon "+q, w.addon(http.MethodGet, usersPath(q), "")); len(ids) != 0 || total != 0 {
			t.Errorf("addon q=%q finds %v (total %d) by a field of class admin", q, ids, total)
		}
		if ids, total := foundUsers(t, "admin "+q, w.adminGet(usersPath(q))); !slices.Equal(ids, []int64{holder}) || total != 1 {
			t.Errorf("admin q=%q finds %v (total %d), want [%d]", q, ids, total, holder)
		}
	}
	for _, q := range []string{"alice", "vip", "ALICE"} {
		got := w.addon(http.MethodGet, usersPath(q), "")
		if ids, total := foundUsers(t, "addon with pii "+q, got); !slices.Equal(ids, []int64{alice}) || total != 1 {
			t.Errorf("addon with pii q=%q finds %v (total %d), want [%d]", q, ids, total, alice)
		}
		if strings.Contains(got.body, "buyer") || strings.Contains(got.body, "owes") {
			t.Errorf("addon with pii q=%q: the answer holds a field of class admin: %s", q, got.body)
		}
	}

	// Without pii the search is by the tags alone, not refused.
	w.grant(readUsers(), nil)
	if ids, total := foundUsers(t, "addon without pii by tag", w.addon(http.MethodGet, usersPath("vip"), "")); !slices.Equal(ids, []int64{alice}) || total != 1 {
		t.Errorf("addon without pii q=vip finds %v (total %d), want [%d]", ids, total, alice)
	}
	for _, q := range []string{"alice", "bob", "owes 500", "4510"} {
		if ids, total := foundUsers(t, "addon without pii "+q, w.addon(http.MethodGet, usersPath(q), "")); len(ids) != 0 || total != 0 {
			t.Errorf("addon without pii q=%q finds %v (total %d)", q, ids, total)
		}
	}
}
