package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth"
)

// zeros is a JSON list of n numbers, each wrong where names are wanted.
func zeros(n int) string { return `[` + strings.Repeat("0,", n-1) + `0]` }

// refusedErrors are the errors of a refusal.
func refusedErrors(t *testing.T, got addonAnswer) []huma.ErrorDetail {
	t.Helper()
	var p struct{ Errors []huma.ErrorDetail }
	if err := json.Unmarshal([]byte(got.body), &p); err != nil {
		t.Fatalf("%v: %.200s", err, got.body)
	}
	return p.Errors
}

// What an addon may send is bounded by what the operation is for: the protocol takes no list of half a
// million numbers to decode, and the refusal of a body its schema does not take stays short, whatever
// the body repeats.
func TestAddonBodiesAreBoundedByTheirForm(t *testing.T) {
	w := newV3World(t)
	lease := addonInboxPath + "/l_" + strings.Repeat("a", 32)
	list := zeros(500_000)
	for path, body := range map[string]string{
		addonInboxPath + "/poll": `{"max": 1, "wait_ms": 0, "lanes": ` + list + `}`,
		addonInboxPath + "/ack":  `{"lane": "events", "upto": 1, "z": ` + list + `}`,
		lease + "/extend":        `{"ms": 1, "z": ` + list + `}`,
		addonStatusPath:          `{"status": "ok", "z": ` + list + `}`,
	} {
		expect(t, path, w.addon(http.MethodPost, path, body), http.StatusRequestEntityTooLarge, "body_too_large")
	}
	expect(t, "the handshake", w.handshake(1, `{"sdk": "go", "addon_api": `+list+`}`), http.StatusRequestEntityTooLarge, "body_too_large")
	expect(t, "an answer of a MiB", w.addon(http.MethodPost, lease, `{"ok": true, "result": `+list+`}`), http.StatusNotFound, "lease_unknown")
	for name, body := range map[string]string{
		"a wrong value in every element": `{"ops": ` + list + `}`,
		"objects of wrong values":        `{"ops": [` + strings.Repeat(`{"op": {"a": 1}, "key": {"b": 2}},`, 20_000) + `{}]}`,
	} {
		got := w.addon(http.MethodPost, "/api/v1/addon/kv-batch", body)
		if errs := refusedErrors(t, got); got.status != http.StatusUnprocessableEntity || len(errs) == 0 || len(errs) > refusalErrorsMax || len(got.body) > addonSmallBody {
			t.Errorf("%s: %d with %d errors of %d bytes", name, got.status, len(errs), len(got.body))
		}
	}
}

// An unknown field quotes the object it is in: the refusal lists the first of them without it.
func TestRefusalIsShort(t *testing.T) {
	w := newAddonWorld(t)
	body := `{"name": "x", "pad": "` + strings.Repeat("x", 1000) + `"`
	for i := range 100 {
		body += `, "u` + strings.Repeat("i", i) + `": 0`
	}
	got := call(w.addon, http.MethodPatch, "/api/v1/users/7", body+`}`, "Authorization", bearerAccess+testAccess, idempotencyHeader, "k1")
	errs := refusedErrors(t, got)
	if got.status != http.StatusUnprocessableEntity || len(errs) != refusalErrorsMax {
		t.Fatalf("%d with %d errors", got.status, len(errs))
	}
	for _, e := range errs {
		if e.Value != nil || e.Message == "" || e.Location == "" {
			t.Errorf("%+v", e)
		}
	}
}

