package netfetch

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
)

var bearer = manifest.Inject{Header: "Authorization", Format: "Bearer {}"}

func packed(t testing.TB, encoding string, body []byte) string {
	t.Helper()
	var b bytes.Buffer
	var w io.WriteCloser
	switch encoding {
	case "gzip":
		w = gzip.NewWriter(&b)
	case "zlib":
		w = zlib.NewWriter(&b)
	default:
		w, _ = flate.NewWriter(&b, flate.DefaultCompression)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// A redirect is the answer, with the secret or without one, and the place it leads to hears
// nothing.
func TestRedirectIsTheAnswer(t *testing.T) {
	other := newHost(t, answering(200, "", ""))
	for _, status := range []int{301, 302, 303, 307, 308} {
		to := "https://" + otherHost + ":" + strconv.Itoa(int(other.port)) + "/?next=" + url.QueryEscape(token)
		h := newHost(t, answering(status, "Location: "+to+"\r\nRefresh: 0; url=/?k="+token, "moved"))
		r := &Request{Method: "POST", URL: h.at(apiHost, "/"), Body: "x", Secrets: []string{"s"}}
		got, _, err := h.fetch(t, r, vault{"s": ref(token, bearer)})
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != status || got.Headers["Location"][0] != strings.Replace(to, url.QueryEscape(token), "***", 1) || got.Headers["Refresh"][0] != "0; url=/?k=***" {
			t.Errorf("%d with a secret: %+v", status, got)
		}
		r.Secrets = nil
		if got, _, err = h.fetch(t, r, nil); err != nil || got.Status != status || got.Headers["Location"][0] != to {
			t.Errorf("%d without one: %+v, %v", status, got, err)
		}
	}
	other.gotNothing(t)
	// A place no address can be read from is no failure either.
	h := newHost(t, answering(302, "Location: http://[::1/%zz", ""))
	if got, _, err := h.fetch(t, &Request{Method: "GET", URL: h.at(apiHost, "/")}, nil); err != nil || got.Status != 302 {
		t.Errorf("a broken Location: %+v, %v", got, err)
	}
}

// Whatever a host gives back of the request, in its own words or packed, the addon does not see
// the secret; the host's status is no failure.
func TestEchoIsCut(t *testing.T) {
	const hook = "https://" + apiHost + "/api/webhooks/1234567890/s3cr3t-hook_T0ken"
	for name, tt := range map[string]struct {
		secret  Secret
		headers string
		body    string
		want    string
	}{
		"in an error":            {ref(token, bearer), "Content-Type: text/plain", "no such key: Bearer " + token, "no such key: Bearer ***"},
		"Basic":                  {ref(token, manifest.Inject{Basic: &manifest.Basic{User: constant("me")}}), "", `{"authorization":"Basic ` + base64.StdEncoding.EncodeToString([]byte("me:"+token)) + `"}`, `{"authorization":"Basic ***"}`},
		"gzip":                   {ref(token, bearer), "Content-Encoding: gzip", packed(t, "gzip", []byte("<"+token+">")), "<***>"},
		"deflate":                {ref(token, bearer), "Content-Encoding: Deflate", packed(t, "zlib", []byte("<"+token+">")), "<***>"},
		"deflate without zlib":   {ref(token, bearer), "Content-Encoding: deflate", packed(t, "", []byte("<"+token+">")), "<***>"},
		"a token of a url":       {ref(hook, manifest.Inject{URL: true}), "Content-Type: application/json", `{"id":1234567890,"token":"s3cr3t-hook_T0ken","url":"` + strings.ReplaceAll(hook, "/", `\/`) + `"}`, `{"id":"***","token":"***","url":"***"}`},
		"a blank before it":      {ref(" "+token, bearer), "", `{"key":"` + token + `"}`, `{"key":"***"}`},
		"a tab behind it":        {ref(token+"\t", manifest.Inject{Header: "X-Key"}), "", `{"key":"` + token + `"}`, `{"key":"***"}`},
		"PHP":                    {ref(token, manifest.Inject{Query: "k"}), "", `{"k":"` + strings.ReplaceAll(token, "/", `\/`) + `"}`, `{"k":"***"}`},
		"the parameter as it is": {ref(token, manifest.Inject{Query: "k"}), "", "GET /?k=" + percent(token), "GET /?k=***"},
	} {
		h := newHost(t, answering(400, tt.headers, tt.body))
		r := &Request{Method: "GET", URL: h.at(apiHost, "/"), Headers: map[string]string{"Accept-Encoding": "br, zstd"}, Secrets: []string{"s"}}
		if tt.secret.Inject.URL {
			r.URL, tt.secret.Value = "", strings.Replace(hook, apiHost, apiHost+":"+strconv.Itoa(int(h.port)), 1)
		}
		got, _, err := h.fetch(t, r, vault{"s": tt.secret})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Status != 400 || got.Body == nil || *got.Body != tt.want && name != "a token of a url" {
			t.Errorf("%s: %d %v, want %s", name, got.Status, *got.Body, tt.want)
		}
		if name == "a token of a url" && (strings.Contains(*got.Body, "hook_T0ken") || !strings.Contains(*got.Body, `"token":"***"`) || !strings.Contains(*got.Body, `"id":"***"`)) {
			t.Errorf("%s: %s", name, *got.Body)
		}
		if _, still := got.Headers["Content-Encoding"]; still || got.Headers["Content-Length"] != nil {
			t.Errorf("%s: the headers speak of another body: %v", name, got.Headers)
		}
		if raw := h.request(t); strings.Contains(raw, "br") && strings.Contains(raw, "zstd") {
			t.Errorf("%s: the addon's Accept-Encoding went out: %s", name, raw)
		}
	}
}

// A body the panel cannot unpack is the addon's as it is, unless a secret might be in it.
func TestPackedOtherwise(t *testing.T) {
	for _, encoding := range []string{"br", "zstd", "gzip, gzip", "gzip, br", "compress"} {
		h := newHost(t, answering(200, "Content-Encoding: "+encoding, "\x8b\x00\x80 raw"))
		r := &Request{Method: "GET", URL: h.at(apiHost, "/")}
		got, _, err := h.fetch(t, r, nil)
		if err != nil || got.Body != nil || string(got.BodyBase64) != "\x8b\x00\x80 raw" || got.Headers["Content-Encoding"][0] != encoding {
			t.Errorf("%s without a secret: %+v, %v", encoding, got, err)
		}
		r.Secrets = []string{"s"}
		if _, _, err := h.fetch(t, r, vault{"s": ref(token, bearer)}); !reflect.DeepEqual(refusal(t, err), &Error{Code: addonauth.CodeFetchFailed, Value: "encoding", Result: egress.CodeEncoding, Host: apiHost, Port: h.port}) {
			t.Errorf("%s with one: %v", encoding, err)
		}
	}
	for name, body := range map[string]string{"no gzip": "plain", "cut short": packed(t, "gzip", []byte(token))[:20]} {
		h := newHost(t, answering(200, "Content-Encoding: gzip", body))
		if _, _, err := h.fetch(t, &Request{Method: "GET", URL: h.at(apiHost, "/")}, nil); refusal(t, err).Value != "encoding" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// No body has no packing to undo.
	h := newHost(t, answering(200, "Content-Encoding: br", ""))
	if got, _, err := h.fetch(t, &Request{Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"s"}}, vault{"s": ref(token, bearer)}); err != nil || *got.Body != "" {
		t.Errorf("an empty body: %+v, %v", got, err)
	}
}

// The addon learns to a byte what a request took of its budget. A host that packs its page though the
// panel asked it not to costs what the page is unpacked, and one that does not unpack the most there is:
// the length on the wire would tell what the secret on the page has in common with the addon's text.
func TestPackedLengthStaysHidden(t *testing.T) {
	page := strings.Repeat("k="+token+" ", 200)
	stored := "\x00" + "\x00\x00\xff\xff" // an empty block of deflate, which unpacks to nothing
	sized := func(length string) func(string) string {
		return func(string) string {
			return "HTTP/1.1 200 x\r\nContent-Encoding: gzip\r\nContent-Length: " + length + "\r\n\r\n"
		}
	}
	for name, tt := range map[string]struct {
		method        string
		short, longer func(string) string
		code          egress.Code
		answer        int
	}{
		"unpacked": {"GET", answering(200, "Content-Encoding: deflate", packed(t, "", []byte(page))),
			answering(200, "Content-Encoding: deflate", strings.Repeat(stored, 500)+packed(t, "", []byte(page))), "", len(page)},
		"packed otherwise": {"GET", answering(200, "Content-Encoding: br", "x"), answering(200, "Content-Encoding: br", page), egress.CodeEncoding, egress.FetchResponseMaxBytes},
		"broken":           {"GET", answering(200, "Content-Encoding: gzip", "x"), answering(200, "Content-Encoding: gzip", page), egress.CodeEncoding, egress.FetchResponseMaxBytes},
		"HEAD":             {"HEAD", sized("999"), sized("1000"), "", 0},
	} {
		down := func(answer func(string) string) int64 {
			h := newHost(t, answer)
			_, traffic, err := h.fetch(t, &Request{Method: tt.method, URL: h.at(apiHost, "/"), Secrets: []string{"s"}}, vault{"s": ref(token, bearer)})
			if resultOf(err) != tt.code || tt.code == "" && err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			return traffic.Down
		}
		if short, longer := down(tt.short), down(tt.longer); short != longer || short <= int64(tt.answer) || short > int64(tt.answer)+8<<10 {
			t.Errorf("%s: %d and %d bytes for an answer of %d", name, short, longer, tt.answer)
		}
	}
}

// 1 MiB is an answer and a byte more is none, counted once unpacked; a packed stream without an
// end comes to nothing.
func TestAnswerLimit(t *testing.T) {
	noise := make([]byte, egress.FetchResponseMaxBytes+1)
	source := rand.NewChaCha8([32]byte{1})
	_, _ = source.Read(noise)
	full := noise[:egress.FetchResponseMaxBytes]
	empty := strings.Repeat("\x00\x00\x00\xff\xff", 1<<18) // stored blocks of no bytes
	for name, tt := range map[string]struct {
		headers, body string
		code          egress.Code
	}{
		"at the limit":           {"", string(full), egress.CodeOK},
		"at the limit, packed":   {"Content-Encoding: gzip", packed(t, "gzip", full), egress.CodeOK},
		"over it":                {"", string(noise), egress.CodeTooLarge},
		"over it, packed":        {"Content-Encoding: gzip", packed(t, "gzip", noise), egress.CodeTooLarge},
		"a bomb":                 {"Content-Encoding: gzip", packed(t, "gzip", make([]byte, 64<<20)), egress.CodeTooLarge},
		"a stream of empty ones": {"Content-Encoding: deflate", empty, egress.CodeTooLarge},
	} {
		h := newHost(t, answering(200, tt.headers, tt.body))
		got, traffic, err := h.fetch(t, &Request{Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"s"}}, vault{"s": ref(token, bearer)})
		if tt.code == egress.CodeOK {
			if err != nil || !bytes.Equal(got.BodyBase64, full) || traffic.Down < int64(len(full)) {
				t.Errorf("%s: %v, %d bytes", name, err, traffic.Down)
			}
		} else if e := refusal(t, err); e.Value != string(tt.code) || e.Result != tt.code || traffic.Down > 2<<20 {
			t.Errorf("%s: %v, %d bytes", name, err, traffic.Down)
		}
	}
}

// What goes wrong on the way is a code: neither the error nor the log has the address, the secret
// in it or what the host said.
func TestFailuresAreCodes(t *testing.T) {
	var logged bytes.Buffer
	structured, plainly := slog.Default(), log.Writer()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	log.SetOutput(&logged)
	t.Cleanup(func() { slog.SetDefault(structured); log.SetOutput(plainly) })

	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	plainPort := netip.MustParseAddrPort(plain.Listener.Addr().String()).Port()
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gonePort := netip.MustParseAddrPort(gone.Addr().String()).Port()
	gone.Close()
	silent := newHost(t, func(string) string { time.Sleep(3 * time.Second); return "" })
	slow := newHost(t, func(string) string { return "HTTP/1.1 200 x\r\nContent-Length: 100\r\n\r\n" + token })
	hangsUp := newHost(t, func(string) string { return "" })
	babbles := newHost(t, func(string) string { return token + "\r\n\r\n" })
	switches := newHost(t, func(string) string {
		return "HTTP/1.1 101 x\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n" + token
	})
	if _, err := x509.SystemCertPool(); err != nil { // read once in a process, for longer than a request here may take
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		host  string
		port  uint16
		roots *host
		dial  bool
		code  addonauth.Code
		want  egress.Code
	}{
		"no such name":             {"nowhere.example.com", 443, silent, true, addonauth.CodeFetchFailed, egress.CodeDNS},
		"nobody listens":           {apiHost, gonePort, silent, true, addonauth.CodeFetchFailed, egress.CodeConnect},
		"no TLS":                   {apiHost, plainPort, silent, true, addonauth.CodeFetchFailed, egress.CodeTLS},
		"another name's":           {"api.example.net", silent.port, silent, true, addonauth.CodeFetchFailed, egress.CodeTLS},
		"nobody's certificate":     {apiHost, silent.port, nil, true, addonauth.CodeFetchFailed, egress.CodeTLS},
		"no answer in time":        {apiHost, silent.port, silent, true, addonauth.CodeFetchTimeout, egress.CodeTimeout},
		"a body cut short":         {apiHost, slow.port, slow, true, addonauth.CodeFetchFailed, egress.CodeConnect},
		"the host hangs up":        {apiHost, hangsUp.port, hangsUp, true, addonauth.CodeFetchFailed, egress.CodeConnect},
		"no HTTP":                  {apiHost, babbles.port, babbles, true, addonauth.CodeFetchFailed, egress.CodeConnect},
		"another protocol":         {apiHost, switches.port, switches, true, addonauth.CodeFetchFailed, egress.CodeConnect},
		"a name of a closed place": {apiHost, silent.port, silent, false, addonauth.CodeEgressDenied, egress.CodeAddress},
	} {
		resolve(t, apiHost, "api.example.net")
		r := &Request{Method: "GET", URL: "https://" + tt.host + ":" + strconv.Itoa(int(tt.port)) + "/", Secrets: []string{"s"}, TimeoutMS: 700}
		s := ref(token, manifest.Inject{Query: "k"})
		s.Hosts = []string{tt.host}
		call, err := Prepare(t.Context(), r, way{map[string]uint16{tt.host: tt.port}, tt.dial}, vault{"s": s}, signedAt)
		if err != nil {
			t.Fatal(err)
		}
		c := new(Client)
		if tt.roots != nil {
			c.Roots = tt.roots.roots
		}
		_, _, err = c.Do(t.Context(), testIID, call)
		value := string(tt.want)
		if tt.want == egress.CodeTimeout {
			value = ""
		}
		if e := refusal(t, err); !reflect.DeepEqual(e, &Error{Code: tt.code, Value: value, Result: tt.want, Host: tt.host, Port: tt.port}) {
			t.Errorf("%s: %+v", name, e)
		}
		if said := err.Error() + logged.String(); strings.Contains(said, "example") || strings.Contains(said, "s3cr3t") || errors.Unwrap(err) != nil {
			t.Errorf("%s: too much is said: %s", name, said)
		}
	}
}

// The policy of the panel refuses the address a name leads to, and no DNS query is made for a
// name that is not on the list.
func TestAddressIsJudgedAtTheDial(t *testing.T) {
	h := newHost(t, answering(200, "", ""))
	asked := resolve(t, apiHost)
	call, err := Prepare(t.Context(), &Request{Method: "GET", URL: h.at(apiHost, "/")}, way{hosts: map[string]uint16{apiHost: h.port}}, nil, signedAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := (&Client{Roots: h.roots}).Do(t.Context(), testIID, call); refusal(t, err).Value != "address" || asked.Load() == 0 {
		t.Errorf("%v after %d queries", err, asked.Load())
	}
	h.gotNothing(t)
	asked = resolve(t, apiHost, otherHost)
	if _, err := Prepare(t.Context(), &Request{Method: "GET", URL: h.at(otherHost, "/")}, way{hosts: map[string]uint16{apiHost: h.port}, loopback: true}, nil, signedAt); refusal(t, err).Value != "host" || asked.Load() != 0 {
		t.Errorf("%v after %d queries", err, asked.Load())
	}
}

// An installation suspended while its request is on the way: the call ends at once with the
// caller's word for it.
func TestCancelled(t *testing.T) {
	h := newHost(t, func(string) string { time.Sleep(5 * time.Second); return "" })
	resolve(t, apiHost)
	call, err := Prepare(t.Context(), &Request{Method: "GET", URL: h.at(apiHost, "/")}, way{map[string]uint16{apiHost: h.port}, true}, nil, signedAt)
	if err != nil {
		t.Fatal(err)
	}
	suspended := errors.New("suspended")
	ctx, cancel := context.WithCancelCause(t.Context())
	go func() { <-h.seen; cancel(suspended) }()
	start := time.Now()
	if _, _, err := (&Client{Roots: h.roots}).Do(ctx, testIID, call); !errors.Is(err, suspended) || time.Since(start) > time.Second {
		t.Errorf("%v after %s", err, time.Since(start))
	}
}

// Nothing of a call outlives it: a host that takes the connection and says no word of TLS holds
// neither one whose time is up nor one of an installation suspended meanwhile.
func TestNothingOutlivesTheCall(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	came, gone := make(chan struct{}, 1), make(chan struct{}, 1)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			came <- struct{}{}
			_, _ = io.Copy(io.Discard, conn) // until the panel hangs up
			conn.Close()
			gone <- struct{}{}
		}
	}()
	resolve(t, apiHost)
	port := netip.MustParseAddrPort(l.Addr().String()).Port()
	suspended := errors.New("suspended")
	for name, tt := range map[string]struct {
		timeoutMS int64
		suspend   bool
	}{"its time is up": {300, false}, "suspended": {0, true}} {
		r := &Request{Method: "GET", URL: "https://" + apiHost + ":" + strconv.Itoa(int(port)) + "/", TimeoutMS: tt.timeoutMS}
		call, err := Prepare(t.Context(), r, way{map[string]uint16{apiHost: port}, true}, nil, signedAt)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancelCause(t.Context())
		if tt.suspend {
			go func() { <-came; cancel(suspended) }()
		}
		_, _, err = new(Client).Do(ctx, testIID, call)
		cancel(nil)
		if tt.suspend != errors.Is(err, suspended) || err == nil {
			t.Errorf("%s: %v", name, err)
		}
		select {
		case <-gone:
		case <-time.After(time.Second):
			t.Fatalf("%s: the connection is still open", name)
		}
		if !tt.suspend {
			<-came
		}
	}
}

