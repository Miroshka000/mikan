package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/events"
	"mikan/internal/panel/subpage"
	"mikan/internal/panel/subsrc"
	addonspec "mikan/spec/addons"
)

// The selectors of the matrix, each granted alone. An event opens an object only to the call its key
// names (TestAddonEventOpensOneGrantAlone), so here it opens none.
var matrixSelectors = []addonauth.Selector{addonauth.SelectorAll, addonauth.SelectorOwn, addonauth.SelectorContacts,
	addonauth.SelectorSubject, addonauth.SelectorSegment, addonauth.SelectorEvent}

const (
	matrixTag     = "vip"
	matrixMissing = 1 << 40 // the id of no object
	matrixOther   = "inst2" // another installation of the same publisher
)

// matrixObjects are the ids of one resource the matrix calls an operation with: one every
// selector reaches, one the selector granted does not, and one that does not exist.
type matrixObjects struct {
	in, out, missing any
	// but has every selector but sel reach out, and every one of another installation (allBut).
	but func(sel addonauth.Selector)
}

// matrixOp is one operation of the matrix. objects makes its objects, anew for every selector when the
// operation changes something; its body and the rest of its path are then those of
// testdata/action_calls.json.
type matrixOp struct {
	op string
	// body is that of a read that takes one, and of a change two objects do not both take from the
	// table: @n in it is the number of the call.
	body    string
	objects func(w *matrixWorld) matrixObjects
	// missing is what the handler itself answers of an object that does not exist once the grant lets
	// the call through; zero: 404.
	missing int
}

// matrixTables are the operations of the matrix by their area, each table with a world of its own.
var matrixTables = map[string][]matrixOp{"reads of users": matrixUserReads, "changes of users": matrixUserChanges, "gifts to users": matrixUserGifts,
	"nodes": matrixNodeOps, "catalog": matrixCatalogOps}

// matrixWorld is v3World with nodes behind it and the calls of testdata/action_calls.json, whose
// fixtures are made over the same panel.
type matrixWorld struct {
	*v3World
	calls    map[string]actionCall
	fixtures *actionWorld
}

