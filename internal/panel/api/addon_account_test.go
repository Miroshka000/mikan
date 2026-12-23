package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

const accountPath = "/api/v1/accounts/" + shopAccount

// accountReads are the operations of the account of the path.
var accountReads = []string{"", "/membership", "/balance", "/balance/history", "/topups/draft"}

// userStates are the states of a subscription for a bot.
var userStates = []string{"grants-left", "unbind-state", "reissue-state"}

func accountGrant(more map[string]v3store.StoredPermission) map[string]v3store.StoredPermission {
	out := map[string]v3store.StoredPermission{"accounts:read": {Objects: []addonauth.Selector{addonauth.SelectorSubject}}}
	for scope, perm := range more {
		out[scope] = perm
	}
	return out
}

// An account opens with a live interaction of that very account alone: without one, by the handle of
// an event or of another account nothing of it is read.
func TestAccountRefusals(t *testing.T) {
	w, mine := newShopWorld(t)
	theirs := w.addUser("boris")
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1)`, theirs, shopOther)
	w.grant(accountGrant(map[string]v3store.StoredPermission{"users:read": {Objects: []addonauth.Selector{addonauth.SelectorSubject}}}), nil)
	itx := []string{v3auth.InteractionHeader, shopItx}
	for _, path := range accountReads {
		expect(t, path+" without an interaction", w.addon(http.MethodGet, accountPath+path, ""), http.StatusForbidden, "interaction_required")
		expect(t, path+" of another handle", w.addon(http.MethodGet, "/api/v1/accounts/acc_AAAAAAAAAAAAAAAAAAAA"+path, "", itx...), http.StatusNotFound, "object_denied")
		expect(t, path, w.addon(http.MethodGet, accountPath+path, "", itx...), http.StatusOK, "")
	}
	// The holder got an update of the subscriber: that opens his subscriptions under subject.
	w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at) VALUES ($1, 'account', $2, 'interaction', $3)`, v3IID, strconv.Itoa(shopTgID), w.now().Add(time.Hour).Unix())
	for _, state := range userStates {
		of := func(id int64) string { return "/api/v1/users/" + strconv.FormatInt(id, 10) + "/" + state }
		expect(t, state, w.addon(http.MethodGet, of(mine), "", itx...), http.StatusOK, "")
		expect(t, state+" of another's", w.addon(http.MethodGet, of(theirs), "", itx...), http.StatusNotFound, "object_denied")
		expect(t, state+" of none", w.addon(http.MethodGet, of(99999999), "", itx...), http.StatusNotFound, "object_denied")
	}
	expect(t, "an unknown section", w.addon(http.MethodGet, accountPath+"?expand=subscriptions,secrets", "", itx...), http.StatusUnprocessableEntity, "validation failed")
	for _, cursor := range []string{"x", "-1", "0"} {
		expect(t, "the cursor "+cursor, w.addon(http.MethodGet, accountPath+"/balance/history?cursor="+cursor, "", itx...), http.StatusUnprocessableEntity, "validation failed")
	}
	expect(t, "a page past the limit", w.addon(http.MethodGet, accountPath+"/balance/history?limit=101", "", itx...), http.StatusUnprocessableEntity, "validation failed")

	w.exec(`UPDATE addon_interactions SET expires_at = $1`, w.now().Add(-time.Hour).Unix())
	if got := w.addon(http.MethodGet, accountPath, "", itx...); got.status == http.StatusOK {
		t.Errorf("an interaction out of time: %d %s", got.status, got.body)
	}
}

