package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/addonkv"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/settings"
)

const kvPath = "/api/v1/addon/kv"

// kvAnswer is an answer of a KV operation on the addon listener.
type kvAnswer struct {
	status      int
	etag        string
	contentType string
	body        []byte
	problem     v3auth.Problem
}

// value is errors[0].value of a refusal, location its location.
func (a kvAnswer) value() (value any, location string) {
	if len(a.problem.Errors) == 0 {
		return nil, ""
	}
	return a.problem.Errors[0].Value, a.problem.Errors[0].Location
}

// kv calls a KV operation as the installation; headers go in pairs of name and value.
func (w *v3World) kv(method, path string, body []byte, headers ...string) kvAnswer {
	w.t.Helper()
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.Header.Set("Authorization", bearerAccess+w.token)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	w.via(v3Peer, true).ServeHTTP(rec, r)
	raw, _ := io.ReadAll(rec.Body)
	a := kvAnswer{status: rec.Code, etag: rec.Header().Get("ETag"), contentType: rec.Header().Get("Content-Type"), body: raw}
	if rec.Code >= http.StatusBadRequest {
		_ = json.Unmarshal(raw, &a.problem)
	}
	return a
}

// kvJSON is kv with a JSON body and its answer decoded into out.
func (w *v3World) kvJSON(method, path string, body any, out any) kvAnswer {
	w.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		w.t.Fatal(err)
	}
	a := w.kv(method, path, raw, "Content-Type", "application/json")
	if a.status < http.StatusBadRequest && out != nil {
		if err := json.Unmarshal(a.body, out); err != nil {
			w.t.Fatalf("%s %s: %v in %s", method, path, err, a.body)
		}
	}
	return a
}

// kvStore is the store the handlers write through, for what another namespace holds.
func (w *v3World) kvStore() *addonkv.Store {
	return addonkv.New(w.st, settings.New(w.st.Q), w.now)
}

func expectKV(t *testing.T, name string, got kvAnswer, status int, detail string) {
	t.Helper()
	if got.status != status || got.problem.Detail != detail {
		t.Errorf("%s: %d %q, want %d %q (%s)", name, got.status, got.problem.Detail, status, detail, got.body)
	}
	if unfilledHint.MatchString(got.problem.Hint) {
		t.Errorf("%s: the hint keeps its placeholder: %q", name, got.problem.Hint)
	}
}

// expectInvalid: the request is refused whole as malformed, at location.
func expectInvalid(t *testing.T, name string, got kvAnswer, location string) {
	t.Helper()
	if _, at := got.value(); got.status != http.StatusUnprocessableEntity || at != location {
		t.Errorf("%s: %d at %q, want 422 at %q (%s)", name, got.status, at, location, got.body)
	}
}

