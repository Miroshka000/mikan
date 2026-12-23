package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/item"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/sdktest"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

// network is a panel that answers every call by answer, and a handshake with a session.
type network struct {
	panel  *sdktest.Panel
	answer func(*http.Request) *http.Response
	calls  atomic.Int64
	last   *http.Request
}

func (n *network) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/api/v1/addon/session" {
		return n.panel.RoundTrip(r)
	}
	n.calls.Add(1)
	n.last = r
	return n.answer(r), nil
}

func answerOf(status int, header http.Header, body string) func(*http.Request) *http.Response {
	return func(r *http.Request) *http.Response {
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}
	}
}

// outgoingTo is the side of a relay the application calls, with a session.
func outgoingTo(t *testing.T, answer func(*http.Request) *http.Response) (*network, *outgoing) {
	t.Helper()
	o := optionsIn(t, t.TempDir(), io.Discard)
	panel, err := sdktest.NewPanel(sdktest.Case{}, o.Bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	n := &network{panel: panel, answer: answer}
	r, err := o.assemble(n)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = r.out.session.Run(t.Context()) }()
	return n, r.out
}

func ask(out http.Handler, method, target, body string, header http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	for name, values := range header {
		r.Header[name] = values
	}
	rec := httptest.NewRecorder()
	out.ServeHTTP(rec, r)
	return rec
}

func TestPathsOfTheApplication(t *testing.T) {
	n, out := outgoingTo(t, answerOf(200, nil, "{}"))
	for target, want := range map[string]int{
		"/api/v1/addon/session": 403, "/api/v1/addon/inbox/poll": 403, "/api/v1/addon/inbox/ack": 403, "/api/v1/addon/inbox/l_1": 403,
		"/api/v1/addon/inbox": 403, "/api/v1/ADDON/Session": 403, "/api/v1/addon/%73ession": 403, "/api/v1/addon%2Fsession": 403,
		"/api/v1/addon/inbox/l_1%2Fextend": 403, "/api/v1/addon/inbox/l_1/extend/x": 403,
		"/api/v1/../x": 400, "//api/v1/x": 400, "/api/v1//addon/session": 400, "/api/v1/addon/session/": 400, "/api/v1/x/%2e%2e/addon/session": 400,
		"/api/v1/x%2F..%2Faddon/session": 400, "/api/v1/x%5C..": 400, "/api/v1/./x": 400, "/api/v1/": 400, "/api/v2/x": 400, "/panel/v2/x": 400, "/": 400,
		"http://panel/api/v1/users": 400,
	} {
		if got := ask(out, "POST", target, "", nil); got.Code != want {
			t.Errorf("%s: %d, want %d", target, got.Code, want)
		}
	}
	if n.calls.Load() != 0 {
		t.Errorf("the panel got %s", n.last.URL)
	}
	for _, target := range []string{"/api/v1/addon/inbox/l_1/extend", "/api/v1/addon/kv/a%2Fb?ttl=5", "/api/v1/users?q=%2e%2e", "/api/v1/of-a-later/panel"} {
		if got := ask(out, "POST", target, "", nil); got.Code != 200 || n.last.URL.RequestURI() != target {
			t.Errorf("%s: %d as %s", target, got.Code, n.last.URL)
		}
	}
}

func TestCredentialsStayWhereTheyAre(t *testing.T) {
	n, out := outgoingTo(t, answerOf(422, http.Header{"Set-Cookie": {"s=1"}, "Retry-After": {"7"}, "Content-Type": {"application/problem+json"}}, `{"detail":"a sentence of the panel"}`))
	got := ask(out, "PATCH", "/api/v1/users/7", `{"note":"x"}`, http.Header{"Authorization": {"Bearer mk_own"}, "Cookie": {"a=b"}, "Origin": {"http://evil"},
		"X-Forwarded-For": {"1.2.3.4"}, "Forwarded": {"for=1.2.3.4"}, "Content-Type": {"application/json"}, "If-Match": {"3"}, "Mikan-Interaction": {"itx_own"}})
	sent := n.last.Header
	if a := sent.Values("Authorization"); len(a) != 1 || a[0] != "Bearer mat_test_1" {
		t.Errorf("Authorization is %v", a)
	}
	for _, name := range []string{"Cookie", "Origin", "X-Forwarded-For", "Forwarded"} {
		if sent.Get(name) != "" {
			t.Errorf("%s went to the panel", name)
		}
	}
	for name, want := range map[string]string{"Content-Type": "application/json", "If-Match": "3", "Mikan-Interaction": "itx_own"} {
		if sent.Get(name) != want {
			t.Errorf("%s is %q", name, sent.Get(name))
		}
	}
	if key := sent.Get(headerKey); !strings.HasPrefix(key, "run:") {
		t.Errorf("the key outside of an item is %q", key)
	}
	// The refusal comes as it is, less what is of the panel's session.
	if got.Code != 422 || got.Body.String() != `{"detail":"a sentence of the panel"}` || got.Header().Get("Retry-After") != "7" || got.Header().Get("Set-Cookie") != "" {
		t.Errorf("the application got %d %v %s", got.Code, got.Header(), got.Body)
	}
	if strings.Contains(got.Body.String(), "mat_") {
		t.Error("the application got the token")
	}
}

