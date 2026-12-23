package netfetch

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
)

// The parts of a secret address come back in a page of the host's as they went out, the host in
// its one form, whatever their length one by one.
func TestShortPartsOfAnAddressAreCut(t *testing.T) {
	const zap, short = "/hooks/catch/1234567/bq3vw5c/", "/in?u=me&k=x7Yb2Qa"
	for name, tt := range map[string]struct{ address, answer, want string }{
		"Express":              {zap, "Cannot PUT " + zap, "Cannot PUT ***"},
		"no slash at the end":  {zap, "no " + strings.TrimSuffix(zap, "/") + " here", "no *** here"},
		"Spring":               {zap, `"detail":"No static resource hooks/catch/1234567/bq3vw5c."`, `"detail":"No static resource ***."`},
		"behind a prefix":      {zap, "no route catch/1234567/bq3vw5c/", "no route ***/"},
		"and with parameters":  {"/api/in/x7?k=Yb2Qa", "no route in/x7?k=Yb2Qa here", "no route *** here"},
		"with parameters":      {short, "GET " + short + "&mine=1", "GET ***&mine=1"},
		"the parameters alone": {short, `{"query":"u=me&k=x7Yb2Qa"}`, `{"query":"***"}`},
		"as it reads":          {"/a b/%D0%BA?x=y", "no /a b/к?x=y", "no ***"},
		"the host's one form":  {"/x?k=y", "https://" + apiHost + "/x?k=y", "https://***"},
	} {
		r := Request{Method: "PUT", Secrets: []string{"s"}}
		s := ref("https://API.example.com:443"+tt.address, manifest.Inject{URL: true})
		call, err := Prepare(t.Context(), &r, way{hosts: map[string]uint16{apiHost: 443}}, vault{"s": s}, signedAt)
		if err != nil {
			t.Fatal(err)
		}
		if got := string(newRedactor(call.hidden).body([]byte(tt.answer))); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

// manyCookies are count cookies, each with a value of its own.
func manyCookies(count int) string {
	var b strings.Builder
	for i := range count {
		fmt.Fprintf(&b, "; c%d=s3cr3tT0ken%d", i, i)
	}
	return b.String()
}

// A server takes a secret header apart and names the key alone: so it is cut out, and a UUID in the
// form the host keeps it in.
func TestPartsOfAHeaderAreCut(t *testing.T) {
	const key, id = "sk_live_9aX0bY1cZ2dW", "3f2504e04f8911d39a0c0305e82c3301"
	const dashed = "3F2504E0-4F89-11D3-9A0C-0305E82C3301"
	pair := base64.StdEncoding.EncodeToString([]byte("shop:" + key))
	for name, tt := range map[string]struct{ value, format, answer, want string }{
		"Bearer":           {"Bearer " + key, "", `{"error":"no such key: ` + key + `"}`, `{"error":"no such key: ***"}`},
		"Token":            {`Token access_token="` + key + `"`, "", `{"access_token":"` + key + `"}`, `{"access_token":"***"}`},
		"Basic":            {"Basic " + pair, "", pair + " is shop:" + key, "*** is shop:***"},
		"Basic, a format":  {pair, "Basic {}", "no " + key, "no ***"},
		"a cookie":         {"lang=ru; session=" + key, "", "session " + key + " is over", "session *** is over"},
		"a UUID":           {id, "", dashed, "***"},
		"with its dashes":  {dashed, "Bearer {}", id, "***"},
		"behind a scheme":  {"Bearer " + id, "", `"` + dashed + `"`, `"***"`},
		"the whole header": {"Bearer " + key, "", "Bearer " + key, "***"},
	} {
		r := Request{Method: "GET", URL: "https://" + apiHost, Secrets: []string{"s"}}
		s := ref(tt.value, manifest.Inject{Header: "Authorization", Format: tt.format})
		call, err := Prepare(t.Context(), &r, way{hosts: map[string]uint16{apiHost: 443}}, vault{"s": s}, signedAt)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := string(newRedactor(call.hidden).body([]byte(tt.answer))); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

func constant(s string) manifest.Value { return manifest.Value{Const: s} }

// Every form of inject gives this very request on the wire.
func TestInjectOnTheWire(t *testing.T) {
	json := map[string]string{"content-type": "application/json"}
	for name, tt := range map[string]struct {
		request Request
		secrets vault
		line    string
		headers []string // besides the ones of every request
		body    string
	}{
		"no secret": {
			request: Request{Method: "GET", URL: "/v1/rates?a=1&b=x y&c=%d0", Headers: map[string]string{"X-Day": "13", "Accept-Encoding": "br", "User-Agent": "mine/1"}},
			line:    "GET /v1/rates?a=1&b=x%20y&c=%d0 HTTP/1.1", headers: []string{"User-Agent: mine/1", "X-Day: 13"},
		},
		"a range, not packed": {
			request: Request{Method: "GET", URL: "/file", Headers: map[string]string{"range": "bytes=0-9"}},
			line:    "GET /file HTTP/1.1", headers: []string{"Accept-Encoding: identity", "Range: bytes=0-9"},
		},
		"header": {
			request: Request{Method: "POST", URL: "/v1/report", Headers: json, Body: `{"day":"13"}`},
			secrets: vault{"s": ref("s3cr3t+T0ken", manifest.Inject{Header: "authorization", Format: "Bearer {}"})},
			line:    "POST /v1/report HTTP/1.1", headers: []string{"Authorization: Bearer s3cr3t+T0ken", "Content-Type: application/json"}, body: `{"day":"13"}`,
		},
		"query, set": {
			request: Request{Method: "GET", URL: "/v1/x?a=1&key=mine&%6Bey=again&b=2"},
			secrets: vault{"s": ref("a/b?c&d=e f", manifest.Inject{Query: "key"})},
			line:    "GET /v1/x?a=1&key=a%2Fb%3Fc%26d%3De%20f&b=2 HTTP/1.1",
		},
		"query, added": {
			request: Request{Method: "GET", URL: ""},
			secrets: vault{"s": ref("s3cr3t+T0ken", manifest.Inject{Query: "key"})},
			line:    "GET /?key=s3cr3t%2BT0ken HTTP/1.1",
		},
		"body": {
			request: Request{Method: "PUT", URL: "/v1/x", Headers: json, Body: ` {"a": {"b":[ {} , {"n":1.50} ]}, "big":12345678901234567890}`},
			secrets: vault{"s": ref("s3cr3t\"<\\", manifest.Inject{Body: "/a/b/1/k~1~0"})},
			line:    "PUT /v1/x HTTP/1.1", headers: []string{"Content-Type: application/json"},
			body: ` {"a": {"b":[ {} , {"k/~":"s3cr3t\"<\\","n":1.50} ]}, "big":12345678901234567890}`,
		},
		"body, an empty object": {
			request: Request{Method: "POST", URL: "/v1/x", BodyBase64: []byte("{ }")},
			secrets: vault{"s": ref("s3cr3t+T0ken", manifest.Inject{Body: "/api_key"})},
			line:    "POST /v1/x HTTP/1.1", body: `{"api_key":"s3cr3t+T0ken" }`,
		},
		"basic": {
			request: Request{Method: "GET", URL: "/v1/x"},
			secrets: vault{"s": ref("s3cr3t:T0ken", manifest.Inject{Basic: &manifest.Basic{User: constant("AC1")}})},
			line:    "GET /v1/x HTTP/1.1", headers: []string{"Authorization: Basic QUMxOnMzY3IzdDpUMGtlbg=="},
		},
		"path": {
			request: Request{Method: "GET", URL: "/bot/send%2Fall/x?a=1"},
			secrets: vault{"s": ref("a/../b?c&d", manifest.Inject{Path: "/bot{}/"})},
			line:    "GET /bota%2F%2E%2E%2Fb%3Fc%26d/send%2Fall/x?a=1 HTTP/1.1",
		},
		"path, with characters out of place": {
			request: Request{Method: "GET", URL: "/x%2Fy z/send all%2Fnow"},
			secrets: vault{"s": ref("s3cr3tT0ken", manifest.Inject{Path: "/x%2Fy z{}/"})},
			line:    "GET /x%2Fy%20zs3cr3tT0ken/send%20all%2Fnow HTTP/1.1",
		},
		"path, at its end": {
			request: Request{Method: "GET", URL: "/rest/1/"},
			secrets: vault{"s": ref("s3cr3tT0ken", manifest.Inject{Path: "/rest/1/{}"})},
			line:    "GET /rest/1/s3cr3tT0ken HTTP/1.1",
		},
		"form": {
			request: Request{Method: "POST", URL: "/sms", Body: "login=me&password=mine&to=7&password=2"},
			secrets: vault{"s": ref("a/../b?c&d e", manifest.Inject{Form: "password"})},
			line:    "POST /sms HTTP/1.1", headers: []string{"Content-Type: application/x-www-form-urlencoded"},
			body: "login=me&password=a%2F..%2Fb%3Fc%26d+e&to=7",
		},
		"form, a type of its own": {
			request: Request{Method: "POST", URL: "/sms", Headers: map[string]string{"content-type": "application/x-www-form-urlencoded; charset=utf-8"}},
			secrets: vault{"s": ref("s3cr3tT0ken", manifest.Inject{Form: "p[1]"})},
			line:    "POST /sms HTTP/1.1", headers: []string{"Content-Type: application/x-www-form-urlencoded; charset=utf-8"}, body: "p%5B1%5D=s3cr3tT0ken",
		},
		"url": {
			request: Request{Method: "POST", URL: "?wait=true", Headers: json, Body: `{}`},
			secrets: vault{"s": ref("/api/webhooks/123456789/s3cr3tT0ken?v=1", manifest.Inject{URL: true})},
			line:    "POST /api/webhooks/123456789/s3cr3tT0ken?v=1&wait=true HTTP/1.1", headers: []string{"Content-Type: application/json"}, body: `{}`,
		},
		"url, a header and a parameter": {
			request: Request{Method: "GET", URL: ""},
			secrets: vault{
				"a": ref("s3cr3tT0ken", manifest.Inject{Header: "X-Key", Format: "{}"}),
				"b": ref("/hook/s3cr3tHook", manifest.Inject{URL: true}),
				"c": ref("s3cr3tParam", manifest.Inject{Query: "p"}),
			},
			line: "GET /hook/s3cr3tHook?p=s3cr3tParam HTTP/1.1", headers: []string{"X-Key: s3cr3tT0ken"},
		},
		"sigv4 over another secret": {
			request: Request{Method: "PUT", URL: "/b/a%20b$c?x-id=1&acl", Headers: map[string]string{"x-amz-acl": "private"}, Body: "hi"},
			secrets: vault{
				"a": ref("s3cr3tAccessKey", manifest.Inject{SigV4: &manifest.SigV4{Service: "s3", Region: constant("ru-central1"), KeyID: constant("YCA1")}}),
				"b": ref("s3cr3tParam", manifest.Inject{Query: "p"}),
			},
			line: "PUT /b/a%20b%24c?acl=&p=s3cr3tParam&x-id=1 HTTP/1.1",
			headers: []string{"X-Amz-Acl: private", "X-Amz-Content-Sha256: 8f434346648f6b96df89dda901c5176b10a6d83961dd3c1ac88b59b2dc327aa4", "X-Amz-Date: 20261213T102030Z",
				"Authorization: AWS4-HMAC-SHA256 Credential=YCA1/20261213/ru-central1/s3/aws4_request, SignedHeaders=host;x-amz-acl;x-amz-content-sha256;x-amz-date, Signature=*"},
			body: "hi",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t, answering(200, "", ""))
			r := tt.request
			if strings.HasPrefix(r.URL, "/") || r.URL == "" && !slices.ContainsFunc(slices.Collect(maps.Values(tt.secrets)), func(s Secret) bool { return s.Inject.URL }) {
				r.URL = h.at(apiHost, r.URL)
			}
			for name, s := range tt.secrets {
				if s.Inject.URL {
					s.Value = h.at(apiHost, s.Value)
					tt.secrets[name] = s
				}
			}
			r.Secrets = slices.Sorted(maps.Keys(tt.secrets))
			if _, _, err := h.fetch(t, &r, tt.secrets); err != nil {
				t.Fatal(err)
			}
			head, body, _ := strings.Cut(h.request(t), "\r\n\r\n")
			lines := strings.Split(head, "\r\n")
			want := append([]string{"Host: " + apiHost + ":" + strconv.Itoa(int(h.port)), "Connection: close"}, tt.headers...)
			encodings := "Accept-Encoding: gzip, deflate"
			if len(tt.secrets) > 0 {
				encodings = "Accept-Encoding: identity"
			}
			for _, line := range []string{"User-Agent: mikan-test", encodings} {
				name, _, _ := strings.Cut(line, ":")
				if !slices.ContainsFunc(want, func(s string) bool { return strings.HasPrefix(s, name) }) {
					want = append(want, line)
				}
			}
			if tt.body != "" || r.Method != "GET" {
				want = append(want, "Content-Length: "+strconv.Itoa(len(tt.body)))
			}
			slices.Sort(want)
			got := slices.Sorted(slices.Values(lines[1:]))
			for i, line := range got {
				if at := strings.Index(line, "Signature="); at >= 0 {
					got[i] = line[:at] + "Signature=*"
				}
			}
			if lines[0] != tt.line || body != tt.body || !slices.Equal(got, want) {
				t.Errorf("\n got %s\n     %q\n     %s\nwant %s\n     %q\n     %s", lines[0], got, body, tt.line, want, tt.body)
			}
		})
	}
}

// What does not fit is refused with its code and the pointer to it, and nothing goes out.
func TestPrepareRefuses(t *testing.T) {
	const value = "s3cr3t+T0ken"
	header := func(name string) manifest.Inject { return manifest.Inject{Header: name, Format: "{}"} }
	sign := func(region, key string) manifest.Inject {
		return manifest.Inject{SigV4: &manifest.SigV4{Service: "s3", Region: constant(region), KeyID: constant(key)}}
	}
	secrets := vault{
		"header": ref(value, header("X-Key")), "same": ref(value, header("x-key")), "auth": ref(value, header("Authorization")),
		"host": ref(value, header("Host")), "proxy": ref(value, header("Proxy-Authorization")), "coding": ref(value, header("Accept-Encoding")),
		"lines": ref("s3cr3t\r\nX-A: b", header("X-Key")), "short": ref("s3cr3t7", header("X-Key")), "digits": ref(" 40719385 ", header("X-Key")),
		"long": ref(strings.Repeat("x", egress.SecretValueMaxBytes+1), header("X-Key")),
		"none": {Value: value, Hosts: []string{apiHost}}, "elsewhere": {Value: value, Hosts: []string{otherHost}, Inject: &manifest.Inject{Query: "k"}},
		"hostless": {Value: value, Inject: &manifest.Inject{Query: "k"}},
		"unset":    {}, "reenter": {},
		"body": ref(value, manifest.Inject{Body: "/a/key"}), "form": ref(value, manifest.Inject{Form: "key"}),
		"basic": ref(value, manifest.Inject{Basic: &manifest.Basic{User: constant("me")}}), "colon": ref(value, manifest.Inject{Basic: &manifest.Basic{User: constant("a:b")}}),
		"nobody": ref(value, manifest.Inject{Basic: &manifest.Basic{}}),
		"path":   ref(value, manifest.Inject{Path: "/bot{}/"}), "path2": ref(value, manifest.Inject{Path: "/bot{}/"}),
		"url": ref("https://"+apiHost+"/hook/s3cr3tHook", manifest.Inject{URL: true}), "url2": ref("https://"+apiHost+"/hook/s3cr3tHook", manifest.Inject{URL: true}),
		"user": ref("https://me:pass@"+apiHost+"/hook", manifest.Inject{URL: true}), "plain": ref("http://"+apiHost+"/hook/s3cr3t", manifest.Inject{URL: true}),
		"gateway": ref("https://"+apiHost+"/send.php?login=shop&psw=40719385", manifest.Inject{URL: true}), "part": ref("bytes=100-", header("Range")),
		"pin": ref("https://"+apiHost+"/open?pin=4071", manifest.Inject{URL: true}), "scheme": ref("Bearer 40719385", manifest.Inject{Header: "Authorization"}),
		"repeats": ref(strings.Repeat("s3cr3tHook", 10), header("X-Key")),
		"blank":   ref("\t"+strings.Repeat("s", 80), manifest.Inject{Query: "key"}),
		"padded":  ref(value, manifest.Inject{Header: "X-Key", Format: "k " + strings.Repeat(`\n`, 30) + "{}"}),
		"cookies": ref("a=s3cr3tHook"+manyCookies(partsMax), header("Cookie")),
		"parts":   ref("https://"+apiHost+strings.Repeat("/s3cr3tHook", partsMax+1), manifest.Inject{URL: true}),
		"words":   ref("not an address", manifest.Inject{URL: true}), "away": ref("https://away.example.com/hook", manifest.Inject{URL: true}),
		"sign": ref(value, sign("eu", "AK")), "sign2": ref(value, sign("eu", "AK")), "noregion": ref(value, sign("", "AK")), "slash": ref(value, sign("eu", "A/K")),
	}
	base := "https://" + apiHost
	for name, tt := range map[string]struct {
		request Request
		code    addonauth.Code
		value   string
		result  egress.Code
	}{
		"http":                           {Request{URL: "http://" + apiHost + "/"}, addonauth.CodeEgressDenied, "scheme", ""},
		"a host off the list":            {Request{URL: "https://nowhere.example.com/"}, addonauth.CodeEgressDenied, "host", egress.CodeHost},
		"an IP address":                  {Request{URL: "https://127.0.0.1/"}, addonauth.CodeEgressDenied, "host", egress.CodeHost},
		"an IPv6 address":                {Request{URL: "https://[::1]/"}, addonauth.CodeEgressDenied, "host", egress.CodeHost},
		"a bare name":                    {Request{URL: "https://localhost/"}, addonauth.CodeEgressDenied, "host", egress.CodeHost},
		"a port off the list":            {Request{URL: base + ":8443/"}, addonauth.CodeEgressDenied, "port", egress.CodePort},
		"Telegram":                       {Request{URL: "https://api.telegram.org/"}, addonauth.CodeEgressDenied, "telegram", egress.CodeTelegram},
		"a url secret elsewhere":         {Request{Secrets: []string{"away"}}, addonauth.CodeEgressDenied, "host", egress.CodeHost},
		"no such secret":                 {Request{URL: base, Secrets: []string{"nothing"}}, addonauth.CodeSecretUnknown, "nothing", ""},
		"no value":                       {Request{URL: base, Secrets: []string{"unset"}}, addonauth.CodeSecretUnset, "unset", ""},
		"a value that does not decrypt":  {Request{URL: base, Secrets: []string{"reenter"}}, addonauth.CodeSecretUnset, "reenter", ""},
		"another host of the secret":     {Request{URL: base, Secrets: []string{"elsewhere"}}, addonauth.CodeSecretHostDenied, "elsewhere", ""},
		"a secret without hosts":         {Request{URL: base, Secrets: []string{"hostless"}}, addonauth.CodeSecretHostDenied, "hostless", ""},
		"a secret without a place":       {Request{URL: base, Secrets: []string{"none"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"the panel's header":             {Request{URL: base, Headers: map[string]string{"transfer-Encoding": "chunked"}}, addonauth.CodeInjectInvalid, "/headers/transfer-Encoding", ""},
		"a proxy's header":               {Request{URL: base, Headers: map[string]string{"proxy-x~y": "1"}}, addonauth.CodeInjectInvalid, "/headers/proxy-x~0y", ""},
		"the secret's header":            {Request{URL: base, Headers: map[string]string{"x-KEY": "1"}, Secrets: []string{"header"}}, addonauth.CodeInjectInvalid, "/headers/x-KEY", ""},
		"one header for two":             {Request{URL: base, Secrets: []string{"header", "same"}}, addonauth.CodeInjectInvalid, "/secrets/1", ""},
		"Host in the manifest":           {Request{URL: base, Secrets: []string{"header", "host"}}, addonauth.CodeInjectInvalid, "/secrets/1", ""},
		"Proxy-* in the manifest":        {Request{URL: base, Secrets: []string{"proxy"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"the panel's Accept-Encoding":    {Request{URL: base, Secrets: []string{"coding"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a value of two lines":           {Request{URL: base, Secrets: []string{"lines"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"digits soon gone through":       {Request{URL: base, Secrets: []string{"digits"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a gateway's password":           {Request{Secrets: []string{"gateway"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a gateway's short code":         {Request{Secrets: []string{"pin"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"digits behind a scheme":         {Request{URL: base, Secrets: []string{"scheme"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a header of many parts":         {Request{URL: base, Secrets: []string{"cookies"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a range beside another":         {Request{URL: base, Secrets: []string{"header", "part"}}, addonauth.CodeInjectInvalid, "/secrets/1", ""},
		"a value that repeats itself":    {Request{URL: base, Secrets: []string{"repeats"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"one after a blank":              {Request{URL: base, Secrets: []string{"blank"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a format that repeats itself":   {Request{URL: base, Secrets: []string{"padded"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a short value":                  {Request{URL: base, Secrets: []string{"short"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a long value":                   {Request{URL: base, Secrets: []string{"long"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"no object for the member":       {Request{URL: base, Body: `{"b":{}}`, Secrets: []string{"body"}}, addonauth.CodeInjectInvalid, "/body", ""},
		"the member is there":            {Request{URL: base, Body: `{"a":{"key":""}}`, Secrets: []string{"body"}}, addonauth.CodeInjectInvalid, "/body", ""},
		"two objects of one name":        {Request{URL: base, Body: `{"a":{},"a":{}}`, Secrets: []string{"body"}}, addonauth.CodeInjectInvalid, "/body", ""},
		"two of one name, one no object": {Request{URL: base, Body: `{"a":0,"a":{}}`, Secrets: []string{"body"}}, addonauth.CodeInjectInvalid, "/body", ""},
		"a text on the way":              {Request{URL: base, Body: `{"a":"key"}`, Secrets: []string{"body"}}, addonauth.CodeInjectInvalid, "/body", ""},
		"an array for the member":        {Request{URL: base, Body: `{"a":[1]}`, Secrets: []string{"body"}}, addonauth.CodeInjectInvalid, "/body", ""},
		"a list for a body":              {Request{URL: base, Body: `[{"a":{}}]`, Secrets: []string{"body"}}, addonauth.CodeInjectInvalid, "/body", ""},
		"no JSON":                        {Request{URL: base, Body: `{"a":{}} x`, Secrets: []string{"body"}}, addonauth.CodeInjectInvalid, "/body", ""},
		"no body":                        {Request{URL: base, Secrets: []string{"body"}}, addonauth.CodeInjectInvalid, "/body", ""},
		"a form of another type":         {Request{URL: base, Headers: map[string]string{"content-type": "text/plain"}, Secrets: []string{"form"}}, addonauth.CodeInjectInvalid, "/headers/content-type", ""},
		"a colon in the user":            {Request{URL: base, Secrets: []string{"colon"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"no user":                        {Request{URL: base, Secrets: []string{"nobody"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"Authorization beside basic":     {Request{URL: base, Headers: map[string]string{"Authorization": "x"}, Secrets: []string{"basic"}}, addonauth.CodeInjectInvalid, "/headers/Authorization", ""},
		"another path":                   {Request{URL: base + "/rob/x", Secrets: []string{"path"}}, addonauth.CodeInjectInvalid, "/url", ""},
		"a path for two":                 {Request{URL: base + "/bot/x", Secrets: []string{"path", "path2"}}, addonauth.CodeInjectInvalid, "/secrets/1", ""},
		"an address beside a url":        {Request{URL: base, Secrets: []string{"url"}}, addonauth.CodeInjectInvalid, "/url", ""},
		"a fragment beside a url":        {Request{URL: "?a=1#b", Secrets: []string{"url"}}, addonauth.CodeInjectInvalid, "/url", ""},
		"a line beside a url":            {Request{URL: "?a=1\nb", Secrets: []string{"url"}}, addonauth.CodeInjectInvalid, "/url", ""},
		"two urls":                       {Request{Secrets: []string{"url", "url2"}}, addonauth.CodeInjectInvalid, "/secrets/1", ""},
		"a user in a url secret":         {Request{Secrets: []string{"user"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a url secret of http":           {Request{Secrets: []string{"plain"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a url secret of words":          {Request{Secrets: []string{"words"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a url secret of many parts":     {Request{Secrets: []string{"parts"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"two signatures":                 {Request{URL: base, Secrets: []string{"sign", "sign2"}}, addonauth.CodeInjectInvalid, "/secrets/1", ""},
		"a signature and a header":       {Request{URL: base, Secrets: []string{"sign", "auth"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"the signature's date":           {Request{URL: base, Headers: map[string]string{"X-Amz-Date": "x"}, Secrets: []string{"sign"}}, addonauth.CodeInjectInvalid, "/headers/X-Amz-Date", ""},
		"no region":                      {Request{URL: base, Secrets: []string{"noregion"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
		"a slash in the key id":          {Request{URL: base, Secrets: []string{"slash"}}, addonauth.CodeInjectInvalid, "/secrets/0", ""},
	} {
		tt.request.Method = "POST"
		_, err := Prepare(t.Context(), &tt.request, way{hosts: map[string]uint16{apiHost: 443, otherHost: 443, "api.telegram.org": 443}}, secrets, signedAt)
		if err == nil {
			t.Errorf("%s: no refusal", name)
			continue
		}
		var e *Error
		if !errors.As(err, &e) || e.Code != tt.code || e.Value != tt.value || e.Result != tt.result {
			t.Errorf("%s: %#v (%v), want %s %q %q", name, e, err, tt.code, tt.value, tt.result)
		}
		if strings.Contains(err.Error(), "example") || strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("%s: the error says too much: %v", name, err)
		}
	}
}

// A request that is not of the contract's form is refused before any secret is opened.
func TestPrepareChecksTheForm(t *testing.T) {
	many := []string{"a", "b", "c", "d", "e"}
	for name, tt := range map[string]struct {
		request Request
		field   string
		code    string
	}{
		"no method":          {Request{URL: "https://" + apiHost}, "method", FieldEnum},
		"TRACE":              {Request{Method: "TRACE", URL: "https://" + apiHost}, "method", FieldEnum},
		"CONNECT":            {Request{Method: "CONNECT", URL: "https://" + apiHost}, "method", FieldEnum},
		"small letters":      {Request{Method: "get", URL: "https://" + apiHost}, "method", FieldEnum},
		"no address":         {Request{Method: "GET"}, "url", FieldURL},
		"a path":             {Request{Method: "GET", URL: "/v1"}, "url", FieldURL},
		"no host":            {Request{Method: "GET", URL: "https:///v1"}, "url", FieldURL},
		"a user":             {Request{Method: "GET", URL: "https://me:pass@" + apiHost}, "url", FieldURL},
		"a fragment":         {Request{Method: "GET", URL: "https://" + apiHost + "/?q=a#b"}, "url", FieldURL},
		"port 0":             {Request{Method: "GET", URL: "https://" + apiHost + ":0/"}, "url", FieldURL},
		"port 65536":         {Request{Method: "GET", URL: "https://" + apiHost + ":65536/"}, "url", FieldURL},
		"a line in it":       {Request{Method: "GET", URL: "https://" + apiHost + "/\r\nHost: x"}, "url", FieldURL},
		"two bodies":         {Request{Method: "POST", URL: "https://" + apiHost, Body: "a", BodyBase64: []byte("b")}, "body_base64", FieldConflict},
		"five secrets":       {Request{Method: "GET", URL: "https://" + apiHost, Secrets: many}, "secrets", FieldTooMany},
		"a secret twice":     {Request{Method: "GET", URL: "https://" + apiHost, Secrets: []string{"a", "a"}}, "secrets", FieldDuplicate},
		"no time":            {Request{Method: "GET", URL: "https://" + apiHost, TimeoutMS: -1}, "timeout_ms", FieldRange},
		"too much time":      {Request{Method: "GET", URL: "https://" + apiHost, TimeoutMS: 30001}, "timeout_ms", FieldRange},
		"time past an int64": {Request{Method: "GET", URL: "https://" + apiHost, TimeoutMS: 1 << 62}, "timeout_ms", FieldRange},
		"a bad header":       {Request{Method: "GET", URL: "https://" + apiHost, Headers: map[string]string{"a b": "c"}}, "headers", FieldName},
		"a header of lines":  {Request{Method: "GET", URL: "https://" + apiHost, Headers: map[string]string{"a": "b\r\nc: d"}}, "headers", FieldValue},
		"a header twice":     {Request{Method: "GET", URL: "https://" + apiHost, Headers: map[string]string{"x-a": "b", "X-A": "c"}}, "headers", FieldDuplicate},
	} {
		_, err := Prepare(t.Context(), &tt.request, way{hosts: map[string]uint16{apiHost: 443}}, unopened{t}, signedAt)
		var e *FieldError
		if !errors.As(err, &e) || e.Field != tt.field || e.Code != tt.code {
			t.Errorf("%s: %v, want %s %s", name, err, tt.field, tt.code)
		}
	}
}

// unopened fails the test when a secret is asked for.
type unopened struct{ t *testing.T }

func (u unopened) Open(context.Context, []string) ([]Secret, error) {
	u.t.Error("a secret was opened")
	return nil, errors.New("unopened")
}

// What a secrets store says of itself, a database that is down, comes back as it is.
func TestPrepareKeepsTheStoresError(t *testing.T) {
	down := errors.New("the database is down")
	_, err := Prepare(t.Context(), &Request{Method: "GET", URL: "https://" + apiHost, Secrets: []string{"a"}}, way{}, failing{down}, signedAt)
	if !errors.Is(err, down) {
		t.Error(err)
	}
}

type failing struct{ err error }

func (f failing) Open(context.Context, []string) ([]Secret, error) { return nil, f.err }

// The parts of a secret address are cut out as they are written and as they read, short ones left,
// and then what goes out in the request line.
func TestAddressParts(t *testing.T) {
	d := &draft{url: &url.URL{Host: apiHost}}
	got, err := d.addressParts("https://" + apiHost + "/services/T0/a%2Fb%2Fc d%20e-f/webhooks?k=s3cr3t+T0ken&barewordtoken&x=1&y=%D0%BA%D0%BB%D1%8E%D1%87")
	want := []string{"services", "a%2Fb%2Fc%20d%20e-f", "a/b/c d e-f", "webhooks", "s3cr3t+T0ken", "s3cr3t T0ken", "barewordtoken", "%D0%BA%D0%BB%D1%8E%D1%87"}
	const target, plain = "/services/T0/a%2Fb%2Fc%20d%20e-f/webhooks", "/services/T0/a/b/c d e-f/webhooks"
	const query, plainQuery = "k=s3cr3t+T0ken&barewordtoken&x=1&y=%D0%BA%D0%BB%D1%8E%D1%87", "k=s3cr3t T0ken&barewordtoken&x=1&y=ключ"
	want = append(want, target+"?"+query, plain+"?"+plainQuery, query, plainQuery, target, plain, apiHost+target+"?"+query, apiHost+plain+"?"+plainQuery,
		target[1:], plain[1:], "T0/a%2Fb%2Fc%20d%20e-f/webhooks", "T0/a/b/c d e-f/webhooks", "a%2Fb%2Fc%20d%20e-f/webhooks", "a/b/c d e-f/webhooks", "webhooks")
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
}
