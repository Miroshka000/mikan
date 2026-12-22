package proxy

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"mikan/internal/egress"
)

// What a client sends is read as one request for a tunnel, and what follows it stays the
// tunnel's.
func TestReadRequest(t *testing.T) {
	head := func(line string, headers ...string) string {
		return line + "\r\n" + strings.Join(append(headers, "", ""), "\r\n")
	}
	tunnel := func(host string, port int) request { return request{tunnel: true, host: host, port: port} }
	for name, c := range map[string]struct {
		sent string
		want request
		bad  badRequest // 0: none
	}{
		"as Go asks":           {head("CONNECT api.acme.dev:443 HTTP/1.1", "Host: api.acme.dev:443", "User-Agent: Go-http-client/1.1"), tunnel("api.acme.dev", 443), 0},
		"HTTP/1.0, no headers": {head("CONNECT api.acme.dev:443 HTTP/1.0"), tunnel("api.acme.dev", 443), 0},
		"line ends of LF":      {"CONNECT api.acme.dev:443 HTTP/1.1\nHost: a\n\n", tunnel("api.acme.dev", 443), 0},
		"another port":         {head("CONNECT mail.acme.dev:465 HTTP/1.1"), tunnel("mail.acme.dev", 465), 0},
		// The Host header says nothing: what is asked for stands in the first line.
		"another Host":          {head("CONNECT api.acme.dev:443 HTTP/1.1", "Host: evil.example:80"), tunnel("api.acme.dev", 443), 0},
		"credentials":           {head("CONNECT api.acme.dev:443 HTTP/1.1", "Proxy-Authorization: Basic YTpi"), tunnel("api.acme.dev", 443), 0},
		"a length of a body":    {head("CONNECT api.acme.dev:443 HTTP/1.1", "Content-Length: 0"), tunnel("api.acme.dev", 443), 0},
		"the head at its limit": {connectOf(egress.ConnectMaxBytes), tunnel("api.acme.dev", 443), 0},

		// These are requests like any other, for what is no name of the list: Policy.Allow tells.
		"an address":          {head("CONNECT 10.0.0.1:443 HTTP/1.1"), tunnel("10.0.0.1", 443), 0},
		"an IPv6 address":     {head("CONNECT [::1]:443 HTTP/1.1"), tunnel("::1", 443), 0},
		"a user":              {head("CONNECT user@api.acme.dev:443 HTTP/1.1"), tunnel("user@api.acme.dev", 443), 0},
		"no host":             {head("CONNECT :443 HTTP/1.1"), tunnel("", 443), 0},
		"a name of one label": {head("CONNECT localhost:443 HTTP/1.1"), tunnel("localhost", 443), 0},

		"a plain request":     {head("GET http://api.acme.dev/v1 HTTP/1.1", "Host: api.acme.dev"), request{}, 0},
		"POST with a body":    {head("POST http://api.acme.dev/ HTTP/1.1", "Content-Length: 3") + "abc", request{}, 0},
		"connect":             {head("connect api.acme.dev:443 HTTP/1.1"), request{}, 0},
		"HTTP/2 from the off": {"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n", request{}, 0},

		"no port":              {head("CONNECT api.acme.dev HTTP/1.1"), request{}, http.StatusBadRequest},
		"an empty port":        {head("CONNECT api.acme.dev: HTTP/1.1"), request{}, http.StatusBadRequest},
		"port 0":               {head("CONNECT api.acme.dev:0 HTTP/1.1"), request{}, http.StatusBadRequest},
		"port 65536":           {head("CONNECT api.acme.dev:65536 HTTP/1.1"), request{}, http.StatusBadRequest},
		"a port with a sign":   {head("CONNECT api.acme.dev:+443 HTTP/1.1"), request{}, http.StatusBadRequest},
		"a port by its name":   {head("CONNECT api.acme.dev:https HTTP/1.1"), request{}, http.StatusBadRequest},
		"a URL":                {head("CONNECT https://api.acme.dev:443/ HTTP/1.1"), request{}, http.StatusBadRequest},
		"a path":               {head("CONNECT /rpc HTTP/1.1"), request{}, http.StatusBadRequest},
		"a path behind it":     {head("CONNECT api.acme.dev:443/x HTTP/1.1"), request{}, http.StatusBadRequest},
		"two ports":            {head("CONNECT api.acme.dev:443:80 HTTP/1.1"), request{}, http.StatusBadRequest},
		"a bare IPv6 address":  {head("CONNECT ::1:443 HTTP/1.1"), request{}, http.StatusBadRequest},
		"no version":           {head("CONNECT api.acme.dev:443"), request{}, http.StatusBadRequest},
		"a space in the name":  {head("CONNECT api .acme.dev:443 HTTP/1.1"), request{}, http.StatusBadRequest},
		"a header of no form":  {head("CONNECT api.acme.dev:443 HTTP/1.1", "no colon"), request{}, http.StatusBadRequest},
		"an empty first line":  {"\r\n" + head("CONNECT api.acme.dev:443 HTTP/1.1"), request{}, http.StatusBadRequest},
		"no HTTP":              {"\x16\x03\x01\x00\x05hello\n", request{}, http.StatusBadRequest},
		"HTTP/2 in this form":  {head("CONNECT api.acme.dev:443 HTTP/2.0"), request{}, http.StatusHTTPVersionNotSupported},
		"HTTP/0.9":             {head("CONNECT api.acme.dev:443 HTTP/0.9"), request{}, http.StatusHTTPVersionNotSupported},
		"a head over it":       {connectOf(egress.ConnectMaxBytes + 1), request{}, http.StatusRequestHeaderFieldsTooLarge},
		"a line without end":   {"CONNECT " + strings.Repeat("a", 2*egress.ConnectMaxBytes), request{}, http.StatusRequestHeaderFieldsTooLarge},
		"headers without end":  {"CONNECT api.acme.dev:443 HTTP/1.1\r\n" + strings.Repeat("a: b\r\n", egress.ConnectMaxBytes), request{}, http.StatusRequestHeaderFieldsTooLarge},
		"nothing but newlines": {strings.Repeat("\n", 10), request{}, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			const after = "\x16\x03\x01 the ClientHello"
			for how, r := range map[string]io.Reader{
				"at once":        strings.NewReader(c.sent + after),
				"byte by byte":   iotest.OneByteReader(strings.NewReader(c.sent + after)),
				"head and after": io.MultiReader(strings.NewReader(c.sent), strings.NewReader(after)),
			} {
				got, err := readRequest(r)
				var bad badRequest
				if errors.As(err, &bad); bad != c.bad || (err == nil) != (c.bad == 0) {
					t.Fatalf("%s: %v, want %d", how, err, c.bad)
				}
				rest, readErr := io.ReadAll(r)
				if c.want.tunnel && (readErr != nil || string(got.ahead)+string(rest) != after) {
					t.Errorf("%s: the tunnel begins with %q and %q", how, got.ahead, rest)
				}
				if got.ahead = nil; !equalRequests(got, c.want) {
					t.Errorf("%s: %+v, want %+v", how, got, c.want)
				}
			}
		})
	}
}

