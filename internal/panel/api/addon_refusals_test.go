package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/support"
)

// widestGrant is all that tier may be given: every scope of its own over every object, with every class,
// budget and bound.
func widestGrant(tier spec.Tier) map[string]v3store.StoredPermission {
	perms := map[string]v3store.StoredPermission{}
	for name, scope := range spec.Scopes {
		if !slices.Contains(scope.Tiers, tier) {
			continue
		}
		p := matrixGrant(name, "")[name]
		for _, sel := range scope.Objects {
			p.Objects = append(p.Objects, addonauth.Selector(sel))
		}
		perms[name] = p
	}
	return perms
}

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

// at is path with id in place of each of its parameters.
func at(path string, id any) string { return pathParam.ReplaceAllString(path, fmt.Sprint(id)) }

// What the contract gives to no addon is refused to an official one that holds every scope there is,
// before its handler runs (§6.3).
func TestNeverIsClosedToTheWidestGrant(t *testing.T) {
	t.Parallel()
	w := newV3World(t)
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/' || iid, tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
	w.grant(widestGrant(spec.TierOfficial), nil)
	ops, refused, before := operationsOf(w.panel), 0, w.handled.Load()
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		mark := mustMark(t, id)
		if mark.Never == "" {
			continue
		}
		refused++
		got := w.addon(mark.Method, at(mark.Path, 1), "")
		expect(t, id, got, http.StatusForbidden, "scope_never")
		if got.value != mark.Never {
			t.Errorf("%s: refused for %q, the contract says %q", id, got.value, mark.Never)
		}
	}
	if ran := w.handled.Load() - before; ran != 0 || refused == 0 {
		t.Errorf("%d operations refused, %d handlers ran", refused, ran)
	}
}

// Without the scope of an operation every other scope there is opens none of it, and the refusal names
// the scope alone: it is the same for an object that exists and one that does not (§4.1, §4.7).
func TestAddonWithoutTheScopeLearnsNothing(t *testing.T) {
	t.Parallel()
	w := newMatrixWorld(t)
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/' || iid, tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
	objects := map[string]matrixObjects{}
	for _, m := range slices.Concat(slices.Collect(maps.Values(matrixTables))...) {
		if resource := mustMark(t, m.op).Object.Resource; objects[resource].in == nil {
			objects[resource] = m.objects(w)
		}
	}
	w.token = w.session(v3Peer, v3Bootstrap(1))
	ops, refused, before := operationsOf(w.panel), 0, w.handled.Load()
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		mark := mustMark(t, id)
		if mark.Scope == "" {
			continue
		}
		refused++
		perms := widestGrant(spec.TierOfficial)
		delete(perms, mark.Scope)
		for _, scope := range mark.BodyScopes {
			delete(perms, scope)
		}
		w.grant(perms, nil)
		there := any(1)
		if mark.Object != nil {
			there = objects[mark.Object.Resource].in
		}
		first := w.addon(mark.Method, at(mark.Path, there), "{}")
		expect(t, id, first, http.StatusForbidden, "scope_denied")
		if first.value != mark.Scope {
			t.Errorf("%s: refused for %q, its scope is %s", id, first.value, mark.Scope)
		}
		if missing := w.addon(mark.Method, at(mark.Path, int64(matrixMissing)), "{}"); missing.status != first.status || missing.body != first.body {
			t.Errorf("%s: %d %s of an object there is not, %s of one there is", id, missing.status, missing.body, first.body)
		}
	}
	if ran := w.handled.Load() - before; ran != 0 || refused == 0 {
		t.Errorf("%d operations refused, %d handlers ran", refused, ran)
	}
}

