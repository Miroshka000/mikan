package api

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// The selectors of the matrix, each granted alone.
var matrixSelectors = []addonauth.Selector{addonauth.SelectorAll, addonauth.SelectorOwn, addonauth.SelectorContacts,
	addonauth.SelectorSubject, addonauth.SelectorSegment}

const (
	matrixTag     = "vip"
	matrixAccount = 42 // the subscriber of the object in reach
	matrixOutside = 43 // another subscriber's account
	matrixMissing = 1 << 40
)

// matrixObjects are the ids of one resource the matrix calls an operation with: one every
// selector reaches, one only all reaches, and one that does not exist.
type matrixObjects struct{ in, out, missing int64 }

// matrixOp is one operation of the matrix. objects makes its objects; a destructive operation
// makes them anew for every selector. missingUnderAll is what the handler itself answers for
// an object that does not exist once all lets the call through. fields are the classes the
// operation requires; excluded the selectors its contract takes no object by.
type matrixOp struct {
	op, method, path, body string
	ok                     int
	objects                func(w *v3World) matrixObjects
	missingUnderAll        int
	fields                 []addonauth.FieldClass
	excluded               []addonauth.Selector
}

// usersInReach makes the subscription every selector reaches: its own (own), its subscriber
// a contact (contacts) with a live interaction (subject), tagged for the segment; and one
// of another subscriber no selector but all reaches.
func usersInReach(w *v3World) matrixObjects {
	in, out := w.addUser("in", matrixTag), w.addUser("out")
	w.own(v3auth.ResourceUser, in)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1), ($3, $4, 1)`, in, matrixAccount, out, matrixOutside)
	now := w.now().Unix()
	w.exec(`INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, $2, $3, $3)`, v3IID, matrixAccount, now)
	w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at) VALUES ($1, 'account', $2, 'interaction', $3)`,
		v3IID, strconv.Itoa(matrixAccount), now+3600)
	w.own(v3auth.ResourceAccount, matrixAccount)
	return matrixObjects{in: in, out: out, missing: matrixMissing}
}

// catalogObjects makes an object of a catalog the installation created and one it did not.
func catalogObjects(kind, insert string) func(w *v3World) matrixObjects {
	return func(w *v3World) matrixObjects {
		n := w.keyCount.Add(1)
		in := w.insertID(insert, fmt.Sprintf("in%d", n))
		out := w.insertID(insert, fmt.Sprintf("out%d", n))
		w.own(kind, in)
		return matrixObjects{in: in, out: out, missing: matrixMissing}
	}
}

// accountsInReach are the subscribers of usersInReach by their tg_id, and one with no
// subscription.
func accountsInReach(*v3World) matrixObjects {
	return matrixObjects{in: matrixAccount, out: matrixOutside, missing: matrixMissing}
}

// reportsInReach are a report of the subscription of usersInReach and one of the other. The reports
// are closed to a community addon, so it makes the installation a verified one.
func reportsInReach(w *v3World) matrixObjects {
	w.exec(`UPDATE addon_installs SET tier = 'verified' WHERE iid = $1`, v3IID)
	report := func(tgID int64) int64 {
		return w.insertID(`INSERT INTO app_reports (user_id, at, app, agent, ip, os, os_version, model, text, logs)
			SELECT user_id, 1, 'mikan/1.5.0', '', '198.51.100.7', '', '', '', '', '' FROM tg_links WHERE tg_id = $1 RETURNING id`, tgID)
	}
	return matrixObjects{in: report(matrixAccount), out: report(matrixOutside), missing: matrixMissing}
}

var matrixOps = []matrixOp{
	{op: "get-user", method: http.MethodGet, path: "/api/v1/users/%d", ok: http.StatusOK, missingUnderAll: http.StatusNotFound},
	{op: "user-traffic", method: http.MethodGet, path: "/api/v1/users/%d/traffic", ok: http.StatusOK, missingUnderAll: http.StatusNotFound},
	{op: "update-user", method: http.MethodPatch, path: "/api/v1/users/%d", body: `{"name":"renamed"}`, ok: http.StatusOK, missingUnderAll: http.StatusNotFound},
	{op: "get-balance", method: http.MethodGet, path: "/api/v1/balances/%d", ok: http.StatusOK, missingUnderAll: http.StatusOK,
		fields: []addonauth.FieldClass{addonauth.ClassPII}, excluded: []addonauth.Selector{addonauth.SelectorOwn},
		objects: accountsInReach},
	{op: "archive-tariff", method: http.MethodDelete, path: "/api/v1/tariffs/%d", ok: http.StatusNoContent, missingUnderAll: http.StatusNotFound,
		objects: catalogObjects(v3auth.ResourceTariff, `INSERT INTO tariffs (name, duration_days, created_at) VALUES ($1, 30, 1) RETURNING id`)},
	{op: "delete-promocode", method: http.MethodDelete, path: "/api/v1/promocodes/%d", ok: http.StatusNoContent, missingUnderAll: http.StatusNotFound,
		objects: catalogObjects(v3auth.ResourcePromocode, `INSERT INTO promo_codes (code, type, value, created_at) VALUES ($1, 'days', 7, 1) RETURNING id`)},
	{op: "delete-campaign", method: http.MethodDelete, path: "/api/v1/campaigns/%d", ok: http.StatusNoContent, missingUnderAll: http.StatusNotFound,
		objects: catalogObjects(v3auth.ResourceCampaign, `INSERT INTO campaigns (code, name, created_at) VALUES ($1, $1, 1) RETURNING id`)},
	{op: "get-app-report", method: http.MethodGet, path: "/api/v1/app-reports/%d", ok: http.StatusOK, missingUnderAll: http.StatusNotFound,
		fields: []addonauth.FieldClass{addonauth.ClassPII}, objects: reportsInReach},
}

