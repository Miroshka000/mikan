package api

import (
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// What a body costs the panel and what it waits for: the answer to one it refuses, the limits of the
// short calls, and the rights a call goes by when its body came late.

// zeros is a JSON array of n zeros.
func zeros(n int) string { return "[" + strings.TrimSuffix(strings.Repeat("0,", n), ",") + "]" }

// allocated is how much memory do takes from the heap, freed or not.
func allocated(do func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	do()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A refusal of a body is small whatever the body was: huma names every fault and quotes the whole
// object at each field it does not know, 318 MiB for 60 KB of them.
func TestRefusalOfABodyIsBounded(t *testing.T) {
	w := newV3World(t)
	w.grant(map[string]v3store.StoredPermission{"service:read": {}, "pages:write": {}, "traffic-control:write": {}}, nil)
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/' || iid, tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
	list := func(n int, item string) string {
		return "[" + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + "]"
	}
	var fields strings.Builder
	for i := range 49_000 {
		fmt.Fprintf(&fields, `,"%05d":0`, i)
	}
	doc := func(language, text string) string {
		return `{"title":"a","body":"b","i18n":{"` + language + `":` + text + `}}`
	}
	var unknown strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&unknown, `, "k%05d": 0`, i)
	}
	for _, c := range []struct {
		name, path, body string
		mib              uint64
	}{
		{"unknown fields", "/api/v1/telegram/preview", `{"text": "hi"` + unknown.String() + `}`, 16},
		{"a field with a long name", "/api/v1/telegram/preview", `{"text": "hi", "` + strings.Repeat("k", 500<<10) + `": 0}`, 16},
		{"a poll of no lanes", addonInboxPath + "/poll", `{"max": 1, "wait_ms": 0, "lanes": ` + zeros(8000) + `}`, 16},
		{"a batch of no operations", kvPath + "-batch", `{"ops": ` + zeros(520_000) + `}`, 16},
		{"a batch of empty operations", kvPath + "-batch", `{"ops": ` + list(349_000, "{}") + `}`, 16},
		{"a batch of deep operations", kvPath + "-batch", `{"ops": ` + list(100, "["+list(100, `{"a":[]}`)+"]") + `}`, 64},
		{"lists of routes", "/api/v1/settings/routes/preview", `{"sub_routes": {"lists": ` + list(349_000, "{}") + `}}`, 16},
		{"as many lists of routes as a body may have", "/api/v1/settings/routes/preview", `{"sub_routes": {"lists": ` + list(8000, "{}") + `}}`, 64},
		{"a language with a long name", "/api/v1/sub-docs", doc(strings.Repeat("k", 100<<10), "{"+fields.String()[1:]+"}"), 16},
		{"a language of unknown fields", "/api/v1/sub-docs", doc(strings.Repeat("k", bodyNameMax), "{"+fields.String()[1:]+"}"), 16},
	} {
		var got addonAnswer
		took := allocated(func() { got = w.addon(http.MethodPost, c.path, c.body, idempotencyHeader, "k") })
		if got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d, want 422", c.name, got.status)
		}
		if len(got.body) > 64<<10 {
			t.Errorf("%s: an answer of %d KiB", c.name, len(got.body)>>10)
		}
		if took > c.mib<<20 {
			t.Errorf("%s: %d MiB allocated, want no more than %d", c.name, took>>20, c.mib)
		}
		t.Logf("%s: an answer of %d bytes, %d MiB allocated", c.name, len(got.body), took>>20)
	}
}

// The bounds of a body are not for a value the addon keeps: long arrays in a batch are written as they are.
func TestBatchOfLongValues(t *testing.T) {
	w := newV3World(t)
	op := func(key string) string { return `{"op": "put", "key": "` + key + `", "value": ` + zeros(32_000) + `}` }
	got := w.addon(http.MethodPost, kvPath+"-batch", `{"ops": [`+op("a")+`,`+op("b")+`]}`)
	if got.status != http.StatusOK || strings.Count(got.body, `"status":200`) != 2 {
		t.Errorf("%d %s", got.status, got.body)
	}
}

// A call with only a few short fields to send takes 16 KiB (addon_api.yaml), the handshake among them,
// and what is no bootstrap is refused with nothing of its body read.
func TestAddonShortBodies(t *testing.T) {
	w := newV3World(t)
	pad := `"pad": "` + strings.Repeat("x", addonShortBodyMax) + `"}`
	lease := addonInboxPath + "/l_" + strings.Repeat("a", 32)
	for path, body := range map[string]string{
		sessionPath:                    `{"sdk": "go", "addon_api": ["3.0"], `,
		addonInboxPath + "/poll":       `{"lanes": ["control"], "max": 1, "wait_ms": 0, `,
		lease + "/extend":              `{"ms": 1, `,
		addonInboxPath + "/ack":        `{"lane": "events", "upto": 1, `,
		addonStatusPath:                `{"status": "ok", `,
		"/api/v1/addon/grant/requests": `{"scope": "users:read", `,
		kvPath + "-incr":               `{"key": "n", `,
	} {
		send := func(body string) addonAnswer {
			if path == sessionPath {
				return w.handshake(1, body)
			}
			return w.addon(http.MethodPost, path, body, idempotencyHeader, "k")
		}
		expect(t, path, send(body+pad), http.StatusRequestEntityTooLarge, "body_too_large")
		if got := send(body + `"pad": 0}`); got.detail == "body_too_large" {
			t.Errorf("%s: a short body: %d %s", path, got.status, got.body)
		}
	}
	unread := failingReader{t}
	expect(t, "no bootstrap", send(w.via(v3Peer, true), http.MethodPost, sessionPath, unread, "Authorization", v3auth.BootstrapScheme+"x"),
		http.StatusUnauthorized, "bootstrap_invalid")
}