// What the admin does in his own session alone takes no API key, no token of an addon on either
// listener, and no support operator past what his level is given in testdata/access_decisions.tsv.
func TestSessionOnlyIsTheAdminsAlone(t *testing.T) {
	t.Parallel()
	w := newV3World(t)
	w.giveOwnerCredentials()
	ops := operationsOf(w.panel)
	maps.DeleteFunc(ops, func(_ string, op *huma.Operation) bool { return !isSessionOnly(op) })
	if len(ops) == 0 {
		t.Fatal("no operation is the session's alone")
	}
	keys := map[string]caller{"key:read": w.apiKey("read"), "key:full": w.apiKey("full")}
	for _, c := range accessCallers {
		as := keys[c.name]
		if as == nil {
			level, extended := strings.CutSuffix(strings.TrimPrefix(c.name, "support:"), "+extended")
			if extended && level == support.LevelView {
				continue // the panel makes no such operator
			}
			var targets []string
			if level == support.LevelTerminal {
				targets = []string{support.TargetPanel}
			}
			as = w.operator(support.CreateInput{Level: level, Extended: extended, Targets: targets}) // the one before him is out
		}
		before := w.handled.Load()
		for id, op := range ops {
			code := callerDecision(op, c)
			if code != accessAllowed {
				expect(t, id+" of "+c.name, as(op.Method, at(op.Path, 1), ""), http.StatusForbidden, code)
			} else if keys[c.name] != nil {
				t.Errorf("%s: an API key gets in", id)
			}
		}
		if ran := w.handled.Load() - before; ran != 0 {
			t.Errorf("%s: %d handlers ran", c.name, ran)
		}
	}
	botToken := "12:" + v3auth.BotTokenMarker + strings.Repeat("a", v3auth.TokenChars)
	before := w.handled.Load()
	for id, op := range ops {
		path := at(op.Path, 1)
		for name, token := range map[string]string{"mat_": w.token, "mbt_": botToken} {
			expect(t, id+" of "+name, call(w.via(v3Peer, false), op.Method, path, "", "Authorization", bearerAccess+token), http.StatusUnauthorized, "wrong_listener")
		}
		expect(t, id+" of mbt_ among the addons", call(w.via(v3Peer, true), op.Method, path, "", "Authorization", bearerAccess+botToken), http.StatusUnauthorized, "unauthorized")
	}
	if ran := w.handled.Load() - before; ran != 0 {
		t.Errorf("tokens of addons: %d handlers ran", ran)
	}
}

// isSessionOnly: op is the admin's own session's. The public ones, which nobody has signed in for yet,
// are not among them.
func isSessionOnly(op *huma.Operation) bool {
	public, _ := op.Metadata["public"].(bool)
	mark, _ := op.Metadata[addonMarkKey].(addonauth.Mark)
	_, code := apiKeyGate(op, false, "full")
	return !public && !mark.AddonOnly && code == "session_only"
}