// The matrix «operation × selector × object» of §19 step 3 on the real API and database: an
// object answers when the one selector granted reaches it and the scope allows that selector
// for the operation; any other answers 404 object_denied, the same as one that does not exist.
// A selector the operation excludes answers 403 object_denied whatever the object.
func TestAddonV3ObjectMatrix(t *testing.T) {
	w := newV3World(t)
	shared := usersInReach(w)
	for _, m := range matrixOps {
		mark, ok := addonauth.MarkOf(m.op)
		if !ok || mark.Object == nil {
			t.Fatalf("%s: no mark with an object", m.op)
		}
		for _, sel := range matrixSelectors {
			objects := shared
			if m.objects != nil {
				objects = m.objects(w)
			}
			w.grant(matrixGrant(mark.Scope, sel, m.fields), map[string]v3auth.Segment{mark.Scope: {Tags: []string{matrixTag}}})
			name := m.op + "/" + string(sel)
			excluded := slices.Contains(m.excluded, sel)
			refusal := http.StatusNotFound
			if excluded {
				refusal = http.StatusForbidden
			}
			usable := !excluded && slices.Contains(spec.Scopes[mark.Scope].Objects, spec.Selector(sel))
			all := !excluded && sel == addonauth.SelectorAll
			checkMatrixCall(t, name+"/in reach", w, m, objects.in, usable, m.ok, refusal)
			checkMatrixCall(t, name+"/out of reach", w, m, objects.out, all, m.ok, refusal)
			checkMatrixCall(t, name+"/missing", w, m, objects.missing, all, m.missingUnderAll, refusal)
		}
	}
}

// A call that names no object is open as the contract lists it: a list of objects to every selector but
// subject and event, which open single ones, a total to all alone, and what holds no object to any.
func TestAddonListsOpenByTheirKind(t *testing.T) {
	ops := registeredOps(t)
	kinds := map[addonauth.ListKind]int{}
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		mark, _ := addonauth.MarkOf(id)
		if mark.Lists == "" {
			continue
		}
		kinds[mark.Lists]++
		for _, sel := range spec.Scopes[mark.Scope].Objects {
			stored := matrixGrant(mark.Scope, addonauth.Selector(sel), nil)[mark.Scope]
			p := v3auth.Principal{Tier: addonauth.TierOfficial, Grant: addonauth.Grant{mark.Scope: {Objects: stored.Objects, Limits: stored.Limits}}}
			want := addonauth.Selector(sel) == addonauth.SelectorAll || mark.Lists == addonauth.ListsNone ||
				listsObjects(mark.Lists) && addonauth.Selector(sel) != addonauth.SelectorSubject && addonauth.Selector(sel) != addonauth.SelectorEvent
			if got := addonMayCall(ops[id], p); got != want {
				t.Errorf("%s (lists: %s) under %s{%s}: open %t, want %t", id, mark.Lists, mark.Scope, sel, got, want)
			}
		}
	}
	for _, kind := range []addonauth.ListKind{addonauth.ListsUsers, addonauth.ListsAll, addonauth.ListsNone} {
		if kinds[kind] == 0 {
			t.Errorf("no registered operation has lists: %s", kind)
		}
	}
}

// matrixGrant is scope with sel alone, the classes fields and every counted budget of the scope open.
func matrixGrant(scope string, sel addonauth.Selector, fields []addonauth.FieldClass) map[string]v3store.StoredPermission {
	limits := map[string]int64{}
	for _, l := range spec.Scopes[scope].Limits {
		limits[l.Name] = 1000
	}
	return map[string]v3store.StoredPermission{scope: {Objects: []addonauth.Selector{sel}, Fields: fields, Limits: limits}}
}

// checkMatrixCall calls m on id: through, the handler answers passed; otherwise the call is
// refused with the status refusal and object_denied before the handler runs.
func checkMatrixCall(t *testing.T, name string, w *v3World, m matrixOp, id int64, through bool, passed, refusal int) {
	t.Helper()
	got := w.addon(m.method, fmt.Sprintf(m.path, id), m.body)
	switch {
	case through && got.status != passed:
		t.Errorf("%s: %d %s, want %d", name, got.status, got.body, passed)
	case !through && (got.status != refusal || got.detail != "object_denied"):
		t.Errorf("%s: %d %s, want %d object_denied", name, got.status, got.body, refusal)
	}
}
