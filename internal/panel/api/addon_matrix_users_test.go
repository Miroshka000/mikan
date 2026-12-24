package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// addonBoost is a boost an addon may give: one of no speed limit has no volume to spend a budget by.
const addonBoost = `{"speed_mbps": 100, "volume_bytes": 1073741824}`

// matrixUserReads are what is read of a subscription, of its account and of the report of its app.
var matrixUserReads = []matrixOp{
	{op: "get-user", objects: usersInReach},
	{op: "user-traffic", objects: usersInReach},
	{op: "user-nodes", objects: usersInReach},
	{op: "user-grants", objects: usersInReach},
	{op: "user-pools", objects: usersInReach},
	{op: "device-bans", objects: usersInReach},
	{op: "user-bound-devices", objects: usersInReach},
	{op: "user-happ-link", objects: usersInReach},
	{op: "user-sub-preview", body: `{"user_agent": "clash-verge/v2.4.0", "headers": []}`, objects: usersInReach},
	{op: "user-app-reports", objects: usersInReach},
	{op: "user-devices", objects: usersInReach},
	{op: "user-online", objects: usersInReach},
	{op: "user-sites", objects: usersInReach},
	{op: "user-sub-log", objects: usersInReach},
	{op: "get-user-grants-left", objects: usersInReach},
	{op: "get-user-unbind-state", objects: usersInReach},
	{op: "get-user-reissue-state", objects: usersInReach},
	{op: "get-user-annotations", objects: usersInReach},
	{op: "get-app-report", objects: reportsInReach},
	// An account the panel has not met has the balance of one that never topped it up.
	{op: "get-balance", objects: accountsInReach, missing: http.StatusOK},
}

// matrixUserChanges are the changes of a subscription itself, of its devices and of its access.
var matrixUserChanges = []matrixOp{
	{op: "put-user-annotations", objects: usersInReach},
	{op: "update-user", objects: usersInReach},
	{op: "rename-device", objects: usersInReach},
	{op: "delete-user", objects: usersInReach},
	{op: "revoke-user-boost", objects: usersInReach},
	{op: "unbind-device", objects: usersInReach},
	{op: "ban-device", objects: usersInReach},
	{op: "unban-device", objects: usersInReach},
	{op: "reissue-user", objects: usersInReach},
	{op: "reset-user-connections", objects: usersInReach},
	{op: "lift-torrent-ban", objects: usersInReach},
}

// matrixUserGifts are what an addon gives a subscription or its account.
var matrixUserGifts = []matrixOp{
	{op: "extend-user", objects: usersInReach},
	{op: "grant-traffic", objects: usersInReach},
	{op: "grant-user-boost", objects: usersInReach, body: addonBoost},
	{op: "clear-next-tariff", objects: usersInReach},
	{op: "set-next-tariff", objects: usersInReach},
	{op: "set-user-pools", objects: usersInReach},
	{op: "reset-user-traffic", objects: usersInReach},
	{op: "credit-account-balance", objects: handlesInReach},
}

// usersInReach makes the subscription every selector reaches: its own (own), its subscriber
// a contact (contacts) with a live interaction (subject), tagged for the segment; and one
// of another subscriber, out of reach until but.
func usersInReach(w *matrixWorld) matrixObjects {
	users, _ := peopleInReach(w)
	return users
}

// accountsInReach are the subscribers of usersInReach by their tg_id, and one with no subscription.
func accountsInReach(w *matrixWorld) matrixObjects {
	_, accounts := peopleInReach(w)
	return accounts
}

// peopleInReach are usersInReach and accountsInReach of the same two subscribers.
func peopleInReach(w *matrixWorld) (users, accounts matrixObjects) {
	in, out := w.addUser("in", matrixTag), w.addUser("out")
	// Room for the devices of several calls, and a speed a boost has something to add to.
	w.exec(`UPDATE users SET device_limit = 10, speed_limit = 50 WHERE id IN ($1, $2)`, in, out)
	w.own(v3auth.ResourceUser, in)
	account, stranger := int64(1_000_000)+in, int64(1_000_000)+out
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1), ($3, $4, 1)`, in, account, out, stranger)
	now := w.now().Unix()
	w.exec(`INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, $2, $3, $3)`, v3IID, account, now)
	w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at) VALUES ($1, 'account', $2::BIGINT::TEXT, 'interaction', $3)`, v3IID, account, now+3600)
	w.own(v3auth.ResourceAccount, account)
	but := func(sel addonauth.Selector) { w.allBut(sel, out, stranger, nil) }
	return matrixObjects{in: in, out: out, missing: int64(matrixMissing), but: but}, matrixObjects{in: account, out: stranger, missing: int64(matrixMissing), but: but}
}

// handlesInReach are accountsInReach by the handles the installation was given, and one it was not.
func handlesInReach(w *matrixWorld) matrixObjects {
	accounts := accountsInReach(w)
	in, out := accounts.in.(int64), accounts.out.(int64)
	handles, err := v3store.NewHandles(w.st.Q).Of(w.t.Context(), v3IID, []int64{in, out})
	if err != nil {
		w.t.Fatal(err)
	}
	return matrixObjects{in: handles[in], out: handles[out], missing: "acc_AAAAAAAAAAAAAAAAAAAA", but: accounts.but}
}

// reportsInReach are a report of each subscription of usersInReach.
func reportsInReach(w *matrixWorld) matrixObjects {
	users := usersInReach(w)
	report := func(user any) int64 {
		return w.insertID(`INSERT INTO app_reports (user_id, at, app, agent, ip, os, os_version, model, text, logs)
			VALUES ($1, 1, 'mikan/1.5.0', '', '198.51.100.7', '', '', '', '', '') RETURNING id`, user)
	}
	return matrixObjects{in: report(users.in), out: report(users.out), missing: int64(matrixMissing), but: users.but}
}

// The path of a subscription in reach opens no device and no ban of another's: the object the grant is
// held to is the subscription, and the rest of the path is held to it by the handler.
func TestAddonReachesNoDeviceOfAnotherSubscription(t *testing.T) {
	w := newMatrixWorld(t)
	users := usersInReach(w)
	theirs := w.fixturesOf(t, map[string]any{v3auth.ResourceUser: users.out})
	banned, bound := theirs.get("ban"), theirs.device("tablet-0123456789")
	kept := func() int64 {
		return w.count(`SELECT (SELECT count(*) FROM bound_devices WHERE user_id = $1 AND name = '') + 10 * (SELECT count(*) FROM device_bans WHERE user_id = $1)`, users.out)
	}
	before := kept()
	for _, c := range []struct {
		scope, method, path string
		body                string
	}{
		{"users:write", http.MethodPatch, fmt.Sprintf("/bound-devices/%d", bound), `{"name": "mine now"}`},
		{"users:moderate", http.MethodDelete, fmt.Sprintf("/bound-devices/%d", bound), ""},
		{"users:moderate", http.MethodPost, fmt.Sprintf("/bound-devices/%d/ban", bound), ""},
		{"users:moderate", http.MethodDelete, fmt.Sprintf("/device-bans/%d", banned), ""},
	} {
		w.grant(matrixGrant(c.scope, addonauth.SelectorOwn), nil)
		if got := w.addon(c.method, userPath(users.in.(int64))+c.path, c.body); got.status != http.StatusNotFound {
			t.Errorf("%s %s: %d %s", c.method, c.path, got.status, got.body)
		}
	}
	if after := kept(); after != before || before != 11 {
		t.Errorf("the other's devices and bans: %d, were %d, want 11", after, before)
	}
}
