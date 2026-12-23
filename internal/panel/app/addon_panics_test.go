package app

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A request whose handler panics is answered 500, whatever status was set before, and the log has the
// stack once a minute; an answer half sent is cut short. What does not panic goes out as it is.
func TestAddonPanicsAreAnswered(t *testing.T) {
	var log bytes.Buffer
	mux := http.NewServeMux()
	mux.HandleFunc("/encoding", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		panic(errors.New("exceeded max depth"))
	})
	mux.HandleFunc("/half", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"items": [`)
		panic("late")
	})
	mux.HandleFunc("/empty", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("/text", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "tea")
	})
	srv := httptest.NewServer(answerPanics(mux, slog.New(slog.NewTextHandler(&log, nil))))
	defer srv.Close()
	for _, c := range []struct {
		path, body string
		status     int
		cut        bool
	}{
		{"/encoding", panicAnswer, http.StatusInternalServerError, false},
		{"/encoding", panicAnswer, http.StatusInternalServerError, false},
		{"/half", "", 0, true},
		{"/empty", "", http.StatusNoContent, false},
		{"/text", "tea", http.StatusTeapot, false},
	} {
		status, body, err := fetch(t, srv.URL+c.path)
		if (err != nil) != c.cut || !c.cut && (status != c.status || body != c.body) {
			t.Errorf("%s: %d %q %v, want %d %q", c.path, status, body, err, c.status, c.body)
		}
	}
	srv.Close() // the log is whole
	if lines := strings.Count(log.String(), "\n"); lines != 1 || !strings.Contains(log.String(), "exceeded max depth") || !strings.Contains(log.String(), "stack=") {
		t.Errorf("%d lines of the log, want one with a stack:\n%s", lines, log.String())
	}
}

func fetch(t *testing.T, url string) (int, string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), err
}