// Every operation of an account takes a live interaction of this very installation with that very
// account: with none, one another installation was given, one that is over or the handle of another
// account it answers alike whatever the operation, before the handler. An operation that comes later
// is among them by its mark.
func TestEveryAccountOperationTakesItsInteraction(t *testing.T) {
	t.Parallel()
	w, _ := newShopWorld(t)
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT $2, 'acme/inst2', publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, 1, 1 FROM addon_installs WHERE iid = $1`, v3IID, matrixOther)
	theirs, over := v3auth.InteractionPrefix+strings.Repeat("a", v3auth.TokenChars-1)+"A", v3auth.InteractionPrefix+strings.Repeat("b", v3auth.TokenChars-1)+"A"
	w.exec(`INSERT INTO addon_interactions (hash, iid, account, tg_id, source, created_at, expires_at) VALUES ($1, $2, $3, $4, 'bot', 1, $5), ($6, $7, $3, $4, 'bot', 1, 2)`,
		secure.SHA256Hex(theirs), matrixOther, shopAccount, shopTgID, w.now().Add(time.Hour).Unix(), secure.SHA256Hex(over), v3IID)
	w.grant(widestGrant(spec.TierCommunity), nil)
	ops, asked, before := operationsOf(w.panel), 0, w.handled.Load()
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		mark := mustMark(t, id)
		if !mark.Interaction {
			continue
		}
		asked++
		of := func(account, itx string) addonAnswer {
			return w.addon(mark.Method, at(strings.Replace(mark.Path, "{"+accountParam+"}", account, 1), 1), "{}", v3auth.InteractionHeader, itx)
		}
		expect(t, id+" without an interaction", of(shopAccount, ""), http.StatusForbidden, "interaction_required")
		expect(t, id+" with another installation's", of(shopAccount, theirs), http.StatusForbidden, "interaction_required")
		expect(t, id+" with one that is over", of(shopAccount, over), http.StatusForbidden, "interaction_expired")
		if strings.Contains(mark.Path, "{"+accountParam+"}") {
			expect(t, id+" of another account", of("acc_AAAAAAAAAAAAAAAAAAAA", shopItx), http.StatusNotFound, "object_denied")
		}
	}
	if ran := w.handled.Load() - before; ran != 0 || asked == 0 {
		t.Errorf("%d operations of an account refused, %d handlers ran", asked, ran)
	}
}

// matrixList is a list of the contract as the matrix reads it: in is what it shows of the objects every
// selector reaches, all what it shows of every object.
type matrixList struct {
	path, body string
	id         string // of an item; "": the answer is a total, whose field promo_codes counts
	in, all    []int64
}

// Every list of the contract shows exactly what the same grant opens one by one (§4.7), under each
// selector granted alone: its own objects, and none of the rest, which every other selector reaches. A
// selector that opens single objects only is refused the list, and every one but all a total over all
// the objects there are. A list without a row here fails: nobody has said what it shows.
func TestEveryListShowsWhatMatchOpens(t *testing.T) {
	t.Parallel()
	w := newMatrixWorld(t)
	lists, but := matrixLists(w)
	for id := range registeredOps(t) {
		mark := mustMark(t, id)
		if mark.Lists == addonauth.ListsAll {
			w.closedToAPart(t, id, mark)
		}
		if !listsObjects(mark.Lists) {
			continue
		}
		list, ok := lists[id]
		if !ok {
			t.Errorf("%s lists %s and has no row in matrixLists", id, mark.Lists)
			continue
		}
		delete(lists, id)
		for _, sel := range spec.Scopes[mark.Scope].Objects {
			name, sel := id+"/"+string(sel), addonauth.Selector(sel)
			w.grant(matrixGrant(mark.Scope, sel), map[string]v3auth.Segment{mark.Scope: {Tags: []string{matrixTag}}})
			but(sel)
			got := call(w.via(v3Peer, true), mark.Method, list.path, list.body, "Authorization", bearerAccess+w.token)
			if sel == addonauth.SelectorSubject || sel == addonauth.SelectorEvent {
				expect(t, name, got, http.StatusForbidden, "object_denied")
				continue
			}
			want := list.in
			if sel == addonauth.SelectorAll {
				want = list.all
			}
			if shown := list.shown(t, name, got); !slices.Equal(shown, want) {
				t.Errorf("%s shows %v, want %v: %s", name, shown, want, got.body)
			}
		}
	}
	for id := range lists {
		t.Errorf("%s of matrixLists is no list of objects", id)
	}
}

// closedToAPart holds the operation id apart from a grant of some of the objects it is over.
func (w *matrixWorld) closedToAPart(t *testing.T, id string, mark addonauth.Mark) {
	t.Helper()
	for _, sel := range spec.Scopes[mark.Scope].Objects {
		if addonauth.Selector(sel) == addonauth.SelectorAll {
			continue
		}
		w.grant(matrixGrant(mark.Scope, addonauth.Selector(sel)), map[string]v3auth.Segment{mark.Scope: {Tags: []string{matrixTag}}})
		before := w.handled.Load()
		expect(t, id+"/"+string(sel), w.addon(mark.Method, at(mark.Path, v3Node), "{}"), http.StatusForbidden, "object_denied")
		if w.handled.Load() != before {
			t.Errorf("%s/%s: refused once the handler had run", id, sel)
		}
	}
}

// shown are the ids of the list in got, sorted, each once.
func (l matrixList) shown(t *testing.T, name string, got addonAnswer) []int64 {
	t.Helper()
	var answer any
	if err := json.Unmarshal([]byte(got.body), &answer); err != nil || got.status != http.StatusOK {
		t.Fatalf("%s: %d %s", name, got.status, got.body)
	}
	if l.id == "" {
		return []int64{int64(answer.(jsonObject)["promo_codes"].(float64))}
	}
	if page, ok := answer.(jsonObject); ok {
		answer = page["items"]
	}
	ids := []int64{}
	for _, item := range answer.([]any) {
		id, _ := item.(jsonObject)[l.id].(float64)
		ids = append(ids, int64(id))
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// matrixLists makes one of everything the contract lists for each subscription of usersInReach, and says
// what each list shows of it. but is matrixObjects.but of all that is out of reach.
func matrixLists(w *matrixWorld) (lists map[string]matrixList, but func(sel addonauth.Selector)) {
	users, accounts := peopleInReach(w)
	in, out := users.in.(int64), users.out.(int64)
	// of makes one row for the object in reach and one for the other.
	of := func(query string, in, out any) []int64 { return []int64{w.insertID(query, in), w.insertID(query, out)} }
	folders := of(`INSERT INTO user_folders (name, created_at) VALUES ($1, 1) RETURNING id`, "open", "closed")
	groups := of(`INSERT INTO user_groups (name, created_at) VALUES ($1, 1) RETURNING id`, "open", "closed")
	for i, user := range []int64{in, out} {
		w.exec(`UPDATE users SET folder_id = $2 WHERE id = $1`, user, folders[i])
		w.exec(`INSERT INTO user_group_members (user_id, group_id) VALUES ($1, $2)`, user, groups[i])
		w.exec(`INSERT INTO user_node_traffic (user_id, node_id, up, down, last_seen) VALUES ($1, $2, 1, 2, 1)`, user, v3Node)
		w.exec(`INSERT INTO torrent_hits (user_id, node_id, ip, inbound, network, kind, dest, hits, at) VALUES ($1, $2, '198.51.100.7', 'VLESS', 'tcp', 'tracker', '192.0.2.9:6969', 1, 1)`, user, v3Node)
	}
	payments := of(`INSERT INTO payments (provider, payload, tg_id, kind, tariff_name, amount, currency, status, created_at, applied_at)
		SELECT 'stars', 'p' || id, id, 'package', '10 GiB', 100, 'XTR', 'applied', 1, 1 FROM (SELECT $1::BIGINT AS id) a RETURNING id`, accounts.in, accounts.out)
	topups := of(`INSERT INTO topups (tg_id, amount, currency, status, created_at) VALUES ($1, 500, 'RUB', 'pending', 1) RETURNING id`, accounts.in, accounts.out)
	codes, campaigns := promocodesInReach(w), catalogInReach(v3auth.ResourceCampaign)(w)
	promos, links := []int64{codes.in.(int64), codes.out.(int64)}, []int64{campaigns.in.(int64), campaigns.out.(int64)}
	for i, account := range []any{accounts.in, accounts.out} {
		w.exec(`INSERT INTO promo_redemptions (promo_id, tg_id, status, redeemed_at) VALUES ($1, $2, 'applied', 1)`, promos[i], account)
	}
	w.own(v3auth.ResourcePayment, payments[0])
	w.own(v3auth.ResourceTopup, topups[0])
	people := []int64{in, out}
	but = func(sel addonauth.Selector) {
		w.allBut(sel, out, accounts.out.(int64), map[string]int64{v3auth.ResourcePayment: payments[1], v3auth.ResourceTopup: topups[1]})
	}
	return map[string]matrixList{
		"list-users":                 {path: "/api/v1/users", id: "id", in: people[:1], all: people},
		"batch-get-users":            {path: "/api/v1/users/batch-get", body: fmt.Sprintf(`{"ids": [%d, %d]}`, in, out), id: "id", in: people[:1], all: people},
		"list-folders":               {path: "/api/v1/folders", id: "id", in: folders[:1], all: folders},
		"list-groups":                {path: "/api/v1/groups", id: "id", in: groups[:1], all: groups},
		"node-clients":               {path: fmt.Sprintf("/api/v1/nodes/%d/clients", v3Node), id: "user_id", in: people[:1], all: people},
		"list-torrent-hits":          {path: "/api/v1/torrent/hits", id: "user_id", in: people[:1], all: people},
		"list-payments":              {path: "/api/v1/payments", id: "id", in: payments[:1], all: payments},
		"list-topups":                {path: "/api/v1/topups", id: "id", in: topups[:1], all: topups},
		"list-promocodes":            {path: "/api/v1/promocodes", id: "id", in: promos[:1], all: promos},
		"list-promocode-redemptions": {path: "/api/v1/promocodes/redemptions", id: "promo_id", in: promos[:1], all: promos},
		"promocode-stats":            {path: "/api/v1/promocodes/stats", in: []int64{1}, all: []int64{2}},
		"list-campaigns":             {path: "/api/v1/campaigns", id: "id", in: links[:1], all: links},
	}, but
}
