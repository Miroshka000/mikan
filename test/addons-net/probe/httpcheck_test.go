//go:build linux

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"mikan/test/addons-net/report"
)

func TestHTTPTellsWhatWasAnswered(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, r.Method+" "+r.Header.Get("Authorization")+" "+r.Header.Get("X-Forwarded-For")+" "+string(body))
	}))
	defer server.Close()
	// The proxy of the environment is the addon's way out, and the panel is not out there.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	file := filepath.Join(t.TempDir(), "bootstrap")
	if err := os.WriteFile(file, []byte("mab_x\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := one(t, "http", "-method", "POST", "-bootstrap", file, "-header", "X-Forwarded-For: 172.30.0.2", "-body", "{}", server.URL).HTTP
	if got.Outcome != report.Passed || got.Status != http.StatusConflict || got.Header.Get("Retry-After") != "7" || got.Body != "POST Bootstrap mab_x 172.30.0.2 {}" {
		t.Errorf("the report is %+v", got)
	}
	server.Close()
	if got := one(t, "http", server.URL).HTTP; got.Outcome != report.Refused || got.Status != 0 {
		t.Errorf("without a server it is %+v", got)
	}
}