// A large body to an operation of the panel's has no name longer than any of the panel's: huma
// repeats it in every error under it.
func TestAddonLongKeyIsRefused(t *testing.T) {
	long := strings.Repeat("k", panelKeyMax+1)
	pad := strings.Repeat(" ", addonSmallBody)
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"a long name", `{"` + long + `" : 1}`, true},
		{"a long name with quotes in it", `{"a\"` + long + `":1}`, true},
		{"nested", `{"a": [{"b": {"` + long + `": {}}}]}`, true},
		{"a name at the limit", `{"` + long[1:] + `": 1}`, false},
		{"a long value", `{"a": "` + long + `", "b": ["` + long + `"]}`, false},
		{"a quote that never ends", `{"a": "` + long, false},
		{"an escape at the end", `{"a": "` + long + `\`, false},
	} {
		if got := hasLongKey([]byte(tc.body)); got != tc.want {
			t.Errorf("%s: %t", tc.name, got)
		}
	}
	w := newAddonWorld(t)
	got := call(w.addon, http.MethodPatch, "/api/v1/users/7", `{"name": "x", "`+long+`": 1}`+pad, "Authorization", bearerAccess+testAccess, idempotencyHeader, "k1")
	if got.status != http.StatusUnprocessableEntity || strings.Contains(got.body, long) {
		t.Errorf("%d %.300s", got.status, got.body)
	}
}

// An installation decodes one large body at a time and the panel largeBodiesAtOnce, and one's bodies
// do not stand in line before another's.
func TestLargeBodiesTakeTurns(t *testing.T) {
	var slots bodySlots
	busy := func(iid string) bool {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		release, ok := slots.take(ctx, iid)
		if ok {
			release()
		}
		return !ok
	}
	first, ok := slots.take(context.Background(), "a")
	if !ok || !busy("a") || busy("b") {
		t.Fatal("one installation has one turn, and another its own")
	}
	second, ok := slots.take(context.Background(), "b")
	if !ok || !busy("c") {
		t.Fatalf("more than %d at once", largeBodiesAtOnce)
	}
	first()
	first()
	if busy("a") || busy("c") {
		t.Error("the turn that ended is not given on")
	}
	third, ok := slots.take(context.Background(), "c")
	if !ok || !busy("a") {
		t.Error("a turn ended twice gave two back")
	}
	second()
	third()
}

// A large body waits for its turn before huma decodes it and a small one does not; the turn is over
// when the handler runs, and after a refusal.
func TestAddonLargeBodyHoldsItsTurnWhileDecoded(t *testing.T) {
	large := `{"name": "` + strings.Repeat("x", addonSmallBody) + `"}`
	w := newAddonWorld(t)
	free := func(ctx context.Context) bool {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		release, ok := w.gate.bodies.take(ctx, "inst1")
		if ok {
			release()
		}
		return ok
	}
	w.updateUser = func(ctx context.Context) error {
		if !free(ctx) {
			t.Error("the handler runs with the turn of its body held")
		}
		return nil
	}
	patch := func(key, body string) addonAnswer {
		return call(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 200*time.Millisecond)
			defer cancel()
			w.addon.ServeHTTP(rw, r.WithContext(ctx))
		}), http.MethodPatch, "/api/v1/users/7", body, "Authorization", bearerAccess+testAccess, idempotencyHeader, key)
	}
	expect(t, "a large body", patch("k1", large), http.StatusOK, "")
	if got := patch("k2", `{"name": 1, "pad": `+large+`}`); got.status != http.StatusUnprocessableEntity || !free(context.Background()) {
		t.Errorf("a refused body: %d, or it keeps its turn", got.status)
	}
	release, _ := w.gate.bodies.take(context.Background(), "inst1")
	defer release()
	got := patch("k3", large)
	expect(t, "a second large body", got, http.StatusTooManyRequests, "rate_limited")
	if got.value != largeBodiesLimit || got.retryAfter != "1" {
		t.Errorf("value %q, Retry-After %q", got.value, got.retryAfter)
	}
	w.updateUser = nil
	expect(t, "a small body meanwhile", patch("k4", `{"name": "x"}`), http.StatusOK, "")
	if w.budgets.used["users:write changes_per_day"] != 2 {
		t.Errorf("a call refused for its turn spent the budget: %v", w.budgets.used)
	}
}

// unreadBody fails its test when anybody reads it.
type unreadBody struct{ t *testing.T }

func (b unreadBody) Read([]byte) (int, error) {
	b.t.Error("the body is read")
	return 0, http.ErrBodyNotAllowed
}

// A handshake is one of the calls of its second before its body is read (§6.5), whatever its bootstrap
// and body are; one whose bootstrap has not the form of any is refused unread too.
func TestAddonHandshakeIsCountedBeforeItsBody(t *testing.T) {
	for _, peer := range []string{peerRuns, peerLocal} {
		w := newPeerWorld(t)
		api := w.handshakes(t)
		knock := func(bootstrap string) addonAnswer {
			return send(api(peer), http.MethodPost, sessionPath, unreadBody{t}, "Content-Type", "application/json", "Authorization", v3auth.BootstrapScheme+bootstrap)
		}
		bad := `{"sdk": "x", "addon_api": ` + zeros(100) + `}`
		for i := range v3auth.CallRates().RPS {
			if i%2 == 0 {
				expect(t, peer+": no bootstrap", knock("x"), http.StatusUnauthorized, "bootstrap_invalid")
				continue
			}
			if got := call(api(peer), http.MethodPost, sessionPath, bad, "Authorization", v3auth.BootstrapScheme+peerBootstrap("runs")); got.status != http.StatusUnprocessableEntity {
				t.Fatalf("%s: a body past the schema: %d %s", peer, got.status, got.body)
			}
		}
		got := knock(peerBootstrap("runs"))
		expect(t, peer+": past the rate", got, http.StatusTooManyRequests, "rate_limited")
		if got.value != "rps" || got.retryAfter == "" {
			t.Errorf("%s: value %q, Retry-After %q", peer, got.value, got.retryAfter)
		}
	}
}