func equalRequests(a, b request) bool {
	return a.tunnel == b.tunnel && a.host == b.host && a.port == b.port && bytes.Equal(a.ahead, b.ahead)
}

// connectOf is a CONNECT whose head takes size bytes.
func connectOf(size int) string {
	const start, end = "CONNECT api.acme.dev:443 HTTP/1.1\r\nX: ", "\r\n\r\n"
	return start + strings.Repeat("x", size-len(start)-len(end)) + end
}

// Whoever hangs up in the middle of its request, or never comes to the end of it, waits for no
// answer: the error is the connection's own.
func TestReadRequestCutShort(t *testing.T) {
	broken := errors.New("the connection broke")
	for name, c := range map[string]struct {
		sent io.Reader
		want error
	}{
		"nothing":            {strings.NewReader(""), io.EOF},
		"half of a line":     {strings.NewReader("CONNECT api.acme"), io.EOF},
		"a line and no more": {strings.NewReader("CONNECT api.acme.dev:443 HTTP/1.1\r\n"), io.EOF},
		"half of a head":     {strings.NewReader("CONNECT api.acme.dev:443 HTTP/1.1\r\nHost: a"), io.EOF},
		"no end of a head":   {strings.NewReader("CONNECT api.acme.dev:443 HTTP/1.1\r\nHost: a\r\n"), io.EOF},
		"a broken line":      {io.MultiReader(strings.NewReader("CONNECT api."), iotest.ErrReader(broken)), broken},
		"a broken head":      {io.MultiReader(strings.NewReader("CONNECT api.acme.dev:443 HTTP/1.1\r\n"), iotest.ErrReader(broken)), broken},
	} {
		_, err := readRequest(c.sent)
		var bad badRequest
		if errors.As(err, &bad) || !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}
