package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/tgapi"
)

// A file is given by the path getFile gave this installation within the hour, and one over 20 MiB breaks
// off rather than looks whole (Б18).
func TestFilesOfSubscribers(t *testing.T) {
	w := newWorld(t)
	const small, large, told = "photos/a b%2F?.jpg", "documents/large", "documents/told"
	paths := map[string]string{"small": small, "large": large, "told": told}
	w.runs(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		path, file := strings.CutPrefix(r.URL.Path, "/file/bot"+realToken+"/")
		switch {
		case !file:
			var asked struct {
				ID string `json:"file_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&asked)
			_ = json.NewEncoder(rw).Encode(map[string]any{"ok": true, "result": map[string]any{"file_id": asked.ID, "file_path": paths[asked.ID]}})
		case path == small:
			_, _ = io.WriteString(rw, "a picture")
		case path == told:
			rw.Header().Set("Content-Length", "20971521")
		case path == large:
			rw.(http.Flusher).Flush() // of no length told
			_, _ = io.CopyN(rw, zeros{}, rules.Limits.DownloadBytes+1)
		}
	}), tgapi.Limits{Total: 1000, Bulk: 1000, PerChat: 1000, Burst: 1000, Workers: 4, MaxTries: 5})
	addon := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = r.Header.Get("From")
		w.h.ServeHTTP(rw, r)
	}))
	defer addon.Close()
	get := func(iid, method, path string) (int, string, error) {
		t.Helper()
		r, err := http.NewRequestWithContext(w.ctx, method, addon.URL, nil)
		w.must(err)
		r.URL.Path = FilePrefix + botToken(iid) + "/" + path
		r.Header.Set("From", map[string]string{"subs": holderAddr, "other": "172.30.0.6:40000"}[iid])
		resp, err := http.DefaultClient.Do(r)
		w.must(err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), err
	}
	missing := func(name string, want int, iid, method, path string) {
		t.Helper()
		if status, body, err := get(iid, method, path); status != want || err != nil || strings.Contains(body, realToken) {
			t.Errorf("%s: %d %q %v, want %d", name, status, body, err, want)
		}
	}
	missing("a path nobody gave", 404, "subs", http.MethodGet, small)
	for id := range paths {
		w.done("getFile", `{"file_id":%q}`, id)
	}
	if status, body, err := get("subs", http.MethodGet, small); status != 200 || body != "a picture" || err != nil {
		t.Errorf("the file: %d %q %v", status, body, err)
	}
	missing("another method", 404, "subs", http.MethodPost, small)
	missing("a way up", 404, "subs", http.MethodGet, "photos/../"+small)
	missing("one Telegram says is too large", 413, "subs", http.MethodGet, told)
	missing("an installation that does not hold the bot", 403, "other", http.MethodGet, small)
	if status, body, err := get("subs", http.MethodGet, large); err == nil {
		t.Errorf("a file over the limit came whole: %d, %d bytes", status, len(body))
	}
	if w.h.files.has("other", small, w.clock()) {
		t.Error("another installation has the path")
	}
	w.pass(time.Hour)
	missing("after an hour", 404, "subs", http.MethodGet, small)
	// The one it got and the one that broke off.
	w.wantRead(2)
}

// wantRead fails the test unless the holder's reads of people through the bot are so many by now (§6.9).
func (w *world) wantRead(people int) {
	w.t.Helper()
	w.reads.Flush()
	if n := w.count(`SELECT COALESCE(sum(objects), 0) FROM addon_activity WHERE iid = 'subs' AND kind = 'read' AND what = 'bot:holder' AND detail = 'bot_contacts'`); n != people {
		w.t.Errorf("%d people are counted as read, want %d", n, people)
	}
}

// getChat gives the names of the subscriber, and is a read when Telegram gave them.
func TestGetChatIsCountedAsARead(t *testing.T) {
	w := newWorld(t)
	w.incoming("hi")
	w.done("getChat", `{"chat_id":%d}`, account)
	w.denied("a stranger", addonauth.CodeChatDenied, "getChat", `{"chat_id":%d}`, stranger)
	w.done("sendMessage", sendText, account)
	w.wantRead(1)
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// An installation has so many paths at once and no more; one given again is as good as new.
func TestPathsAreBounded(t *testing.T) {
	s, now := newPaths(), time.Unix(1_800_000_000, 0)
	s.keep("a", "first", now)
	s.keep("a", "second", now)
	s.keep("a", "first", now.Add(time.Minute))
	for i := range maxPaths - 1 {
		s.keep("a", "p"+time.Duration(i).String(), now.Add(time.Minute))
	}
	if !s.has("a", "first", now.Add(time.Minute)) || s.has("a", "second", now.Add(time.Minute)) || len(s.of["a"].at) > maxPaths {
		t.Errorf("%d paths, the first there %t, the second %t", len(s.of["a"].at), s.has("a", "first", now), s.has("a", "second", now))
	}
	s.keep("a", "late", now.Add(2*time.Hour))
	if n := len(s.of["a"].order); n != 1 {
		t.Errorf("%d paths are kept past their hour", n-1)
	}
}