// An installation has one search at a time, and its others wait without a place that somebody else
// could have; what ends leaves nothing behind.
func TestSearchesOfOneInstallation(t *testing.T) {
	q := newQueue(2)
	short := func() context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		t.Cleanup(cancel)
		return ctx
	}
	leave, err := q.enter(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.enter(short(), "a"); err == nil {
		t.Error("two searches of one installation")
	}
	other, err := q.enter(short(), "b")
	if err != nil {
		t.Fatalf("another one waits for it: %v", err)
	}
	if _, err := q.enter(short(), "c"); err == nil {
		t.Error("three searches on two places")
	}
	leave()
	if leave, err = q.enter(short(), "a"); err != nil {
		t.Fatalf("its next search: %v", err)
	}
	leave()
	other()
	if len(q.installs) != 0 || len(q.places) != 0 {
		t.Errorf("%d installations and %d places are kept", len(q.installs), len(q.places))
	}
}

// The searches of the whole panel are few at once: an answer waits for its turn as long as its
// request may take, and an installation suspended meanwhile gets none.
func TestSearchesTakeTurns(t *testing.T) {
	places := cap(searches.places)
	for range places {
		searches.places <- struct{}{}
	}
	t.Cleanup(func() {
		for range places {
			<-searches.places
		}
	})
	if most := max(1, runtime.GOMAXPROCS(0)/2); places > most || places > searchesMax {
		t.Errorf("%d searches at once", places)
	}
	h := newHost(t, answering(200, "", token))
	r := &Request{Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"s"}, TimeoutMS: 300}
	if _, _, err := h.fetch(t, r, vault{"s": ref(token, bearer)}); refusal(t, err).Code != addonauth.CodeFetchTimeout {
		t.Errorf("no turn in time: %v", err)
	}
	call, err := Prepare(t.Context(), r, way{map[string]uint16{apiHost: h.port}, true}, vault{"s": ref(token, bearer)}, signedAt)
	if err != nil {
		t.Fatal(err)
	}
	suspended := errors.New("suspended")
	ctx, cancel := context.WithCancelCause(t.Context())
	h.request(t) // the one above
	go func() { <-h.seen; cancel(suspended) }()
	if _, _, err := (&Client{Roots: h.roots}).Do(ctx, testIID, call); !errors.Is(err, suspended) {
		t.Errorf("suspended while it waited: %v", err)
	}
	r.Secrets = nil
	if _, _, err := h.fetch(t, r, nil); err != nil {
		t.Errorf("nothing to search for: %v", err)
	}
}

