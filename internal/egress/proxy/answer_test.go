package proxy

import (
	"bufio"
	"bytes"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"mikan/internal/egress"
)

// Every code a CONNECT is refused with has its status and its header; a failure on the way to a
// host has the status alone.
func TestRefusalAnswers(t *testing.T) {
	evening := time.Date(2026, 12, 22, 23, 59, 30, 250_000_000, time.UTC) // 29.75 s of the day are left
	more := map[egress.Code]map[string]string{
		egress.CodeMethod: {"Allow": "CONNECT"},
		egress.CodeLimit:  {"Retry-After": "1"},
		egress.CodeBudget: {"Retry-After": "30"},
	}
	for code, status := range egress.Statuses {
		raw := refusal(code, evening)
		reader := bufio.NewReader(bytes.NewReader(raw))
		resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
		if err != nil {
			t.Errorf("%s: %v", code, err)
			continue
		}
		want := map[string]string{"Connection": "close", "Content-Length": "0"}
		maps.Copy(want, more[code])
		if slices.Contains(egress.Refusals, code) {
			want[egress.RefusedHeader] = string(code)
		}
		got := map[string]string{}
		for name := range resp.Header {
			got[name] = resp.Header.Get(name)
		}
		if resp.Close { // net/http takes it out of the header
			got["Connection"] = "close"
		}
		if resp.StatusCode != status || resp.ProtoMajor != 1 || !maps.Equal(got, want) || reader.Buffered() != 0 {
			t.Errorf("%s: %q\nis %d %v, want %d %v", code, raw, resp.StatusCode, got, status, want)
		}
	}
	for _, code := range egress.Refusals {
		if egress.Statuses[code] == 0 {
			t.Errorf("%s has no status", code)
		}
	}
}

// What a client has sent behind a request that is refused is read away before the end: closed over
// it, a connection is reset, and the answer may be lost.
func TestRefusalReadsTheRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startWorld(t, testDoc())
		a := w.from(addrA)
		sent := make(chan error, 1)
		go func() {
			_, err := io.WriteString(a, "CONNECT evil.example:443 HTTP/1.1\r\n\r\n"+strings.Repeat("x", answerDrain/2))
			sent <- err
		}()
		if code := codeOf(a.ask("")); code != egress.CodeHost {
			t.Errorf("%q", code)
		}
		if err := <-sent; err != nil {
			t.Errorf("the rest: %v", err)
		}
	})
}