func newMatrixWorld(t *testing.T) *matrixWorld {
	t.Helper()
	w := matrixOver(t, newV3World(t, wholePanel))
	w.balance(true)
	// Some of the scopes are closed to a community addon whatever its grant.
	w.exec(`UPDATE addon_installs SET tier = 'verified' WHERE iid = $1`, v3IID)
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT $2, 'acme/inst2', publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, 1, 1 FROM addon_installs WHERE iid = $1`, v3IID, matrixOther)
	return w
}

// matrixOver is the matrix's world over the panel of v.
func matrixOver(t *testing.T, v *v3World) *matrixWorld {
	t.Helper()
	w := &matrixWorld{v3World: v, calls: map[string]actionCall{}}
	for _, c := range loadActionCalls(t) {
		if _, there := w.calls[c.Op]; !there && !c.refused() {
			w.calls[c.Op] = c
		}
	}
	w.fixtures = &actionWorld{st: w.st, handler: w.handler, users: w.users, devices: domain.NewDevices(w.st, domain.NewPool(w.st, w.now), noChanges{}, w.now),
		credentials: map[string]string{"Cookie": auth.CookieName + "=" + w.cookie, "X-CSRF-Token": w.csrf}}
	return w
}

// made is an object of the fixture name.
func (w *matrixWorld) made(name string) int64 { return w.fixturesOf(w.t, nil).id(name) }

// fixturesOf are the fixtures of one call, made now, with own among them already.
func (w *matrixWorld) fixturesOf(t *testing.T, own map[string]any) *actionFixtures {
	w.fixtures.clock.Store(w.clock.Load())
	f := &actionFixtures{w: w.fixtures, t: t, made: map[string]any{}}
	maps.Copy(f.made, own)
	return f
}

// allBut has every selector but sel reach the subscription user of account, and every selector of
// another installation: what a grant of sel opens by mistake of the rest it opens here. made are
// what is made of the subscription, by kind, which own reaches one by one.
func (w *matrixWorld) allBut(sel addonauth.Selector, user, account int64, made map[string]int64) {
	w.t.Helper()
	const soon = 3600
	kinds, ids := []string{v3auth.ResourceUser, v3auth.ResourceAccount}, []int64{user, account}
	for kind, id := range made {
		kinds, ids = append(kinds, kind), append(ids, id)
	}
	now := w.now().Unix()
	w.exec(`DELETE FROM addon_object_access a USING unnest($1::TEXT[], $2::BIGINT[]) o(kind, id) WHERE a.kind = o.kind AND a.object_id = o.id::TEXT`, kinds, ids)
	w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source) SELECT i.iid, o.kind, o.id::TEXT, 'own'
		FROM addon_installs i, unnest($1::TEXT[], $2::BIGINT[]) o(kind, id) WHERE i.iid <> $3 OR $4::BOOLEAN`, kinds, ids, v3IID, sel != addonauth.SelectorOwn)
	w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at) SELECT i.iid, o.kind, o.id::TEXT, o.source, $5::BIGINT
		FROM addon_installs i, (VALUES ($1, $2::BIGINT, 'interaction'), ($3, $4::BIGINT, 'slot')) o(kind, id, source) WHERE i.iid <> $6 OR $7::BOOLEAN`,
		v3auth.ResourceAccount, account, v3auth.ResourceUser, user, now+soon, v3IID, sel != addonauth.SelectorSubject)
	w.exec(`DELETE FROM addon_contacts WHERE tg_id = $1`, account)
	w.exec(`INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) SELECT iid, $1::BIGINT, $2::BIGINT, $2::BIGINT
		FROM addon_installs WHERE iid <> $3 OR $4::BOOLEAN`, account, now, v3IID, sel != addonauth.SelectorContacts)
	tags := `["` + matrixTag + `"]`
	if sel == addonauth.SelectorSegment {
		tags = "[]"
	}
	w.exec(`UPDATE users SET tags = $2 WHERE id = $1`, user, tags)
}

// wholePanel puts behind the API of w the nodes and what answers of a subscription.
func wholePanel(w *v3World, d *Deps) {
	withAnsweringNodes(w.t, d)
	config := subsrc.ConfigDeps{Settings: d.Settings, Q: w.st.Q, Pages: subpage.NewService(w.st.Q), Log: d.Log, Now: w.now, SubBase: d.SubBase}
	subs := subsrc.NewHandler(w.st, func(ctx context.Context) (subsrc.Config, error) { return subsrc.LoadConfig(ctx, config) }, nil, w.now, d.Devices, false)
	d.HappLink, d.SubPreview, d.ServerNames = subs.HappLink, subs.PreviewUser, subs.ServerNames
	d.RoutesPreview, d.CheckTemplate, d.TemplatePreview = subs.Preview, subs.CheckTemplate, subs.PreviewTemplate
}

// The matrix «operation × selector × object» of §16.12 on the real API and database: an object
// answers when the one selector granted reaches it and the scope allows that selector for the
// operation; any other is 404 object_denied before the handler runs, the same for one every other
// selector reaches as for one that does not exist. A selector the operation excludes answers 403
// object_denied whatever the object. A scope without selectors opens every object there is.
func TestAddonV3ObjectMatrix(t *testing.T) {
	excluded := map[string][]string{}
	for _, op := range objectOps(t) {
		excluded[op.Op] = op.ExcludedObjects
	}
	for area, ops := range matrixTables {
		t.Run(area, func(t *testing.T) {
			t.Parallel()
			w := newMatrixWorld(t)
			for _, m := range ops {
				t.Run(m.op, func(t *testing.T) { w.holds(t, m, excluded[m.op]) })
			}
		})
	}
}

// Every operation of the contract that names an object is in one table of the matrix: a new one fails
// here until it is.
func TestAddonMatrixCoversObjectOps(t *testing.T) {
	in := map[string]int{}
	for _, m := range slices.Concat(slices.Collect(maps.Values(matrixTables))...) {
		in[m.op]++
	}
	for _, op := range objectOps(t) {
		if in[op.Op] != 1 {
			t.Errorf("%s names an object and is in the matrix %d times, want once", op.Op, in[op.Op])
		}
		delete(in, op.Op)
	}
	for id := range in {
		t.Errorf("%s of the matrix names no object in the contract", id)
	}
}

// objectOps are the operations of the contract that name one object under a scope.
func objectOps(t *testing.T) []addonspec.Operation {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out []addonspec.Operation
	for _, f := range c.Operations {
		for _, op := range f.Operations {
			if op.Object != nil && op.Scope != "" {
				out = append(out, op)
			}
		}
	}
	for _, op := range addonOnlyOps(c) {
		if op.Object != nil && op.Scope != "" {
			out = append(out, addonspec.Operation{Op: op.Op, Object: op.Object, Scope: op.Scope})
		}
	}
	if len(out) == 0 {
		t.Fatal("no operation of the contract names an object")
	}
	return out
}

// matrixCheck is one call of the matrix and what must come of it.
type matrixCheck struct {
	name    string
	id, own any  // the object, and the one the rest of the call is of
	through bool // the grant opens id to the call, and the handler answers status
	closed  bool // the operation takes no object by the selector
	status  int
}

// holds calls m on each of its objects under every selector granted alone.
func (w *matrixWorld) holds(t *testing.T, m matrixOp, excluded []string) {
	mark := mustMark(t, m.op)
	scope := spec.Scopes[mark.Scope]
	w.token = w.session(v3Peer, v3Bootstrap(1)) // it lives fifteen minutes, and each call takes a second
	selectors := matrixSelectors
	if len(scope.Objects) == 0 {
		selectors = []addonauth.Selector{""}
	}
	for _, sel := range scope.Objects {
		if !slices.Contains(selectors, addonauth.Selector(sel)) {
			t.Errorf("the matrix has no object %s reaches", sel)
		}
	}
	var objects matrixObjects
	refusal := "" // the one body of every 404 of the operation
	for i, sel := range selectors {
		if i == 0 || mark.Idempotency {
			objects = m.objects(w)
		}
		if objects.but != nil {
			objects.but(sel)
		}
		w.grant(matrixGrant(mark.Scope, sel), map[string]v3auth.Segment{mark.Scope: {Tags: []string{matrixTag}}})
		closed := slices.Contains(excluded, string(sel))
		usable := sel == "" || !closed && sel != addonauth.SelectorEvent && slices.Contains(scope.Objects, spec.Selector(sel))
		all := sel == "" || usable && sel == addonauth.SelectorAll
		for _, c := range []matrixCheck{
			{name: "in reach", id: objects.in, own: objects.in, through: usable, status: w.succeeds(m)},
			{name: "out of reach", id: objects.out, own: objects.out, through: all, status: w.succeeds(m)},
			{name: "missing", id: objects.missing, own: objects.in, through: all, status: cmp.Or(m.missing, http.StatusNotFound)},
		} {
			if c.id != nil { // without selectors nothing is out of reach
				c.name, c.closed = string(sel)+"/"+c.name, closed
				w.check(t, m, mark, c, &refusal)
			}
		}
	}
}

// check makes the call c of m. A refusal comes before the handler, and the 404 of an object the grant
// does not open is refusal to the letter.
func (w *matrixWorld) check(t *testing.T, m matrixOp, mark addonauth.Mark, c matrixCheck, refusal *string) {
	t.Helper()
	path, body := w.request(t, m, mark, c.own, c.id)
	before := w.handled.Load()
	got := w.addon(mark.Method, path, body)
	ran := w.handled.Load() != before
	if c.through {
		if got.status != c.status || !ran {
			t.Errorf("%s: %d %s, want %d of the handler (it ran: %t)", c.name, got.status, got.body, c.status, ran)
		}
		return
	}
	if ran {
		t.Errorf("%s: refused once the handler had run", c.name)
	}
	if c.closed {
		expect(t, c.name, got, http.StatusForbidden, "object_denied")
		return
	}
	expect(t, c.name, got, http.StatusNotFound, "object_denied")
	if *refusal == "" {
		*refusal = got.body
	}
	if got.body != *refusal {
		t.Errorf("%s: refused with %s, another with %s", c.name, got.body, *refusal)
	}
}

// succeeds is the status of m done.
func (w *matrixWorld) succeeds(m matrixOp) int {
	if c, changes := w.calls[m.op]; changes {
		return c.Status
	}
	return http.StatusOK
}

// request is the path and the body of m on the object id, with everything else they name of the object
// own: a device of another subscription would be refused for its own sake.
func (w *matrixWorld) request(t *testing.T, m matrixOp, mark addonauth.Mark, own, id any) (path, body string) {
	t.Helper()
	f := w.fixturesOf(t, map[string]any{mark.Object.Resource: own})
	c, changes := w.calls[m.op]
	params := map[string]string{mark.Object.Name: "$" + mark.Object.Resource}
	if changes {
		params = maps.Clone(c.Path)
	}
	switch {
	case m.body != "":
		body = strings.ReplaceAll(m.body, "@n", strconv.FormatInt(w.keyCount.Add(1), 10))
	case c.Body != nil:
		raw, err := json.Marshal(f.fill(c.Body))
		if err != nil {
			t.Fatal(err)
		}
		body = string(raw)
	}
	if id != own {
		params[mark.Object.Name] = fmt.Sprint(id)
	}
	if mark.Object.From == "query" {
		return mark.Path + "?" + mark.Object.Name + "=" + fmt.Sprint(f.fill(params[mark.Object.Name])), body
	}
	return f.path(mark.Path, params), body
}

// An event the installation was given opens the grant that names it and nothing else (§4.1, R1):
// neither the subscription it is of to any other operation, with the key of the event or without, nor
// another subscription. One of another installation, one not given yet, one past the week the feed
// keeps and one under a scope the admin took back open nothing either.
func TestAddonEventOpensOneGrantAlone(t *testing.T) {
	w := newMatrixWorld(t)
	people := usersInReach(w)
	user, other := people.in.(int64), people.out.(int64)
	w.exec(`DELETE FROM addon_object_access`)
	w.exec(`DELETE FROM addon_contacts`)
	const byEvent, payments = "users:grant", "events.payments:read"
	perms := map[string]v3store.StoredPermission{payments: {Objects: []addonauth.Selector{addonauth.SelectorAll}}}
	for _, scope := range []string{byEvent, "users:read", "users:write", "users:moderate", "users:annotate", "traffic:read"} {
		sel := addonauth.SelectorSubject
		if scope == byEvent {
			sel = addonauth.SelectorEvent
		}
		maps.Copy(perms, matrixGrant(scope, sel))
	}
	w.readsPayments()
	w.grant(perms, nil)
	for range 4 {
		w.paid(user)
	}
	given := w.polledEvents()
	if len(given) != 4 {
		t.Fatalf("the poll got %+v", given)
	}
	w.paid(user)
	waiting := w.count(`SELECT max(id) FROM addon_events`)
	key := func(id any) string { return fmt.Sprintf("%s%v:0", v3auth.EventKeyPrefix, id) }
	done, theirs, old, taken := key(given[0].ID), key(given[1].ID), key(given[2].ID), key(given[3].ID)
	w.exec(`UPDATE addon_event_deliveries SET iid = $2 WHERE event_id = $1::BIGINT`, string(given[1].ID), matrixOther)
	w.exec(`UPDATE addon_events SET created_at = $2 WHERE id = $1::BIGINT`, string(given[2].ID), w.now().Add(-events.Retention).Unix())
	extend := func(id int64, key string) addonAnswer {
		return w.addon(http.MethodPost, userPath(id)+"/extend", `{"days": 1}`, idempotencyHeader, key)
	}
	before := w.handled.Load()
	for name, got := range map[string]addonAnswer{
		"another subscription":         extend(other, done),
		"another action of the event":  extend(user, strings.TrimSuffix(done, "0")+"1"),
		"another installation's event": extend(user, theirs),
		"an event not given yet":       extend(user, key(waiting)),
		"an event past the week":       extend(user, old),
		"no event":                     extend(user, "k"),
	} {
		expect(t, name, got, http.StatusNotFound, "object_denied")
	}
	for _, m := range []struct{ method, path, body string }{
		{http.MethodGet, "", ""}, {http.MethodGet, "/traffic", ""}, {http.MethodGet, "/annotations", ""}, {http.MethodPatch, "", `{"name": "renamed"}`},
		{http.MethodPost, "/reissue", ""}, {http.MethodPut, "/annotations", `{"annotations": {}}`},
	} {
		for _, headers := range [][]string{nil, {idempotencyHeader, done}} {
			expect(t, fmt.Sprintf("%s %s with %v", m.method, m.path, headers), w.addon(m.method, userPath(user)+m.path, m.body, headers...), http.StatusNotFound, "object_denied")
		}
	}
	if n := w.handled.Load() - before; n != 0 {
		t.Errorf("%d of the refused calls got to their handlers", n)
	}
	expect(t, "the grant of the event", extend(user, done), http.StatusNoContent, "")
	delete(perms, payments)
	w.grant(perms, nil)
	expect(t, "an event of a scope taken back", extend(user, taken), http.StatusNotFound, "object_denied")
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
			stored := matrixGrant(mark.Scope, addonauth.Selector(sel))[mark.Scope]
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

// matrixGrant is scope with sel alone (a scope without selectors: with none), every class it offers, and
// every counted budget and bound of it out of the way.
func matrixGrant(scope string, sel addonauth.Selector) map[string]v3store.StoredPermission {
	const enough = 1 << 50
	p := v3store.StoredPermission{Limits: map[string]int64{}, Ranges: map[string]v3auth.PriceRanges{}}
	if sel != "" {
		p.Objects = []addonauth.Selector{sel}
	}
	for _, class := range spec.Scopes[scope].OptionalFields {
		p.Fields = append(p.Fields, addonauth.FieldClass(class))
	}
	for _, l := range spec.Scopes[scope].Limits {
		p.Limits[l.Name] = enough
	}
	for _, bounds := range []string{budgetPricePer30Days, budgetPackagePerGiB} {
		p.Ranges[bounds] = v3auth.PriceRanges{"RUB": {Min: 0, Max: enough}}
	}
	return map[string]v3store.StoredPermission{scope: p}
}
