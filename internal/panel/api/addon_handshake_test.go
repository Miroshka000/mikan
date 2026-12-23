package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// The answer of the handshake has all of §12.2: the version and the capabilities of both sides, the
// grant with what the admin chose in it, the rate, the lanes of the installation, here every one of
// them, and whether the panel has its pages. The conditions of a segment stay the admin's.
func TestAddonSessionTellsAllOfTheGrant(t *testing.T) {
	w := newV3World(t)
	bundle := "sha256:" + strings.Repeat("a", 64)
	w.exec(`UPDATE addon_grants_v3 SET contacts_window_days = 180, denied_optional = '{billing.payments:read}', events = '{payment.paid}', ui_bundle = $1, payment_provider = TRUE, rev = 6,
		inactive = '[{"point": "ui.slots", "reason": "phase"}, {"scope": "bot:send", "reason": "phase"}]'`, bundle)
	w.grant(map[string]v3store.StoredPermission{
		"users:read":           {Objects: []addonauth.Selector{addonauth.SelectorSegment}, Fields: []addonauth.FieldClass{addonauth.ClassPII}},
		"users:create":         {Limits: map[string]int64{"users_per_day": 10}, Lists: map[string][]int64{"tariffs": {3, 5}}},
		"catalog:write":        {Limits: map[string]int64{"changes_per_day": 20}, Ranges: map[string]v3auth.PriceRanges{"price_per_30d_bounds": {"RUB": {Min: 10000, Max: 50000}}}},
		"events.payments:read": {Objects: []addonauth.Selector{addonauth.SelectorContacts}},
	}, map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3}}})

	got := w.handshake(1, `{"sdk": "go/1.0.0", "addon_api": ["2.9", "3.0", "3.7"], "ref": "acme/inst1", "version": "1.4.0", "ui_bundle": "`+bundle+`",
		"features": ["kv.batch", "relay", "inbox.batch", "bot.router", "telepathy"], "mood": {"new": "field"}}`)
	expect(t, "the handshake", got, http.StatusOK, "")
	var answer map[string]any
	if err := json.Unmarshal([]byte(got.body), &answer); err != nil {
		t.Fatal(err)
	}
	if token, _ := answer["token"].(string); !strings.HasPrefix(token, v3auth.AccessPrefix) {
		t.Errorf("token %q", token)
	}
	delete(answer, "token")
	told, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"addon": {"epoch": 1, "iid": "inst1", "ref": "acme/inst1", "version": "1.4.0"},
		"addon_api": "3.0", "deprecations": [], "expires_in": 900, "features": ["inbox.batch", "kv.batch"],
		"grant": {"contacts": {"window_days": 180}, "denied_optional": ["billing.payments:read"],
			"inactive": [{"point": "ui.slots", "reason": "phase"}, {"reason": "phase", "scope": "bot:send"}], "rev": 7,
			"scopes": [{"limits": {"changes_per_day": 20}, "ranges": {"price_per_30d_bounds": {"RUB": {"max": 50000, "min": 10000}}}, "scope": "catalog:write"},
				{"objects": "contacts", "scope": "events.payments:read"},
				{"limits": {"users_per_day": 10}, "lists": {"tariffs": [3, 5]}, "scope": "users:create"},
				{"fields": ["pii"], "objects": "segment", "scope": "users:read"}], "state": "active"},
		"inbox": {"lanes": ["control", "interactive", "payments", "events"], "max_wait_ms": 25000},
		"limits": {"mutations": 5, "rps": 20}, "ui_bundle": {"have": false}}`
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(want)); err != nil {
		t.Fatal(err)
	}
	if string(told) != compact.String() {
		t.Errorf("the handshake tells\n%s\nwant\n%s", told, compact.String())
	}
}

// An installation that was given nothing has every list of the answer, none of them null, and the
// control lane alone; an SDK that names no capability the panel has shares none with it.
func TestAddonSessionOfAnEmptyGrant(t *testing.T) {
	w := newV3World(t)
	for name, features := range map[string]string{"names none": ``, "names what the panel has not": `, "features": ["bot.router", "relay", "telepathy"]`} {
		got := w.handshake(1, `{"sdk": "go/1.0.0", "addon_api": ["3.0"]`+features+`}`)
		expect(t, name, got, http.StatusOK, "")
		for _, part := range []string{`"features":[]`, `"scopes":[]`, `"denied_optional":[]`, `"inactive":[]`, `"deprecations":[]`, `"lanes":["control"]`} {
			if !strings.Contains(got.body, part) {
				t.Errorf("an SDK that %s: the answer has no %s: %s", name, part, got.body)
			}
		}
		if strings.Contains(got.body, "ui_bundle") {
			t.Errorf("an addon without pages is asked for their bundle: %s", got.body)
		}
	}
}

// The handshake asks for the bundle of the pages until the panel has it whole, and again once its
// files are gone from the disk, as they are from a panel restored from its copy in Telegram (§9.3).
func TestAddonSessionAsksForThePages(t *testing.T) {
	w := newV3World(t)
	body := uiTar(t, uiPage)
	w.manifestBundle(bundleSum(body))
	have := func() bool {
		t.Helper()
		var out struct {
			UIBundle *struct{ Have bool } `json:"ui_bundle"`
		}
		got := w.handshake(1, sessionBody)
		if err := json.Unmarshal([]byte(got.body), &out); err != nil || got.status != http.StatusOK || out.UIBundle == nil {
			t.Fatalf("the handshake of an addon with pages: %d %s", got.status, got.body)
		}
		return out.UIBundle.Have
	}
	if have() {
		t.Error("the panel has a bundle nobody uploaded")
	}
	expect(t, "the upload", w.upload(bytes.NewReader(body)), http.StatusNoContent, "")
	w.clock.Add(60) // past the sessions of the minute
	if !have() {
		t.Error("the panel has the bundle, and asks for it")
	}
	if err := os.RemoveAll(w.uiDir); err != nil {
		t.Fatal(err)
	}
	if have() {
		t.Error("the files of the bundle are gone, and the panel does not ask for it")
	}
}

// runtime is what the panel knows of the installation's process.
func (w *v3World) runtime() v3auth.Runtime {
	w.t.Helper()
	list, err := w.runtimes.List(context.Background(), []string{v3IID})
	if err != nil || len(list) != 1 {
		w.t.Fatalf("the runtime: %+v, %v", list, err)
	}
	return list[0]
}

// The panel keeps the handshake for the health of the installation and for its card (§12.4): the
// SDK as a line of plain text, the capabilities of both sides beside those the SDK has alone, the
// lanes and the grant it told of, so that grant.changed is not due for it.
func TestAddonSessionIsKept(t *testing.T) {
	w := newV3World(t)
	w.manifestBundle("sha256:" + strings.Repeat("a", 64))
	w.run(2)
	expect(t, "the handshake", w.handshake(2, `{"sdk": "go/1.0.0\n\u202eevil", "addon_api": ["3.0"], "features": ["relay", "kv.batch", "telepathy"]}`), http.StatusOK, "")
	s := w.runtime().Session
	if s.SDK != "go/1.0.0 evil" || !slices.Equal(s.Features, []string{"kv.batch", "relay"}) || !slices.Equal(s.Lanes, []string{"control", "interactive"}) ||
		s.Epoch != 2 || s.GrantRev != 1 || !s.At.Equal(w.now()) {
		t.Errorf("kept %+v", s)
	}
	if due, err := w.runtimes.ControlDue(context.Background(), []string{v3IID}); err != nil || len(due) != 0 {
		t.Errorf("after the handshake the addon is to be told %+v, %v", due, err)
	}
	line := lastAuditLine(t, w.st)
	if !strings.Contains(line.Details.String, `"sdk":"go/1.0.0 evil"`) {
		t.Errorf("the journal has %s", line.Details.String)
	}
}

// Why the installation was refused the panel keeps for its card, whichever half of the handshake
// refused it. A stranger that came by its bootstrap, a refusal for the rate alone and a stop, which
// answers as a stranger is answered, leave the last reason.
func TestAddonSessionRefusalIsKept(t *testing.T) {
	w := newV3World(t)
	refused := func() string { return w.runtime().Refusal.Code }
	expect(t, "no common version", w.handshake(1, `{"sdk": "go/9", "addon_api": ["4.0"]}`), http.StatusUpgradeRequired, "api_unsupported")
	if got := w.runtime().Refusal; got.Code != "api_unsupported" || !got.At.Equal(w.now()) {
		t.Errorf("kept %+v", got)
	}
	if err := w.st.Tx(context.Background(), func(q *db.Queries) error {
		_, err := w.grants.Suspend(context.Background(), q, v3IID, v3auth.SuspendAdmin, 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	expect(t, "suspended", w.handshake(1, sessionBody), http.StatusForbidden, "grant_suspended")
	if refused() != "grant_suspended" {
		t.Errorf("kept %q", refused())
	}
	other := call(w.via(v3Other, true), http.MethodPost, sessionPath, `{"sdk": "go/9", "addon_api": ["4.0"]}`, "Authorization", v3auth.BootstrapScheme+v3Bootstrap(1))
	expect(t, "a stranger of no common version", other, http.StatusUnauthorized, "bootstrap_invalid")
	limited := addonAnswer{}
	for range v3auth.SessionsPerMinute + 1 {
		if limited = w.handshake(1, sessionBody); limited.status == http.StatusTooManyRequests {
			break
		}
	}
	expect(t, "past the rate", limited, http.StatusTooManyRequests, "rate_limited")
	w.exec(`UPDATE addon_grants_v3 SET state = 'active', suspend_reason = '', suspended_at = NULL`)
	w.exec(`UPDATE addon_installs SET state = 'stopped', state_reason = 'admin'`)
	w.clock.Add(60)
	expect(t, "stopped", w.handshake(1, sessionBody), http.StatusUnauthorized, "bootstrap_invalid")
	if refused() != "grant_suspended" {
		t.Errorf("a stranger, the rate or the admin's stop replaced the reason with %q", refused())
	}
}

// handshake is the addon asking for a session with body by the bootstrap of epoch.
func (w *v3World) handshake(epoch int, body string) addonAnswer {
	return call(w.via(v3Peer, true), http.MethodPost, sessionPath, body, "Authorization", v3auth.BootstrapScheme+v3Bootstrap(epoch))
}

// The body of the handshake comes from a foreign process: each field is held to its bounds, and a
// body past a MiB is refused by the code of the contract before any credential is read.
func TestAddonSessionBodyIsBounded(t *testing.T) {
	w := newV3World(t)
	long := func(n int) string { return `"` + strings.Repeat("x", n) + `"` }
	many := func(n int, item string) string {
		return `[` + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + `]`
	}
	for name, body := range map[string]string{
		"no sdk":                          `{"addon_api": ["3.0"]}`,
		"an sdk of 65 characters":         `{"sdk": ` + long(65) + `, "addon_api": ["3.0"]}`,
		"an sdk that is no text":          `{"sdk": 1, "addon_api": ["3.0"]}`,
		"no addon_api":                    `{"sdk": "go"}`,
		"an empty addon_api":              `{"sdk": "go", "addon_api": []}`,
		"an addon_api of 65 versions":     `{"sdk": "go", "addon_api": ` + many(65, `"3.0"`) + `}`,
		"a version of 17 characters":      `{"sdk": "go", "addon_api": ["3.0", ` + long(17) + `]}`,
		"an addon_api of numbers":         `{"sdk": "go", "addon_api": [3.0]}`,
		"an addon_api that is no list":    `{"sdk": "go", "addon_api": "3.0"}`,
		"a ref of 129 characters":         `{"sdk": "go", "addon_api": ["3.0"], "ref": ` + long(129) + `}`,
		"a ref that is no text":           `{"sdk": "go", "addon_api": ["3.0"], "ref": {}}`,
		"an addon version of 65":          `{"sdk": "go", "addon_api": ["3.0"], "version": ` + long(65) + `}`,
		"an addon version of no text":     `{"sdk": "go", "addon_api": ["3.0"], "version": 1.4}`,
		"a bundle of 129 characters":      `{"sdk": "go", "addon_api": ["3.0"], "ui_bundle": ` + long(129) + `}`,
		"a bundle that is no text":        `{"sdk": "go", "addon_api": ["3.0"], "ui_bundle": {"have": true}}`,
		"129 features":                    `{"sdk": "go", "addon_api": ["3.0"], "features": ` + many(129, `"kv.batch"`) + `}`,
		"a feature of 65 characters":      `{"sdk": "go", "addon_api": ["3.0"], "features": [` + long(65) + `]}`,
		"features that are no list":       `{"sdk": "go", "addon_api": ["3.0"], "features": {"kv.batch": true}}`,
		"a list instead of the object":    `[]`,
		"two sdk of which one is to read": `{"sdk": "go", "sdk": "ts", "addon_api": ["3.0"]}`,
	} {
		got := w.handshake(1, body)
		if got.status != http.StatusUnprocessableEntity && got.status != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want it refused", name, got.status, got.body)
		}
	}
	if n := w.count(`SELECT count(*) FROM addon_tokens`); n != 1 {
		t.Errorf("%d tokens, want the one of the world", n)
	}
	expect(t, "a body past a MiB", w.handshake(1, `{"sdk": "go", "addon_api": ["3.0"], "pad": `+long(addonBodyMax)+`}`),
		http.StatusRequestEntityTooLarge, "body_too_large")
	versions := `["` + strings.Repeat(strings.Repeat("9", 16)+`", "`, 63) + `3.0"]`
	expect(t, "every field at its bound", w.handshake(1, `{"sdk": `+long(64)+`, "addon_api": `+versions+`, "ref": `+long(128)+`, "version": `+long(64)+
		`, "ui_bundle": `+long(128)+`, "features": `+many(128, long(64))+`}`), http.StatusOK, "")
}

// What the SDK claims the addon to be is no more than a claim: the journal keeps one that is not
// the installation's, a line of plain text. Each handshake is of an epoch of its own, as the journal has
// the first of an epoch.
func TestAddonSessionJournalsForeignClaims(t *testing.T) {
	w := newV3World(t)
	w.manifestBundle("sha256:" + strings.Repeat("a", 64))
	claims := func(epoch int, body string) string {
		t.Helper()
		w.run(epoch)
		expect(t, "the handshake", w.handshake(epoch, body), http.StatusOK, "")
		return lastAuditLine(t, w.st).Details.String
	}
	if got := claims(2, `{"sdk": "go", "addon_api": ["3.0"], "ref": "`+v3Ref+`", "version": "1.4.0", "ui_bundle": "sha256:`+strings.Repeat("a", 64)+`"}`); strings.Contains(got, "claimed") {
		t.Errorf("the addon's own word is a foreign claim: %s", got)
	}
	got := claims(3, `{"sdk": "go", "addon_api": ["3.0"], "ref": "evil/\u202eother\n", "version": "9.9.9", "ui_bundle": "sha256:bb"}`)
	for _, want := range []string{`"claimed_ref":"evil/other"`, `"claimed_version":"9.9.9"`, `"claimed_ui_bundle":"sha256:bb"`} {
		if !strings.Contains(got, want) {
			t.Errorf("the journal has no %s: %s", want, got)
		}
	}
}

// A new epoch is another process: what the one before said of itself is not its (§12.4), while the
// same process renewing its token goes on with what it said.
func TestAddonSessionOfANewEpochForgetsTheReport(t *testing.T) {
	w := newV3World(t)
	report := func() v3auth.AddonReport { return w.runtime().Report }
	expect(t, "the report", w.addon(http.MethodPost, addonStatusPath, `{"status": "degraded", "code": "partner_down"}`), http.StatusNoContent, "")
	expect(t, "the renewal", w.handshake(1, sessionBody), http.StatusOK, "")
	if got := report(); got.Status != v3auth.ReportDegraded || got.Code != "partner_down" {
		t.Errorf("after the renewal %+v", got)
	}
	w.run(2)
	expect(t, "the next epoch", w.handshake(2, sessionBody), http.StatusOK, "")
	if got := report(); got.Status != "" || got.Code != "" || !got.At.Equal(time.Time{}) {
		t.Errorf("in the next epoch %+v", got)
	}
}