func TestItemsOfTheApplication(t *testing.T) {
	n, out := outgoingTo(t, answerOf(200, nil, "{}"))
	key := func(tag, target string) string {
		rec := ask(out, "POST", target, "", http.Header{"Mikan-Item": {tag}})
		if rec.Code != 200 {
			return strconv.Itoa(rec.Code)
		}
		return n.last.Header.Get(headerKey)
	}
	const folders, grant = "/api/v1/folders", "/api/v1/users/7/extend"
	end := out.items.begin(item.Event(5, "itx_X"))
	got := []string{key("evt:5", folders), key("evt:5", grant)}
	if n.last.Header.Get("Mikan-Interaction") != "itx_X" {
		t.Error("the interaction of the item is not sent")
	}
	end()
	got = append(got, key("evt:5", folders)) // the application goes on after its answer
	if n.last.Header.Get("Mikan-Interaction") != "" {
		t.Error("the interaction of an item answered goes on")
	}
	out.items.begin(item.Event(5, ""))
	got = append(got, key("evt:5", folders), key("item:it_1", grant), key("evt:9", grant), key("upd:7", grant), key("81234", grant), key("evt:0", grant), key("item:a b", grant))
	want := []string{"evt:5:1", "evt:5:0", "evt:5:2", "evt:5:1", "item:it_1:0", "evt:9:0", "400", "400", "400", "400"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("key %d is %s, want %s", i, got[i], want[i])
		}
	}
	for i := range 2 * itemsKept {
		out.items.of("item:" + strconv.Itoa(i))
	}
	if len(out.items.known) != itemsKept || len(out.items.order) != itemsKept || out.items.known["evt:5"] == nil {
		t.Errorf("%d items are kept, in the order %d", len(out.items.known), len(out.items.order))
	}
}

func TestSizes(t *testing.T) {
	large := strings.Repeat("a", 2<<20)
	n, out := outgoingTo(t, answerOf(200, nil, large))
	if got := ask(out, "PUT", "/api/v1/addon/kv/a", large, nil); got.Code != http.StatusRequestEntityTooLarge || n.calls.Load() != 0 {
		t.Errorf("a body over the limit: %d", got.Code)
	}
	if got := ask(out, "GET", "/api/v1/addon/kv/a", "", nil); got.Body.Len() != len(large) {
		t.Errorf("%d bytes of the panel's answer", got.Body.Len())
	}
	_, err := resultOf(&runner.Item{Kind: kindPageCall}, &transport.Response{Status: 200, Body: make([]byte, contract.AnswerBodyMax+1)})
	if err == nil || !strings.HasPrefix(err.Error(), "result_too_large") {
		t.Errorf("an answer of the application over the limit: %v", err)
	}
}

func TestOperationOfAPath(t *testing.T) {
	for path, want := range map[string]string{"POST users/batch-get": "batch-get-users", "GET users/7": "get-user", "POST users/7/extend": "extend-user", "GET later": ""} {
		method, rest, _ := strings.Cut(path, " ")
		if got := operationOf(method, strings.Split(rest, "/")).ID; got != want {
			t.Errorf("%s is %q", path, got)
		}
	}
}

func TestOnlyTheLoopback(t *testing.T) {
	for _, app := range []string{"http://0.0.0.0:80", "http://10.0.0.1:80", "http://localhost:80", "http://127.0.0.1", "https://127.0.0.1:80", "127.0.0.1:80", "http://a@127.0.0.1:80", "http://127.0.0.1:80/x", ""} {
		if _, err := appAddress(app); err == nil {
			t.Errorf("--app %s is taken", app)
		}
	}
	if u, err := appAddress("http://[::1]:80/"); err != nil || u.String() != "http://[::1]:80" {
		t.Errorf("%v, %v", u, err)
	}
	for _, api := range []string{":8081", "0.0.0.0:8081", "[::]:8081", "192.168.1.2:8081", "localhost:0", "127.0.0.1"} {
		if l, err := listen(t.Context(), api); err == nil {
			_ = l.Close()
			t.Errorf("--api %s is taken", api)
		}
	}
}

func TestCommandLine(t *testing.T) {
	t.Setenv("MIKAN_BOOTSTRAP_FILE", filepath.Join(t.TempDir(), "bootstrap"))
	for _, c := range []struct {
		args []string
		code int
		want string
	}{{nil, exitFailed, "mikan: the relay works in a container"}, {[]string{"--ap"}, exitUsage, "Usage"}, {[]string{"-h"}, 0, "--app"}} {
		var stderr strings.Builder
		if code := Main(context.Background(), c.args, "", &stderr); code != c.code || !strings.Contains(stderr.String(), c.want) {
			t.Errorf("%v: %d %s", c.args, code, stderr.String())
		}
	}
}