// Answers without a body, with one of bytes, and the traffic of a call.
func TestAnswer(t *testing.T) {
	long := strings.Repeat("0123456789", 500)
	for name, tt := range map[string]struct {
		method, headers, body string
		status                int
		text                  *string
		bytes                 []byte
	}{
		"a text":        {"GET", "", "привет", 200, new("привет"), nil},
		"bytes":         {"GET", "", "\xff\x00", 200, nil, []byte("\xff\x00")},
		"HEAD":          {"HEAD", "Content-Encoding: br", long, 200, new(""), nil},
		"no content":    {"DELETE", "", "", 204, new(""), nil},
		"a server down": {"PATCH", "", "down", 503, new("down"), nil},
	} {
		h := newHost(t, func(string) string {
			reply := answering(tt.status, tt.headers, tt.body)("")
			if tt.method == "HEAD" {
				reply = strings.TrimSuffix(reply, tt.body)
			}
			return reply
		})
		r := &Request{Method: tt.method, URL: h.at(apiHost, "/"), Secrets: []string{"s"}}
		if tt.method != "HEAD" {
			r.Body = long
		}
		got, traffic, err := h.fetch(t, r, vault{"s": ref(token, bearer)})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Status != tt.status || !reflect.DeepEqual(got.Body, tt.text) || !bytes.Equal(got.BodyBase64, tt.bytes) {
			t.Errorf("%s: %+v", name, got)
		}
		if tt.method == "HEAD" {
			if got.Headers["Content-Length"] != nil || got.Headers["Content-Encoding"] != nil {
				t.Errorf("%s: the length of a packed page with a secret on it: %v", name, got.Headers)
			}
			r.Secrets = nil
			if got, _, err := h.fetch(t, r, nil); err != nil || got.Headers["Content-Length"][0] != strconv.Itoa(len(long)) {
				t.Errorf("%s without a secret: %+v, %v", name, got, err)
			}
		}
		if traffic.Up < int64(len(r.Body)) || traffic.Up > int64(len(r.Body))+4096 || traffic.Down < int64(len("HTTP/1.1 200 x")) {
			t.Errorf("%s: %+v", name, traffic)
		}
	}
}

// Size is the request as it goes into TLS, but for the few headers the client adds.
func TestSize(t *testing.T) {
	h := newHost(t, answering(200, "", ""))
	r := &Request{Method: "POST", URL: h.at(apiHost, "/v1/x?a=1"), Headers: map[string]string{"X-A": "b"}, Body: strings.Repeat("x", 1000), Secrets: []string{"s"}}
	call, err := Prepare(t.Context(), r, way{map[string]uint16{apiHost: h.port}, true}, vault{"s": ref(token, bearer)}, signedAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.fetch(t, r, vault{"s": ref(token, bearer)}); err != nil {
		t.Fatal(err)
	}
	if wire := int64(len(h.request(t))); call.Size() > wire || call.Size() < wire-150 {
		t.Errorf("%d of %d", call.Size(), wire)
	}
	if !call.WithSecret || call.Host != apiHost || call.Port != h.port {
		t.Errorf("%+v", call)
	}
}
