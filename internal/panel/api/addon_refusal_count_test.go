package api

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/v3auth"
)

// counted is what the panel has counted of the addon by now, a line a row, and starts anew.
func (w *v3World) counted() string {
	w.t.Helper()
	w.gate.Activity.Flush()
	rows, err := w.st.DB.QueryContext(w.t.Context(), `SELECT kind, what, detail, calls, objects FROM addon_activity WHERE iid = $1 ORDER BY kind, what, detail`, v3IID)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var kind, what, detail string
		var calls, objects int
		if err := rows.Scan(&kind, &what, &detail, &calls, &objects); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s %s %s %d %d", kind, what, detail, calls, objects))
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	w.exec(`DELETE FROM addon_activity`)
	return strings.Join(out, "\n")
}

// What an addon reads of personal data is a row of the scope and the selector with the number of the
// subscriptions, and a refusal one of its code and operation, whoever refuses: the listener, the grant,
// the check of the body or the handler (§6.9). One that comes before the token has told who asks names no
// operation: there are as many as the contract has.
func TestAddonActivityIsCounted(t *testing.T) {
	w := newOpenWorld(t)
	w.gate.Activity = activity.NewRecorder(w.st.Q, slog.New(slog.DiscardHandler), w.now)
	const list, all = "/api/v1/users?limit=500", addonauth.SelectorAll
	user := fmt.Sprintf("/api/v1/users/%d", w.ids["own"])
	pii := []addonauth.FieldClass{addonauth.ClassPII}
	users := len(w.ids)
	for _, c := range []struct {
		name         string
		scope        string
		fields       []addonauth.FieldClass
		selector     addonauth.Selector
		method, path string
		body         string
		headers      []string
		status       int
		want         string
	}{
		{name: "a list", scope: "users:read", fields: pii, selector: all, method: http.MethodGet, path: list, status: http.StatusOK,
			want: fmt.Sprintf("read users:read all 1 %d", users)},
		{name: "a list without pii", scope: "users:read", selector: all, method: http.MethodGet, path: list, status: http.StatusOK},
		{name: "an object", scope: "users:read", fields: pii, selector: addonauth.SelectorOwn, method: http.MethodGet, path: user, status: http.StatusOK,
			want: "read users:read own 1 1"},
		{name: "out of the grant", scope: "traffic.detail:read", selector: all, method: http.MethodGet, path: user, status: http.StatusForbidden,
			want: "refused scope_denied get-user 1 0"},
		{name: "by the handler", scope: "users:read", selector: all, method: http.MethodGet, path: list + "&cursor=x", status: http.StatusUnprocessableEntity,
			want: "refused 422 list-users 1 0"},
		{name: "by the check of the body", scope: "users:read", selector: all, method: http.MethodPost, path: "/api/v1/users/batch-get", body: `{"ids": "x"}`,
			status: http.StatusUnprocessableEntity, want: "refused 422 batch-get-users 1 0"},
		{name: "before the token", scope: "users:read", selector: all, method: http.MethodGet, path: list,
			headers: []string{"Authorization", "Bearer mk_x"}, status: http.StatusForbidden, want: "refused admin_credential_refused other 1 0"},
	} {
		w.give(c.scope, v3auth.Segment{}, c.fields, c.selector)
		got := w.addon(c.method, c.path, c.body, c.headers...)
		if got.status != c.status {
			t.Errorf("%s: %d %s, want %d", c.name, got.status, got.body, c.status)
		}
		if counted := w.counted(); counted != c.want {
			t.Errorf("%s: counted %q, want %q", c.name, counted, c.want)
		}
	}
}