type kvList struct {
	Items []struct {
		Key         string          `json:"key"`
		Value       json.RawMessage `json:"value"`
		ValueBase64 *string         `json:"value_base64"`
		Version     int64           `json:"version"`
		ExpiresAt   *time.Time      `json:"expires_at"`
	} `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

func (w *v3World) kvList(query string) kvList {
	w.t.Helper()
	var out kvList
	if a := w.kvJSON(http.MethodGet, kvPath+query, nil, &out); a.status != http.StatusOK {
		w.t.Fatalf("list %s: %d %s", query, a.status, a.body)
	}
	return out
}

// A value goes in and comes back as bytes with its version in the ETag; If-Match and
// if_absent refuse with 412 kv_version_mismatch and change nothing.
func TestAddonKVValueAndVersion(t *testing.T) {
	w := newV3World(t)
	path := kvPath + "/order:88123"
	put := w.kv(http.MethodPut, path, []byte(`{"state":"paid"}`))
	if put.status != http.StatusOK || put.etag != `"1"` || string(bytes.TrimSpace(put.body)) != `{"version":1}` {
		t.Fatalf("put: %d %s %s", put.status, put.etag, put.body)
	}
	got := w.kv(http.MethodGet, path, nil)
	if got.status != http.StatusOK || string(got.body) != `{"state":"paid"}` || got.etag != `"1"` || got.contentType != "application/octet-stream" {
		t.Fatalf("get: %d %s %s %s", got.status, got.etag, got.contentType, got.body)
	}
	stale := w.kv(http.MethodPut, path, []byte("x"), "If-Match", `"7"`, "Accept-Language", "ru")
	expectKV(t, "a stale If-Match", stale, http.StatusPreconditionFailed, "kv_version_mismatch")
	if want := spec.Errors["kv_version_mismatch"].Hint.In(spec.LangRu); stale.problem.Hint != want {
		t.Errorf("the hint in the addon's language: %q, want %q", stale.problem.Hint, want)
	}
	if a := w.kv(http.MethodPut, path, []byte(`{"state":"sent"}`), "If-Match", `"1"`); a.status != http.StatusOK || a.etag != `"2"` {
		t.Fatalf("the current If-Match: %d %s %s", a.status, a.etag, a.body)
	}
	expectKV(t, "if_absent over a live value", w.kv(http.MethodPut, path+"?if_absent=1", []byte("x")), http.StatusPreconditionFailed, "kv_version_mismatch")
	expectKV(t, "a delete of a stale version", w.kv(http.MethodDelete, path, nil, "If-Match", `"1"`), http.StatusPreconditionFailed, "kv_version_mismatch")
	if a := w.kv(http.MethodGet, path, nil); string(a.body) != `{"state":"sent"}` {
		t.Fatalf("a refused write changed the value: %s", a.body)
	}
	expectInvalid(t, "a version that is none", w.kv(http.MethodPut, path, []byte("x"), "If-Match", `W/"2"`), "header.If-Match")
	if a := w.kv(http.MethodDelete, path, nil, "If-Match", `"2"`); a.status != http.StatusNoContent || len(a.body) != 0 {
		t.Fatalf("delete: %d %s", a.status, a.body)
	}
	if a := w.kv(http.MethodGet, path, nil); a.status != http.StatusNotFound {
		t.Fatalf("deleted: %d %s", a.status, a.body)
	}
	if a := w.kv(http.MethodDelete, path, nil); a.status != http.StatusNoContent {
		t.Fatalf("a delete of no value: %d %s", a.status, a.body)
	}
	expectInvalid(t, "a bad key", w.kv(http.MethodPut, kvPath+"/a%20b", []byte("x")), "path.key")
}

// A value over 64 KiB is 413 kv_value_too_large, however large the body: the handler reads no
// more of it than the limit.
func TestAddonKVValueTooLarge(t *testing.T) {
	w := newV3World(t)
	if a := w.kv(http.MethodPut, kvPath+"/big", bytes.Repeat([]byte("x"), addonkv.MaxValue)); a.status != http.StatusOK {
		t.Fatalf("64 KiB: %d %s", a.status, a.body)
	}
	for _, size := range []int{addonkv.MaxValue + 1, 2 << 20} {
		expectKV(t, fmt.Sprintf("%d bytes", size), w.kv(http.MethodPut, kvPath+"/big", bytes.Repeat([]byte("y"), size)),
			http.StatusRequestEntityTooLarge, "kv_value_too_large")
	}
	if a := w.kv(http.MethodGet, kvPath+"/big", nil); a.status != http.StatusOK || a.etag != `"1"` || a.body[0] != 'x' {
		t.Fatalf("a refused value was written: %d %s", a.status, a.etag)
	}
}

// The admin's limit bounds the installation's store: past it a write and a counter are 507
// kv_quota_exceeded with the budget kv_mib, a read and a delete still work.
func TestAddonKVQuota(t *testing.T) {
	w := newV3World(t)
	if err := settings.Set(context.Background(), settings.New(w.st.Q), addonkv.LimitKey, int64(1)); err != nil {
		t.Fatal(err)
	}
	// A value takes its key, its bytes and RowBytes: 15 of these fit in a MiB, the 16th does not.
	value := bytes.Repeat([]byte("x"), addonkv.MaxValue)
	const quota, each = 1 << 20, len("fill:00") + addonkv.MaxValue + addonkv.RowBytes
	for n := range quota / each {
		if a := w.kv(http.MethodPut, fmt.Sprintf("%s/fill:%02d", kvPath, n), value); a.status != http.StatusOK {
			t.Fatalf("value %d: %d %s", n, a.status, a.body)
		}
	}
	full := w.kv(http.MethodPut, kvPath+"/fill:15", value)
	expectKV(t, "past the quota", full, http.StatusInsufficientStorage, "kv_quota_exceeded")
	if v, location := full.value(); v != kvBudget || location != "budget" || !strings.Contains(full.problem.Hint, kvBudget) {
		t.Errorf("the budget: %v at %q, hint %q", v, location, full.problem.Hint)
	}
	if b := spec.Budgets[kvBudget]; b.Kind != "quota" || b.Unit != "MiB" || b.Default.N != addonkv.DefaultMiB {
		t.Errorf("budgets.yaml has no quota %s of %d MiB: %+v", kvBudget, addonkv.DefaultMiB, b)
	}
	if a := w.kv(http.MethodPut, kvPath+"/pad", value[:quota-quota/each*each-len("pad")-addonkv.RowBytes]); a.status != http.StatusOK {
		t.Fatalf("up to the quota exactly: %d %s", a.status, a.body)
	}
	expectKV(t, "a counter past the quota", w.kvJSON(http.MethodPost, kvPath+"-incr", map[string]any{"key": "n", "by": 1}, nil),
		http.StatusInsufficientStorage, "kv_quota_exceeded")
	var batch kvBatchAnswer
	w.kvJSON(http.MethodPost, kvPath+"-batch", map[string]any{"ops": []map[string]any{
		{"op": "put", "key": "more", "value": strings.Repeat("z", 1000)},
		{"op": "get", "key": "fill:00"},
		{"op": "delete", "key": "fill:01"},
	}}, &batch)
	if got := batch.statuses(); got != "507 kv_quota_exceeded, 200, 204" {
		t.Errorf("a batch past the quota: %s", got)
	}
}

// A value with a TTL is gone when it ends; its end is in the list. A TTL is 1 to 366 days.
func TestAddonKVTTL(t *testing.T) {
	w := newV3World(t)
	if a := w.kv(http.MethodPut, kvPath+"/sent:917?ttl=60&if_absent=1", []byte("1")); a.status != http.StatusOK {
		t.Fatalf("a mark: %d %s", a.status, a.body)
	}
	written := w.now()
	list := w.kvList("")
	if len(list.Items) != 1 || list.Items[0].ExpiresAt == nil || !list.Items[0].ExpiresAt.Equal(written.Add(60*time.Second)) {
		t.Fatalf("the end in the list: %+v", list.Items)
	}
	w.clock.Add(60)
	if a := w.kv(http.MethodGet, kvPath+"/sent:917", nil); a.status != http.StatusNotFound {
		t.Fatalf("an expired value: %d %s", a.status, a.body)
	}
	if list := w.kvList(""); len(list.Items) != 0 {
		t.Fatalf("an expired value listed: %+v", list.Items)
	}
	for _, ttl := range []string{"0", "-1", "31622401", "soon"} {
		expectInvalid(t, "ttl "+ttl, w.kv(http.MethodPut, kvPath+"/t?ttl="+ttl, []byte("v")), "query.ttl")
	}
	if a := w.kv(http.MethodPut, kvPath+"/t?ttl=31622400", []byte("v")); a.status != http.StatusOK {
		t.Fatalf("366 days: %d %s", a.status, a.body)
	}
	if list := w.kvList("?prefix=t"); len(list.Items) != 1 || list.Items[0].ExpiresAt == nil || list.Items[0].ExpiresAt.Location() != time.UTC {
		t.Fatalf("the end of 366 days: %+v", list.Items)
	}
}

// The list goes by key under the prefix, a page at a time by its cursor, with each value as
// JSON, or in base64 when it is no JSON.
func TestAddonKVCursor(t *testing.T) {
	w := newV3World(t)
	for _, kv := range [][2]string{{"user:1", `{"n":1}`}, {"user:2", `"two"`}, {"user:3", "menu=12"}, {"order:1", "7"}} {
		if a := w.kv(http.MethodPut, kvPath+"/"+kv[0], []byte(kv[1])); a.status != http.StatusOK {
			t.Fatalf("put %s: %d %s", kv[0], a.status, a.body)
		}
	}
	first := w.kvList("?prefix=user:&limit=2")
	if len(first.Items) != 2 || first.Items[0].Key != "user:1" || string(first.Items[0].Value) != `{"n":1}` ||
		string(first.Items[1].Value) != `"two"` || first.NextCursor == nil || *first.NextCursor != "user:2" {
		t.Fatalf("the first page: %+v next %v", first.Items, first.NextCursor)
	}
	last := w.kvList("?prefix=user:&limit=2&cursor=" + *first.NextCursor)
	if len(last.Items) != 1 || last.Items[0].Key != "user:3" || last.NextCursor != nil {
		t.Fatalf("the last page: %+v next %v", last.Items, last.NextCursor)
	}
	text := last.Items[0]
	if text.Value != nil || text.ValueBase64 == nil || *text.ValueBase64 != base64.StdEncoding.EncodeToString([]byte("menu=12")) ||
		text.Version != 1 || text.ExpiresAt != nil {
		t.Fatalf("a value that is no JSON: %+v", text)
	}
	if all := w.kvList(""); len(all.Items) != 4 || all.Items[0].Key != "order:1" || string(all.Items[0].Value) != "7" || all.NextCursor != nil {
		t.Fatalf("everything: %+v", all.Items)
	}
	for query, location := range map[string]string{"?limit=0": "query.limit", "?limit=1001": "query.limit",
		"?prefix=a%20b": "query.prefix", "?cursor=" + strings.Repeat("k", 257): "query.cursor"} {
		expectInvalid(t, "list "+query, w.kv(http.MethodGet, kvPath+query, nil), location)
	}
}

// A key holds "/", which the path carries percent-encoded; unencoded it is another path.
func TestAddonKVSlashInKey(t *testing.T) {
	w := newV3World(t)
	if a := w.kv(http.MethodPut, kvPath+"/user%2F1", []byte("v1")); a.status != http.StatusOK {
		t.Fatalf("put: %d %s", a.status, a.body)
	}
	if a := w.kv(http.MethodGet, kvPath+"/user%2F1", nil); a.status != http.StatusOK || string(a.body) != "v1" {
		t.Fatalf("get: %d %s", a.status, a.body)
	}
	if list := w.kvList("?prefix=user/"); len(list.Items) != 1 || list.Items[0].Key != "user/1" {
		t.Fatalf("the key as it is: %+v", list.Items)
	}
	if e, err := w.kvStore().Do(context.Background(), v3IID, addonkv.Op{Kind: addonkv.OpGet, Key: "user/1"}); err != nil || string(e.Value) != "v1" {
		t.Fatalf("the stored key: %+v %v", e, err)
	}
	if a := w.kv(http.MethodGet, kvPath+"/user/1", nil); a.status != http.StatusNotFound {
		t.Fatalf("an unencoded slash: %d %s", a.status, a.body)
	}
	if a := w.kv(http.MethodDelete, kvPath+"/user%2F1", nil); a.status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", a.status, a.body)
	}
}

// "." and ".." are no keys: in a path they name another address, so the panel refuses them
// spelled %2E too, in a counter and in a batch. A key that only holds dots goes as any other.
func TestAddonKVDotKeys(t *testing.T) {
	w := newV3World(t)
	for _, key := range []string{"%2E", "%2E%2E"} {
		expectInvalid(t, "PUT "+key, w.kv(http.MethodPut, kvPath+"/"+key, []byte("v")), "path.key")
	}
	if a := w.kv(http.MethodPut, kvPath+"/..", []byte("v")); a.status < http.StatusMultipleChoices {
		t.Fatalf("a path of ..: %d %s", a.status, a.body)
	}
	expectInvalid(t, "a counter of ..", w.kvJSON(http.MethodPost, kvPath+"-incr", map[string]any{"key": ".."}, nil), "body.key")
	expectInvalid(t, "a batch of .", w.kvJSON(http.MethodPost, kvPath+"-batch",
		map[string]any{"ops": []map[string]any{{"op": "put", "key": ".", "value": 1}}}, nil), "body.ops[0].key")
	for _, key := range []string{"...", ".env", "a%2F..%2Fb", "%2E%2E%2Fb"} {
		if a := w.kv(http.MethodPut, kvPath+"/"+key, []byte("v")); a.status != http.StatusOK {
			t.Errorf("PUT %s: %d %s", key, a.status, a.body)
		}
	}
	keys := []string{}
	for _, item := range w.kvList("?prefix=.").Items {
		keys = append(keys, item.Key)
	}
	if got := strings.Join(keys, " "); got != "... ../b .env" {
		t.Fatalf("the keys under the prefix .: %s", got)
	}
}

// A body past the operation's limit of a MiB is 413 body_too_large, the contract's code, and
// nothing of it runs; a batch of 64 KiB values that stays under it goes.
func TestAddonKVBodyTooLarge(t *testing.T) {
	w := newV3World(t)
	ops := make([]map[string]any, 20)
	for i := range ops {
		ops[i] = map[string]any{"op": "put", "key": fmt.Sprintf("big:%02d", i), "value": strings.Repeat("x", 60<<10)}
	}
	expectKV(t, "a batch of 1.2 MiB", w.kvJSON(http.MethodPost, kvPath+"-batch", map[string]any{"ops": ops}, nil),
		http.StatusRequestEntityTooLarge, "body_too_large")
	if list := w.kvList(""); len(list.Items) != 0 {
		t.Fatalf("a refused batch wrote %d values", len(list.Items))
	}
	expectKV(t, "a counter of 2 MiB", w.kvJSON(http.MethodPost, kvPath+"-incr", map[string]any{"key": "n", "pad": strings.Repeat("x", 2<<20)}, nil),
		http.StatusRequestEntityTooLarge, "body_too_large")
	var got kvBatchAnswer
	if a := w.kvJSON(http.MethodPost, kvPath+"-batch", map[string]any{"ops": ops[:16]}, &got); a.status != http.StatusOK ||
		got.statuses() != strings.TrimSuffix(strings.Repeat("200, ", 16), ", ") {
		t.Fatalf("a batch under a MiB: %d %s", a.status, got.statuses())
	}
}

type kvIncr struct {
	Key     string `json:"key"`
	Value   int64  `json:"value"`
	Version int64  `json:"version"`
}

// incr counts from 0 where no value is, by 1 unless told otherwise, and refuses a value that
// is no count.
func TestAddonKVIncr(t *testing.T) {
	w := newV3World(t)
	path := kvPath + "-incr"
	var got kvIncr
	if a := w.kvJSON(http.MethodPost, path, map[string]any{"key": "invites:1042", "by": 2}, &got); a.status != http.StatusOK || got != (kvIncr{"invites:1042", 2, 1}) {
		t.Fatalf("from zero: %d %+v %s", a.status, got, a.body)
	}
	if a := w.kvJSON(http.MethodPost, path, map[string]any{"key": "invites:1042"}, &got); a.status != http.StatusOK || got != (kvIncr{"invites:1042", 3, 2}) {
		t.Fatalf("by 1 by default: %d %+v %s", a.status, got, a.body)
	}
	if a := w.kv(http.MethodGet, kvPath+"/invites:1042", nil); string(a.body) != "3" || a.etag != `"2"` {
		t.Fatalf("read back: %s %s", a.body, a.etag)
	}
	w.kv(http.MethodPut, kvPath+"/state", []byte(`{"state":"paid"}`))
	expectInvalid(t, "no count", w.kvJSON(http.MethodPost, path, map[string]any{"key": "state", "by": 1}, nil), "body.key")
	expectInvalid(t, "a bad key", w.kvJSON(http.MethodPost, path, map[string]any{"key": "a b", "by": 1}, nil), "body.key")
	expectInvalid(t, "ttl 0", w.kvJSON(http.MethodPost, path, map[string]any{"key": "n", "ttl": 0}, nil), "body.ttl")
	if a := w.kvJSON(http.MethodPost, path, map[string]any{"key": "rate", "ttl": 60, "extra": true}, &got); a.status != http.StatusOK || got.Value != 1 {
		t.Fatalf("with a ttl and a field the panel does not know: %d %s", a.status, a.body)
	}
	w.clock.Add(61)
	if a := w.kvJSON(http.MethodPost, path, map[string]any{"key": "rate"}, &got); a.status != http.StatusOK || got.Value != 1 || got.Version != 2 {
		t.Fatalf("past its end it counts anew: %d %+v", a.status, got)
	}
}

type kvBatchAnswer struct {
	Results []struct {
		Status      int             `json:"status"`
		Value       json.RawMessage `json:"value"`
		ValueBase64 *string         `json:"value_base64"`
		Version     int64           `json:"version"`
		Code        string          `json:"code"`
	} `json:"results"`
}

// statuses are the results as "status code" by operation.
func (b kvBatchAnswer) statuses() string {
	out := make([]string, len(b.Results))
	for i, r := range b.Results {
		out[i] = strings.TrimSpace(fmt.Sprintf("%d %s", r.Status, r.Code))
	}
	return strings.Join(out, ", ")
}

// A batch runs its operations in order, each with its own status; a malformed one refuses the
// batch before any runs.
func TestAddonKVBatch(t *testing.T) {
	w := newV3World(t)
	path := kvPath + "-batch"
	w.kv(http.MethodPut, kvPath+"/order:88123", []byte(`{"state":"paid"}`))
	w.kv(http.MethodPut, kvPath+"/menu", []byte("menu=12"))
	var got kvBatchAnswer
	a := w.kvJSON(http.MethodPost, path, map[string]any{"ops": []map[string]any{
		{"op": "get", "key": "order:88123"},
		{"op": "put", "key": "order:88124", "value": map[string]string{"state": "new"}, "if_absent": true},
		{"op": "put", "key": "order:88124", "value": map[string]string{"state": "again"}, "if_absent": true},
		{"op": "get", "key": "order:88124"},
		{"op": "get", "key": "none"},
		{"op": "delete", "key": "order:88123", "if_match": 9},
		{"op": "delete", "key": "order:88123", "if_match": 1},
		{"op": "put", "key": "big", "value": strings.Repeat("x", addonkv.MaxValue)},
		{"op": "put", "key": "user/1", "value": 5, "ttl": 60},
		{"op": "get", "key": "menu"},
	}}, &got)
	if a.status != http.StatusOK {
		t.Fatalf("batch: %d %s", a.status, a.body)
	}
	if s := got.statuses(); s != "200, 200, 412 kv_version_mismatch, 200, 404, 412 kv_version_mismatch, 204, 413 kv_value_too_large, 200, 200" {
		t.Fatalf("statuses: %s", s)
	}
	r := got.Results
	if string(r[0].Value) != `{"state":"paid"}` || r[0].Version != 1 || r[1].Version != 1 || r[1].Value != nil ||
		string(r[3].Value) != `{"state":"new"}` || r[8].Version != 1 {
		t.Fatalf("values and versions: %s", a.body)
	}
	if r[9].Value != nil || r[9].ValueBase64 == nil || *r[9].ValueBase64 != base64.StdEncoding.EncodeToString([]byte("menu=12")) {
		t.Fatalf("a value that is no JSON: %s", a.body)
	}
	if b := w.kv(http.MethodGet, kvPath+"/order:88124", nil); string(b.body) != `{"state":"new"}` {
		t.Fatalf("what the batch wrote: %s", b.body)
	}
	tooMany := make([]map[string]any, addonkv.MaxBatch+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"op": "get", "key": "k"}
	}
	for name, c := range map[string]struct {
		ops      []map[string]any
		location string
	}{
		"a bad key":           {[]map[string]any{{"op": "put", "key": "ok", "value": 1}, {"op": "get", "key": "a b"}}, "body.ops[1].key"},
		"a put without value": {[]map[string]any{{"op": "put", "key": "k"}}, "body.ops[0].value"},
		"an unknown op":       {[]map[string]any{{"op": "incr", "key": "k"}}, "body.ops[0].op"},
		"no operations":       {[]map[string]any{}, "body.ops"},
		"101 operations":      {tooMany, "body.ops"},
	} {
		expectInvalid(t, name, w.kvJSON(http.MethodPost, path, map[string]any{"ops": c.ops}, nil), c.location)
	}
	if b := w.kv(http.MethodGet, kvPath+"/ok", nil); b.status != http.StatusNotFound {
		t.Fatalf("a refused batch ran: %d", b.status)
	}
}

// A batch's answer carries about a MiB of values, one at least: a get past that is 413
// kv_answer_full, and the addon reads that key alone. The writes of the batch go as ever.
func TestAddonKVBatchAnswerFull(t *testing.T) {
	w := newV3World(t)
	value := bytes.Repeat([]byte{0xff}, addonkv.MaxValue) // no JSON: the answer has it in base64
	ops := []map[string]any{}
	for i := range 20 {
		key := fmt.Sprintf("big:%02d", i)
		if a := w.kv(http.MethodPut, kvPath+"/"+key, value); a.status != http.StatusOK {
			t.Fatalf("put %s: %d %s", key, a.status, a.body)
		}
		ops = append(ops, map[string]any{"op": "get", "key": key})
	}
	ops = append(ops, map[string]any{"op": "put", "key": "after", "value": 1})
	var got kvBatchAnswer
	a := w.kvJSON(http.MethodPost, kvPath+"-batch", map[string]any{"ops": ops}, &got)
	// 16 values of 64 KiB make a MiB: the other 4 gets wait for a GET each.
	want := strings.Repeat("200, ", 16) + strings.Repeat("413 kv_answer_full, ", 4) + "200"
	if s := got.statuses(); a.status != http.StatusOK || s != want {
		t.Fatalf("statuses: %d %s", a.status, s)
	}
	if len(a.body) > 3<<19 {
		t.Fatalf("an answer of %d bytes", len(a.body))
	}
	if r := got.Results[15]; r.ValueBase64 == nil || *r.ValueBase64 != base64.StdEncoding.EncodeToString(value) {
		t.Fatalf("the last value carried: %+v", r.Version)
	}
	if b := w.kv(http.MethodGet, kvPath+"/big:19", nil); b.status != http.StatusOK || !bytes.Equal(b.body, value) {
		t.Fatalf("a key read alone: %d", b.status)
	}
	if b := w.kv(http.MethodGet, kvPath+"/after", nil); string(b.body) != "1" {
		t.Fatalf("the put after the full answer: %d %s", b.status, b.body)
	}
}

// The namespace is the token's installation: another installation's store and an addon of
// protocol 2 under the same key are neither read, listed, changed nor deleted, whatever the
// request says.
func TestAddonKVOtherNamespaces(t *testing.T) {
	w := newV3World(t)
	ctx := context.Background()
	for _, ns := range []string{"inst2", "telegram"} {
		if _, err := w.kvStore().Do(ctx, ns, addonkv.Op{Kind: addonkv.OpPut, Key: "secret", Value: []byte(ns)}); err != nil {
			t.Fatal(err)
		}
	}
	if a := w.kv(http.MethodGet, kvPath+"/secret", nil, "X-Mikan-IID", "inst2"); a.status != http.StatusNotFound {
		t.Fatalf("read across: %d %s", a.status, a.body)
	}
	if list := w.kvList("?iid=inst2"); len(list.Items) != 0 {
		t.Fatalf("listed across: %+v", list.Items)
	}
	var got kvBatchAnswer
	w.kvJSON(http.MethodPost, kvPath+"-batch", map[string]any{"ops": []map[string]any{{"op": "get", "key": "secret"}}}, &got)
	if s := got.statuses(); s != "404" {
		t.Fatalf("a batch across: %s", s)
	}
	expectKV(t, "a CAS over the other's version", w.kv(http.MethodPut, kvPath+"/secret", []byte("x"), "If-Match", `"1"`),
		http.StatusPreconditionFailed, "kv_version_mismatch")
	w.kv(http.MethodDelete, kvPath+"/secret", nil)
	if a := w.kv(http.MethodPut, kvPath+"/secret", []byte("mine")); a.etag != `"1"` {
		t.Fatalf("its own key starts anew: %s %s", a.etag, a.body)
	}
	for _, ns := range []string{"inst2", "telegram"} {
		if e, err := w.kvStore().Do(ctx, ns, addonkv.Op{Kind: addonkv.OpGet, Key: "secret"}); err != nil || string(e.Value) != ns || e.Version != 1 {
			t.Errorf("%s after all that: %+v %v", ns, e, err)
		}
	}
}

// KV is the addon listener's alone: the main listener refuses it to everyone, the admin too.
func TestAddonKVOnTheMainListener(t *testing.T) {
	w := newV3World(t)
	main := w.via(v3Peer, false)
	expect(t, "the admin", call(main, http.MethodGet, kvPath, "", "Cookie", auth.CookieName+"="+w.cookie), http.StatusUnauthorized, "wrong_listener")
	expect(t, "the addon's token", call(main, http.MethodPut, kvPath+"/k", "v", "Authorization", bearerAccess+w.token), http.StatusUnauthorized, "wrong_listener")
}

// JSON nested deeper than an answer can hold around it comes in base64: the list and the batch answer
// with it all the same, and one within the bound comes as JSON.
func TestKVDeepValue(t *testing.T) {
	w := newV3World(t)
	nested := func(n int) []byte { return []byte(strings.Repeat("[", n) + strings.Repeat("]", n)) }
	deep, plain := nested(10_000), nested(bodyDepthMax)
	for key, value := range map[string][]byte{"deep": deep, "plain": plain, "past": nested(bodyDepthMax + 1)} {
		expectKV(t, key, w.kv(http.MethodPut, kvPath+"/"+key, value), http.StatusOK, "")
	}
	list := w.kvList("")
	if len(list.Items) != 3 {
		t.Fatalf("%d keys", len(list.Items))
	}
	for i, inBase64 := range []bool{true, true, false} { // deep, past, plain
		if it := list.Items[i]; (it.ValueBase64 != nil) != inBase64 || (it.Value == nil) != inBase64 {
			t.Errorf("the list, %s: value %.20s, base64 %v", it.Key, it.Value, it.ValueBase64 != nil)
		}
	}
	var got addonKVBatchOutput
	expectKV(t, "the batch", w.kvJSON(http.MethodPost, kvPath+"-batch", map[string]any{"ops": []any{
		map[string]any{"op": "get", "key": "deep"}, map[string]any{"op": "get", "key": "plain"},
	}}, &got.Body), http.StatusOK, "")
	if r := got.Body.Results; len(r) != 2 || r[0].ValueBase64 == nil || *r[0].ValueBase64 != base64.StdEncoding.EncodeToString(deep) || string(r[1].Value) != string(plain) {
		t.Errorf("the batch: %+v", r)
	}
}
