package addons

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mikan/internal/panel/store/db"
)

// The files of a source's protocol 3 lie next to the file its address names, and for a repository
// among the assets of its latest release, whatever address the admin gave.
func TestSourceFile(t *testing.T) {
	m := srcManager(t, devNet())
	for address, want := range map[string]string{
		"https://example.com/index.json":                                "https://example.com/index.v3.json",
		"https://example.com/index.v3.json":                             "https://example.com/index.v3.json",
		"https://Example.com:443/a/b/mikan-addon.json":                  "https://example.com/a/b/index.v3.json",
		"http://127.0.0.1:8080/index.json":                              "http://127.0.0.1:8080/index.v3.json",
		"github.com/owner/repo":                                         "https://github.com/owner/repo/releases/latest/download/index.v3.json",
		"https://github.com/owner/repo.git":                             "https://github.com/owner/repo/releases/latest/download/index.v3.json",
		"https://github.com/owner/repo/releases/download/v1/index.json": "https://github.com/owner/repo/releases/download/v1/index.v3.json",
	} {
		if got, err := m.SourceFile(address, "index.v3.json"); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", address, got, err, want)
		}
	}
	for _, address := range []string{"", "http://10.0.0.5/index.json", "https://example.com/dir/", "github.com/owner"} {
		if got, err := m.SourceFile(address, "index.v3.json"); !errors.Is(err, ErrSourceURL) {
			t.Errorf("%q: %q %v", address, got, err)
		}
	}
	for address, want := range map[string]string{"github.com/owner/repo": "owner/repo", "https://example.com:8443/index.json": "example.com"} {
		if got := m.SourceTitle(address); got != want {
			t.Errorf("the title of %s: %q, want %q", address, got, want)
		}
	}
}

// A file of the latest release is behind two redirects on GitHub, to the release and to the host
// of its assets; a file that is not there is told by its status and is no error.
func TestSourceGetFromTheLatestRelease(t *testing.T) {
	assets := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/blob/v2/index.v3.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("the index"))
	}))
	t.Cleanup(assets.Close)
	var github *httptest.Server
	github = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file, latest := strings.CutPrefix(r.URL.Path, "/owner/repo/releases/latest/download/")
		if latest {
			http.Redirect(w, r, github.URL+"/owner/repo/releases/download/v2/"+file, http.StatusFound)
			return
		}
		http.Redirect(w, r, assets.URL+"/blob/"+strings.TrimPrefix(r.URL.Path, "/owner/repo/releases/download/"), http.StatusFound)
	}))
	t.Cleanup(github.Close)
	n := devNet()
	n.ghWeb = github.URL
	n.ghHosts = map[string]bool{strings.TrimPrefix(github.URL, "http://"): true}
	n.assetHosts = map[string]bool{strings.TrimPrefix(assets.URL, "http://"): true}
	m := srcManager(t, n)
	for file, want := range map[string]struct {
		body   string
		status int
	}{"index.v3.json": {"the index", http.StatusOK}, "timestamp.v3.json": {"", http.StatusNotFound}} {
		address, err := m.SourceFile("github.com/owner/repo", file)
		if err != nil {
			t.Fatal(err)
		}
		if body, status, err := m.SourceGet(t.Context(), address, SourceLimit); err != nil || status != want.status || string(body) != want.body {
			t.Errorf("%s: %q, HTTP %d, %v", file, body, status, err)
		}
	}
	address, _ := m.SourceFile("github.com/owner/repo", "index.v3.json")
	if _, _, err := m.SourceGet(t.Context(), address, 3); !errors.Is(err, ErrSourceTooLarge) {
		t.Errorf("past its limit: %v", err)
	}
}

// A source that was added by its index of protocol 3 has no file of protocol 2 to look for; one
// whose file of protocol 2 is signed goes on offering it next to its new index.
func TestReadsV2(t *testing.T) {
	for what, c := range map[string]struct {
		s    db.AddonSource
		want bool
	}{
		"unsigned":                            {db.AddonSource{Format: FormatV2}, true},
		"signed":                              {db.AddonSource{Format: FormatV2, Key: "k"}, true},
		"signed, with an index of protocol 3": {db.AddonSource{Format: FormatV3, Key: "k", KeyV3: "ed25519:k"}, true},
		"of protocol 3 alone":                 {db.AddonSource{Format: FormatV3, KeyV3: "ed25519:k"}, false},
	} {
		if got := ReadsV2(c.s); got != c.want {
			t.Errorf("%s: %v", what, got)
		}
	}
}

// The row of a source tells how its index was read. Once that is the index of protocol 3, a read of
// the file of protocol 2 leaves the row alone.
func TestRefreshSourceLeavesTheRowOfProtocol3(t *testing.T) {
	src := newSlowSource(t, mustJSON(t, entryDoc("hello", "b")))
	m := srcManager(t, devNet())
	rec := newRecorded()
	row := src.row()
	row.Format, row.Key = FormatV3, "AAAA"
	if st := m.RefreshSource(t.Context(), rec, row, true, ""); st.Err == nil {
		t.Fatalf("an unsigned file at a pinned source: %+v", st)
	}
	if len(rec.fetch) != 0 {
		t.Errorf("the row was written: %+v", rec.fetch)
	}
	row.Format = FormatV2
	m.RefreshSource(t.Context(), rec, row, true, "")
	if rec.fetch[row.ID].Error != "source_key_changed" {
		t.Errorf("the row of protocol 2: %+v", rec.fetch)
	}
}