// The name of a subscription and the labels of its devices are for the scopes that open them for the
// interlocutor, each for its own; the link, the device's id, addresses and the admin's notes are in no
// answer whatever the grant.
func TestAccountOpensByTheGrantOfItsParts(t *testing.T) {
	w, mine := newShopWorld(t)
	w.exec(`UPDATE users SET name = 'Anna-name', contact = 'secret-contact', note = 'secret-note' WHERE id = $1`, mine)
	w.exec(`INSERT INTO bound_devices (user_id, hwid, slot_id, name, model, os, os_version, app, last_ip, created_at, last_seen)
		SELECT id, 'secret-hwid', slot_id, 'Dev-name', 'Dev-model', 'Dev-os', 'Dev-version', 'Dev-app', '198.51.100.7', 1, 1 FROM users WHERE id = $1`, mine)
	u, err := w.st.Q.GetUser(t.Context(), mine)
	if err != nil {
		t.Fatal(err)
	}
	perm := func(fields []addonauth.FieldClass, objects ...addonauth.Selector) v3store.StoredPermission {
		return v3store.StoredPermission{Objects: objects, Fields: fields}
	}
	pii := []addonauth.FieldClass{addonauth.ClassPII}
	labels := []string{"Dev-name", "Dev-model", "Dev-os", "Dev-version", "Dev-app"}
	for _, c := range []struct {
		name            string
		more            map[string]v3store.StoredPermission
		named, labelled bool
	}{
		{"accounts:read alone", nil, false, false},
		{"without pii", map[string]v3store.StoredPermission{"users:read": perm(nil, addonauth.SelectorSubject), "devices:read": perm(nil, addonauth.SelectorSubject)}, false, false},
		{"the name", map[string]v3store.StoredPermission{"users:read": perm(pii, addonauth.SelectorSubject)}, true, false},
		{"the devices", map[string]v3store.StoredPermission{"devices:read": perm(pii, addonauth.SelectorAll)}, false, true},
		{"of its own objects", map[string]v3store.StoredPermission{"users:read": perm(pii, addonauth.SelectorOwn), "devices:read": perm(pii, addonauth.SelectorOwn)}, false, false},
		{"both", map[string]v3store.StoredPermission{"users:read": perm(pii, addonauth.SelectorSubject), "devices:read": perm(pii, addonauth.SelectorSubject)}, true, true},
	} {
		w.grant(accountGrant(c.more), nil)
		got := w.addon(http.MethodGet, accountPath+"?expand=subscriptions,offers,balance,membership,devices,pools", "", v3auth.InteractionHeader, shopItx)
		expect(t, c.name, got, http.StatusOK, "")
		if !strings.Contains(got.body, `"account":"`+shopAccount+`"`) || !strings.Contains(got.body, `"shared":false`) {
			t.Errorf("%s: %s", c.name, got.body)
		}
		if strings.Contains(got.body, "Anna-name") != c.named {
			t.Errorf("%s: the name of the subscription: %s", c.name, got.body)
		}
		for _, label := range labels {
			if strings.Contains(got.body, label) != c.labelled {
				t.Errorf("%s: %s: %s", c.name, label, got.body)
			}
		}
		for _, private := range []string{u.SubToken, "secret-", "198.51.100", strconv.Itoa(shopTgID)} {
			if strings.Contains(got.body, private) {
				t.Errorf("%s: the answer holds %s: %s", c.name, private, got.body)
			}
		}
	}
}

// A schema of the parts stands in the answers of operations of an account alone: under partSelectors
// its scope opens it for the interlocutor, whom another operation may not have. The report of an app is
// the exception: its operation asks itself whether the part's permission covers the subscription
// (TestAddonReadsAnAppReport).
func TestPartsStandInTheAnswersOfAnAccount(t *testing.T) {
	api := registeredAPI(t)
	found := map[string]bool{}
	for id, op := range operationsOf(api) {
		mark, _ := op.Metadata[addonMarkKey].(addonauth.Mark)
		schema := v3auth.ResponseSchema(op, http.StatusOK)
		if schema == nil {
			continue
		}
		w := &classWalk{registry: api.OpenAPI().Components.Schemas, seen: map[string]bool{}, gaps: map[string]bool{}}
		w.field(id, schema)
		for part := range spec.FieldParts {
			if !w.seen[strings.TrimPrefix(part, openAPIClassPrefix)] {
				continue
			}
			found[part] = true
			if !mark.Interaction && id != "get-app-report" {
				t.Errorf("%s answers with %s and takes no interaction", id, part)
			}
		}
	}
	if len(found) != len(spec.FieldParts) {
		t.Errorf("the parts in the answers: %v of %v", found, spec.FieldParts)
	}
}

// The history goes on from the cursor of the page before.
func TestBalanceHistoryPages(t *testing.T) {
	w, _ := newShopWorld(t)
	for i := range 3 {
		w.exec(`INSERT INTO balance_ops (tg_id, amount, kind, created_at) VALUES ($1, $2, 'topup', 1)`, shopTgID, i+1)
	}
	var amounts []int64
	for path := accountPath + "/balance/history?limit=2"; ; {
		got := w.addon(http.MethodGet, path, "", v3auth.InteractionHeader, shopItx)
		expect(t, path, got, http.StatusOK, "")
		var page struct {
			Items []struct {
				Amount struct{ Minor int64 }
			}
			NextCursor *string `json:"next_cursor"`
		}
		if err := json.Unmarshal([]byte(got.body), &page); err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Items {
			amounts = append(amounts, e.Amount.Minor)
		}
		if page.NextCursor == nil || len(amounts) > 3 {
			break
		}
		path = accountPath + "/balance/history?limit=2&cursor=" + *page.NextCursor
	}
	if !slices.Equal(amounts, []int64{3, 2, 1}) {
		t.Errorf("the history: %v", amounts)
	}
}