// failingReader is a body nobody may read.
type failingReader struct{ t *testing.T }

func (r failingReader) Read([]byte) (int, error) {
	r.t.Error("the body is read")
	return 0, fmt.Errorf("not to be read")
}

// A call whose body comes late goes by the rights of now, not by those its headers met (И11): what the
// admin took away in between it does not do.
func TestAddonCallWithALateBodyGoesByTheRightsOfNow(t *testing.T) {
	bundle := string(uiGzip(t, uiTar(t, uiPage)))
	for _, c := range []struct {
		name string
		take func(w *v3World)
		// What the campaign and the calls of an operation without a scope are answered.
		campaign, plain       int
		campaignWhy, plainWhy string
	}{
		{"nothing", func(*v3World) {}, http.StatusCreated, http.StatusOK, "", ""},
		{"the scope", func(w *v3World) { w.grant(map[string]v3store.StoredPermission{}, nil) }, http.StatusForbidden, http.StatusOK, "scope_denied", ""},
		{"the grant", func(w *v3World) {
			w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'emergency_stop', suspended_at = 1`)
		}, http.StatusForbidden, http.StatusForbidden, "grant_suspended", "grant_suspended"},
		{"the installation", func(w *v3World) { w.exec(`UPDATE addon_installs SET state = 'removed', removed_at = 1`) },
			http.StatusUnauthorized, http.StatusUnauthorized, "unauthorized", "unauthorized"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newV3World(t)
			w.grant(map[string]v3store.StoredPermission{"campaigns:write": {Objects: []addonauth.Selector{addonauth.SelectorOwn}}}, nil)
			w.manifestBundle(bundleSum([]byte(bundle)))
			campaign := w.slow(http.MethodPost, "/api/v1/campaigns", `{"name": "spring"}`, idempotencyHeader, "k1")
			batch := w.slow(http.MethodPost, kvPath+"-batch", `{"ops": [{"op": "put", "key": "a", "value": 1}]}`)
			put := w.slow(http.MethodPut, kvPath+"/b", "value")
			upload := w.slow(http.MethodPut, uiBundlePath, bundle)
			time.Sleep(1200 * time.Millisecond) // past the second a call may go by what was read for it
			c.take(w)
			expect(t, "the campaign", campaign(), c.campaign, c.campaignWhy)
			expect(t, "the batch", batch(), c.plain, c.plainWhy)
			expect(t, "the value", put(), c.plain, c.plainWhy)
			uploaded := c.plain
			if uploaded == http.StatusOK {
				uploaded = http.StatusNoContent
			}
			expect(t, "the bundle", upload(), uploaded, c.plainWhy)
			campaigns, values, bundles := int64(0), int64(0), int64(0)
			if c.campaign == http.StatusCreated {
				campaigns = 1
			}
			if c.plain == http.StatusOK {
				values, bundles = 2, 1
			}
			for table, want := range map[string]int64{"campaigns": campaigns, "addon_kv": values, "addon_ui_bundles": bundles} {
				if n := w.count(`SELECT count(*) FROM ` + table); n != want {
					t.Errorf("%d rows of %s, want %d", n, table, want)
				}
			}
		})
	}
}

// The ids of a bulk change are each given once, and a malformed list of them costs no more than its
// size: huma would compare its objects each with each.
func TestEachIDOnce(t *testing.T) {
	if err := eachOnce("body.ids", []int64{3, 1}); err != nil {
		t.Errorf("two ids: %v", err)
	}
	w := newV3World(t)
	for path, field := range map[string]string{"/api/v1/inbounds/exit": "ids", "/api/v1/node-profiles/1/apply": "node_ids"} {
		body := func(ids string) string { return `{"` + field + `": ` + ids + `, "outbound": "direct"}` }
		if field == "node_ids" {
			body = func(ids string) string { return `{"node_ids": ` + ids + `}` }
		}
		got := w.admin(http.MethodPost, path, body("[3, 1, 3]"))
		if got.status != http.StatusUnprocessableEntity || !strings.Contains(got.body, "body."+field) {
			t.Errorf("%s, one id twice: %d %s", path, got.status, got.body)
		}
		started := time.Now()
		objects := "[" + strings.TrimSuffix(strings.Repeat(`{"a":[]},`, 5000), ",") + "]"
		expect(t, path+", objects for ids", w.admin(http.MethodPost, path, body(objects)), http.StatusUnprocessableEntity, "validation failed")
		if took := time.Since(started); took > time.Second {
			t.Errorf("%s: %v for a malformed list", path, took)
		}
	}
}
