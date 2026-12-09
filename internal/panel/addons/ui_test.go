package addons

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// A file of the pages is a plain path under /ui/: the entry /ui/ itself, a file, a directory;
// nothing that climbs out of /ui/ or that a router would clean into another path.
func TestPagePath(t *testing.T) {
	for name, want := range map[string]string{
		"":                "/ui/",
		"index.html":      "/ui/index.html",
		"app/main.js":     "/ui/app/main.js",
		"app/":            "/ui/app/",
		"...":             "/ui/...",
		"..":              "",
		"../v2/info":      "",
		"app/../../v2/ui": "",
		"app/../index":    "",
		"./index.html":    "",
		"app/.":           "",
		"/etc/passwd":     "",
		"app//main.js":    "",
		"app/main.js/..":  "",
	} {
		got, ok := PagePath(name)
		if ok != (want != "") || ok && got != want {
			t.Errorf("PagePath(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
}

// Page asks the addon for files under /ui/ alone: a name that climbs out never reaches it,
// even when the router in front of the pages did not clean it.
func TestPageStaysUnderUI(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()
	m := New("", "", "dev", slog.New(slog.DiscardHandler), time.Now)
	a := Installed{Listen: srv.Listener.Addr().String(), Token: "t", Status: "running"}
	for _, name := range []string{"../v2/info", "app/../../v2/events", "//v2/info", "./index.html"} {
		if _, err := m.Page(t.Context(), a, name, "", http.Header{}); !errors.Is(err, ErrPagePath) {
			t.Errorf("%q: %v, want ErrPagePath", name, err)
		}
	}
	if f, err := m.Page(t.Context(), a, "app/index.html", "", http.Header{}); err != nil || f.Status != http.StatusOK {
		t.Fatalf("a file of the pages: %+v %v", f, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 1 || paths[0] != "/ui/app/index.html" {
		t.Fatalf("the addon was asked for %v", paths)
	}
}
