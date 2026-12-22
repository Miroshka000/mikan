package proxy

import (
	"bufio"
	"bytes"
	"maps"
	"net/http"
	"slices"
	"testing"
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
