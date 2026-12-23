package v3index

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/store/db"
)

// state is what the admin's page shows of the source of the fixtures.
func (w *world) state(x *Index) SourceState {
	w.t.Helper()
	return x.SourceStates(w.t.Context(), []db.AddonSource{w.rows.get(v3trusttest.SourceID)})[v3trusttest.SourceID]
}

// rawKey is a key as protocol 2 writes one.
func rawKey(name string) string {
	return base64.StdEncoding.EncodeToString(v3trusttest.Public(v3trusttest.Key(name)))
}

// A source of protocol 2 that publishes an index of protocol 3 signed with the key it is pinned to
// becomes one of protocol 3 by itself: the admin has compared that key already. Its file of
// protocol 2 is read on.
func TestSignedSourceMovesToProtocol3(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rows.add(db.AddonSource{ID: v3trusttest.SourceID, Url: sourceAt + "index.json", Format: addons.FormatV2, Key: rawKey("source"), FetchedAt: 5})
	x := w.open()
	x.round(t.Context())
	if s := w.state(x); s.State != StateAbsent || s.Code() != "" || len(s.Entries) > 0 {
		t.Errorf("before it has an index: %+v", s)
	}
	if row := w.rows.get(v3trusttest.SourceID); row.Format != addons.FormatV2 || row.FetchedAt != 5 || w.log.Len() > 0 {
		t.Errorf("the row before it has an index: %+v; logged %s", row, w.log.String())
	}

	w.publish(sourceAt, v3trusttest.Source(w.now))
	x.round(t.Context())
	row := w.rows.get(v3trusttest.SourceID)
	if row.Format != addons.FormatV3 || row.KeyV3 != v3trusttest.KeyText(v3trusttest.Key("source")) || row.Seq != v3trusttest.Source(w.now).Seq || row.FetchedAt != w.now.Unix() || row.Error != "" {
		t.Errorf("the row after: %+v", row)
	}
	if !addons.ReadsV2(row) {
		t.Error("its file of protocol 2 is not read any more")
	}
	w.requests()
	if s := w.state(x); s.State != StateFresh || len(s.Entries) != 2 {
		t.Errorf("after: %+v", s)
	}
	if asked := w.requests(); len(asked) > 0 {
		t.Errorf("read again after its key was pinned: %v", asked)
	}
}

// The key may be pinned by another hand since the panel has looked at the source, as a restore of
// the database does: the source goes on with it, and its row is kept as that of any other.
func TestSourcePinnedByAnotherHand(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rows.add(db.AddonSource{ID: v3trusttest.SourceID, Url: sourceAt + "index.json", Format: addons.FormatV2, Key: rawKey("source")})
	x := w.open()
	x.round(t.Context())
	if _, err := w.rows.PinAddonSourceV3(t.Context(), db.PinAddonSourceV3Params{ID: v3trusttest.SourceID, KeyV3: v3trusttest.KeyText(v3trusttest.Key("source"))}); err != nil {
		t.Fatal(err)
	}
	w.publish(sourceAt, v3trusttest.Source(w.now))
	x.round(t.Context())
	if row := w.rows.get(v3trusttest.SourceID); row.Seq != v3trusttest.Source(w.now).Seq || row.FetchedAt != w.now.Unix() || w.log.Len() > 0 {
		t.Errorf("the row: %+v; logged %s", row, w.log.String())
	}
}

// Another key than the pinned one is a new one to compare: nothing of the source is offered or
// installed until the admin takes it by its fingerprint, while what it published before goes on
// being judged. The count of seq starts anew with the key.
func TestSourceChangesItsKey(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	x.round(t.Context())

	next := v3trusttest.Source(w.now)
	next.Key, next.Seq = v3trusttest.Key("source 2"), 1
	w.publish(sourceAt, next)
	x.round(t.Context())
	newKey := v3trusttest.KeyText(next.Key)
	s := w.state(x)
	if s.Code() != "source_key_changed" || s.NewKey != newKey || len(s.Entries) > 0 {
		t.Errorf("after the change: %+v", s)
	}
	if row := w.rows.get(v3trusttest.SourceID); row.Error != "source_key_changed" || row.KeyV3 == newKey {
		t.Errorf("the row after the change: %+v", row)
	}
	if _, err := x.Lookup(t.Context(), v3trusttest.Tools, ""); !errors.Is(err, addons.ErrSourceKeyChanged) {
		t.Errorf("installed by what it published before: %v", err)
	}
	if list, _, err := x.List(t.Context()); err != nil || strings.Contains(refsOf(list), "source:") {
		t.Errorf("listed: %s, %v", refsOf(list), err)
	}
	if indexes, err := x.Snapshot(t.Context(), v3trusttest.Tools); err != nil || len(indexes) != 3 {
		t.Errorf("the scanner has %d indexes, %v", len(indexes), err)
	}

	row := w.rows.get(v3trusttest.SourceID)
	for _, accept := range []string{"", "SHA256:made-up", Fingerprint(row.KeyV3)} {
		if s, err := x.RefreshSource(t.Context(), row, accept); err != nil || s.Code() != "source_key_changed" {
			t.Errorf("accepting %q: %s, %v", accept, s.Code(), err)
		}
	}
	s, err := x.RefreshSource(t.Context(), row, Fingerprint(newKey))
	if err != nil || s.Code() != "" || s.State != StateFresh || len(s.Entries) != 2 {
		t.Errorf("after the admin took it: %+v, %v", s, err)
	}
	if got := w.rows.get(v3trusttest.SourceID); got.KeyV3 != newKey || got.Seq != 1 || got.Error != "" {
		t.Errorf("the row after the admin took it: %+v", got)
	}
	if _, err := x.Lookup(t.Context(), v3trusttest.Tools, ""); err != nil {
		t.Error(err)
	}
	// Another admin who looked at the page before it changed takes nothing.
	third := next
	third.Key = v3trusttest.Key("source 3")
	w.publish(sourceAt, third)
	if _, err := x.RefreshSource(t.Context(), row, v3trusttest.Fingerprint(third.Key)); !errors.Is(err, ErrPinnedSince) {
		t.Errorf("by a page of before: %v", err)
	}
}

// A source that has changed its key stays closed, with the new fingerprint on its page, whatever becomes of
// the reads after and across a restart: why the last one failed is told beside it, and to the admin who
// takes the key by it. An index by the pinned key opens it again.
func TestChangedKeyIsNotForgotten(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	x.round(t.Context())
	next := v3trusttest.Source(w.now)
	next.Key, next.Seq = v3trusttest.Key("source 2"), 1
	w.publish(sourceAt, next)
	x.round(t.Context())

	closed := func(when string, x *Index, code string) {
		t.Helper()
		if s := w.state(x); s.Code() != code || s.NewKey != v3trusttest.KeyText(next.Key) || len(s.Entries) > 0 {
			t.Errorf("%s: %+v", when, s)
		}
		if _, err := x.Lookup(t.Context(), v3trusttest.Tools, ""); !errors.Is(err, addons.ErrSourceKeyChanged) {
			t.Errorf("%s: installed by what it published before: %v", when, err)
		}
		if list, _, err := x.List(t.Context()); err != nil || strings.Contains(refsOf(list), "source:") {
			t.Errorf("%s: listed: %s, %v", when, refsOf(list), err)
		}
		if row := w.rows.get(v3trusttest.SourceID); row.Error != code {
			t.Errorf("%s: the row: %+v", when, row)
		}
	}
	closed("the change", x, "source_key_changed")
	row, was := w.rows.get(v3trusttest.SourceID), v3trusttest.Source(w.now)
	overlong, older := next, was
	overlong.Expires = w.now.AddDate(1, 0, 0)
	older.Seq--
	for code, fail := range map[string]func(){
		"source_unreachable":  func() { w.unreachable(sourceAt) },
		"source_term_invalid": func() { w.publish(sourceAt, overlong) },
		"source_rolled_back":  func() { w.publish(sourceAt, older) },
	} {
		w.back()
		fail()
		x.round(t.Context())
		closed("a read that failed", x, code)
		x = w.open()
		closed("a restart", x, code)
		_, err := x.RefreshSource(t.Context(), row, v3trusttest.Fingerprint(next.Key))
		if !errors.Is(err, ErrKeyNotTaken) || SourceCode(err) != code || w.rows.get(v3trusttest.SourceID).KeyV3 != row.KeyV3 {
			t.Errorf("a key is taken by an index that was not read, %s: %v", code, err)
		}
		if _, err := x.RefreshSource(t.Context(), row, ""); err != nil {
			t.Errorf("a read alone that failed is an error, %s: %v", code, err)
		}
	}

	w.back()
	was.Seq++
	w.publish(sourceAt, was)
	x.round(t.Context())
	for when, x := range map[string]*Index{"now": x, "after a restart": w.open()} {
		if s := w.state(x); s.Code() != "" || s.NewKey != "" || len(s.Entries) != 2 {
			t.Errorf("signed by the pinned key again, %s: %+v", when, s)
		}
	}
	// One the admin has taken is not new after a restart either.
	next.Seq = 2
	w.publish(sourceAt, next)
	if s, err := x.RefreshSource(t.Context(), row, v3trusttest.Fingerprint(next.Key)); err != nil || s.Code() != "" {
		t.Errorf("taken: %+v, %v", s, err)
	}
	if s := w.state(w.open()); s.Code() != "" || s.NewKey != "" {
		t.Errorf("taken, after a restart: %+v", s)
	}
}

// A source nothing was pinned for is not trusted by its own word: the key its index names waits for
// the admin, and an index that names none for the key itself.
func TestUnsignedSourceStartsToSign(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publish(sourceAt, v3trusttest.Source(w.now))
	w.rows.add(db.AddonSource{ID: v3trusttest.SourceID, Url: sourceAt + "index.json", Format: addons.FormatV2})
	x := w.open()
	x.round(t.Context())
	s := w.state(x)
	if s.Code() != "source_key_changed" || s.NewKey == "" || len(s.Entries) > 0 || w.rows.get(v3trusttest.SourceID).Format != addons.FormatV2 {
		t.Errorf("not taken by the admin: %+v, row %+v", s, w.rows.get(v3trusttest.SourceID))
	}
	if _, err := x.Lookup(t.Context(), v3trusttest.Tools, ""); !errors.Is(err, addons.ErrSourceKeyChanged) {
		t.Errorf("looked up: %v", err)
	}
	s, err := x.RefreshSource(t.Context(), w.rows.get(v3trusttest.SourceID), Fingerprint(s.NewKey))
	if err != nil || s.State != StateFresh || w.rows.get(v3trusttest.SourceID).Format != addons.FormatV3 {
		t.Errorf("taken: %+v, %v", s, err)
	}

	quiet := newWorld(t)
	quiet.publish(sourceAt, withoutKey(v3trusttest.Source(quiet.now)))
	quiet.rows.add(db.AddonSource{ID: v3trusttest.SourceID, Url: sourceAt + "index.json", Format: addons.FormatV2})
	if s := quiet.state(quiet.open()); s.Code() != "source_key_needed" || s.NewKey != "" {
		t.Errorf("an index that names no key: %+v", s)
	}
}

// withoutKey is a source whose index does not name its key.
func withoutKey(r v3trusttest.Release) v3trusttest.Release {
	r.Edit = func(kind, _ string, doc v3trusttest.Doc) {
		if kind == "source_index" {
			delete(doc, "key")
		}
	}
	return r
}

// What is wrong with an index is told by its own code, in the row too.
func TestCodesOfASource(t *testing.T) {
	t.Parallel()
	edit := func(change func(doc v3trusttest.Doc)) func(w *world) {
		return func(w *world) {
			r := v3trusttest.Source(w.now)
			r.Edit = func(kind, _ string, doc v3trusttest.Doc) {
				if kind == "source_index" {
					change(doc)
				}
			}
			w.put(sourceAt, r)
		}
	}
	for what, c := range map[string]struct {
		change func(w *world)
		code   string
		state  State
	}{
		"no index":            {func(*world) {}, "source_not_found", StateUnread},
		"a page in its place": {func(w *world) { w.files[sourceAt+"index.v3.json"] = []byte("\n<!doctype html>") }, "source_not_found", StateUnread},
		"a file nobody may see": {func(w *world) {
			w.down = func(string) (int, error) { return http.StatusForbidden, addons.ErrSourceUnreachable }
		}, "source_not_found", StateUnread},
		"down": {func(w *world) {
			w.down = func(string) (int, error) { return http.StatusBadGateway, addons.ErrSourceUnreachable }
		}, "source_unreachable", StateUnread},
		"a redirect elsewhere":    {func(w *world) { w.down = func(string) (int, error) { return 0, addons.ErrSourceRedirect } }, "source_redirect_refused", StateUnread},
		"not JSON":                {func(w *world) { edit(func(v3trusttest.Doc) {})(w); w.files[sourceAt+"index.v3.json"] = []byte("words") }, "source_bad_answer", StateUnread},
		"a term of a year":        {edit(func(doc v3trusttest.Doc) { doc["expires"] = "2028-01-01T00:00:00Z" }), "source_term_invalid", StateUnread},
		"of another format":       {edit(func(doc v3trusttest.Doc) { doc["format"] = 4 }), "source_bad_answer", StateUnread},
		"an unknown field":        {edit(func(doc v3trusttest.Doc) { doc["color"] = "red" }), "source_bad_answer", StateUnread},
		"another key than it has": {edit(func(doc v3trusttest.Doc) { doc["key"] = v3trusttest.KeyText(v3trusttest.Key("somebody")) }), "source_bad_answer", StateUnread},
		"a signature of another file": {func(w *world) {
			w.put(sourceAt, v3trusttest.Source(w.now))
			w.files[sourceAt+"index.v3.json.sig"] = []byte(v3trusttest.SigText("mikan source index v3\n", v3trusttest.Key("source"), []byte("x")))
		}, "source_signature_invalid", StateUnread},
		"another key named, which signed nothing": {func(w *world) {
			r := v3trusttest.Source(w.now)
			r.Key = v3trusttest.Key("third")
			r.Edit = func(kind, _ string, doc v3trusttest.Doc) {
				if kind == "source_index" {
					doc["key"] = v3trusttest.KeyText(v3trusttest.Key("somebody"))
				}
			}
			w.put(sourceAt, r)
		}, "source_signature_invalid", StateUnread},
		"out of date": {edit(func(doc v3trusttest.Doc) { doc["expires"] = "2026-12-01T00:00:00Z" }), "source_stale", StateStale},
		"good":        {edit(func(v3trusttest.Doc) {}), "", StateFresh},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.rows.add(sourceRow())
			w.mu.Lock()
			c.change(w)
			w.mu.Unlock()
			x := w.open()
			s := w.state(x)
			if s.Code() != c.code || s.State != c.state {
				t.Errorf("code %q, state %s, want %q, %s (%v)", s.Code(), s.State, c.code, c.state, s.Err)
			}
			// A read that held leaves no error in the row, whatever the date of the index.
			if row := w.rows.get(v3trusttest.SourceID); row.FetchedAt != w.now.Unix() || c.state != StateStale && row.Error != c.code {
				t.Errorf("the row: %+v", row)
			}
		})
	}
	// The same at a source that never had an index of protocol 3 is one of protocol 2, and no fault.
	for what, change := range map[string]func(w *world){
		"no index":            func(*world) {},
		"a page in its place": func(w *world) { w.files[sourceAt+"index.v3.json"] = []byte("<!doctype html>") },
		"a file nobody may see": func(w *world) {
			w.down = func(url string) (int, error) {
				if strings.HasPrefix(url, sourceAt) {
					return http.StatusForbidden, addons.ErrSourceUnreachable
				}
				return 0, nil
			}
		},
	} {
		w := newWorld(t)
		row := db.AddonSource{ID: v3trusttest.SourceID, Url: sourceAt + "index.json", Format: addons.FormatV2, Key: rawKey("source")}
		w.rows.add(row)
		change(w)
		if s := w.state(w.open()); s.Code() != "" || s.State != StateAbsent {
			t.Errorf("%s at a source of protocol 2: %+v", what, s)
		}
		if got := w.rows.get(v3trusttest.SourceID); got != row || w.log.Len() > 0 {
			t.Errorf("%s: the row: %+v; logged %s", what, got, w.log.String())
		}
	}
	w := newWorld(t)
	w.rows.add(db.AddonSource{ID: v3trusttest.SourceID, Url: "http://10.0.0.5/index.json"})
	if s := w.state(w.open()); s.Code() != "source_url_invalid" || s.State != StateUnread {
		t.Errorf("an address the panel does not go to: %+v", s)
	}
	if _, _, err := w.open().List(t.Context()); err != nil {
		t.Errorf("the list with such a source: %v", err)
	}
}

// Of a source no more is listed than a page can show, and its entries in namespaces of the registry
// are compared up to a number: each takes the panel two docs to read.
func TestSourceOffersNoMoreThanAPage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	many := v3trusttest.Source(w.now)
	many.Seq++
	many.Addons = nil
	one := func(ref string) v3trusttest.Addon {
		return v3trusttest.Addon{Ref: ref, Keys: keysOf("solo"), Versions: []v3trusttest.Version{{Version: "1.0.0"}}}
	}
	for i := range contestedMax + 3 {
		many.Addons = append(many.Addons, one(fmt.Sprintf("acme/fake-%c", 'a'+i)))
	}
	for i := range addons.MaxSourceEntries + 5 {
		many.Addons = append(many.Addons, one(fmt.Sprintf("solo/tool-%c%c", 'a'+i/26, 'a'+i%26)))
	}
	w.publish(sourceAt, many)
	x := w.open()
	s := w.state(x)
	reasons := map[string]int{}
	for _, skip := range s.Skipped {
		reasons[skip.Reason]++
	}
	if len(s.Entries) != addons.MaxSourceEntries || reasons[spec.CodePublisherMismatch] != contestedMax || reasons[skipUnchecked] != 3 || reasons[skipTooMany] != 1 {
		t.Errorf("%d offered, left out: %v", len(s.Entries), reasons)
	}
	asked := w.requests()
	if n := len(asked); n > contestedMax+8 {
		t.Errorf("%d requests: %v", n, asked)
	}
}

// Before a source is added the panel reads its index: by the key the admin typed in, or by the one
// the index names, whose fingerprint the admin compares. Nothing is kept of it.
func TestProbe(t *testing.T) {
	t.Parallel()
	key := v3trusttest.Public(v3trusttest.Key("source"))
	other := v3trusttest.Public(v3trusttest.Key("somebody"))
	const github = "https://github.com/solo/addons/releases/latest/download/"
	for what, c := range map[string]struct {
		address string
		key     ed25519.PublicKey
		change  func(w *world)
		want    string // the address to keep, "" for an error
		err     error
	}{
		"by the index itself":        {address: sourceAt + "index.v3.json", want: sourceAt + "index.v3.json"},
		"by its file of protocol 2":  {address: sourceAt + "mikan-addon.json", want: sourceAt + "index.v3.json"},
		"by a repository":            {address: "github.com/solo/addons", change: func(w *world) { w.put(github, v3trusttest.Source(w.now)) }, want: "github.com/solo/addons"},
		"by the key typed in":        {address: sourceAt + "index.v3.json", key: key, want: sourceAt + "index.v3.json"},
		"by another key typed in":    {address: sourceAt + "index.v3.json", key: other, err: addons.ErrSourceKeyChanged},
		"no key named, none typed":   {address: sourceAt + "index.v3.json", change: func(w *world) { w.put(sourceAt, withoutKey(v3trusttest.Source(w.now))) }, err: addons.ErrSourceKeyNeeded},
		"no key named, one typed":    {address: sourceAt + "index.v3.json", key: key, change: func(w *world) { w.put(sourceAt, withoutKey(v3trusttest.Source(w.now))) }, want: sourceAt + "index.v3.json"},
		"nothing of protocol 3":      {address: "https://elsewhere.example/index.json", err: ErrAbsent},
		"an address of no source":    {address: "https://elsewhere.example/", err: addons.ErrSourceURL},
		"a page where it should lie": {address: sourceAt + "index.json", change: func(w *world) { w.files[sourceAt+"index.v3.json"] = []byte("<html>") }, err: ErrAbsent},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.publish(sourceAt, v3trusttest.Source(w.now))
			w.mu.Lock()
			if c.change != nil {
				c.change(w)
			}
			w.mu.Unlock()
			x := w.open()
			o, err := x.Probe(t.Context(), c.address, c.key)
			if c.err != nil {
				if !errors.Is(err, c.err) {
					t.Errorf("%v, want %v", err, c.err)
				}
				return
			}
			if err != nil || o.URL != c.want || o.Key != v3trust.KeyText(key) || o.Seq != 18 || len(o.Entries) != 2 || o.Title == "" {
				t.Errorf("%+v, %v", o, err)
			}
			if len(x.sources) > 0 || w.log.Len() > 0 {
				t.Errorf("held: %v; logged: %s", x.sources, w.log.String())
			}
			if r, err := x.disk.record(recordOf(0)); err != nil || r.Root.SHA256 != "" {
				t.Errorf("a record of it: %+v, %v", r, err)
			}
		})
	}
	w := newWorld(t)
	stale := v3trusttest.Source(w.now)
	stale.Expires = w.now.AddDate(0, 0, -1)
	w.publish(sourceAt, stale)
	if _, err := w.open().Probe(t.Context(), sourceAt+"index.v3.json", nil); SourceCode(err) != "source_stale" {
		t.Errorf("an index out of date: %v", err)
	}
}

// What is held of a source goes with it, and its record does not come back to another source.
func TestForgetSource(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	x.round(t.Context())
	w.rows.remove(v3trusttest.SourceID)
	x.ForgetSource(v3trusttest.SourceID)
	if list, _, err := x.List(t.Context()); err != nil || strings.Contains(refsOf(list), "source:") {
		t.Errorf("listed: %s, %v", refsOf(list), err)
	}
	if r, err := x.disk.record(recordOf(v3trusttest.SourceID)); err != nil || r.Root.SHA256 != "" {
		t.Errorf("its record: %+v, %v", r, err)
	}
	// One that another panel process, or a restore, has removed goes at the next look.
	w.rows.add(sourceRow())
	if _, _, err := x.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.rows.remove(v3trusttest.SourceID)
	if _, _, err := x.List(t.Context()); err != nil || len(x.sources) != 0 {
		t.Errorf("held after it is gone: %d, %v", len(x.sources), err)
	}
}

// Whoever judges what is installed is told of each place that brought another chain, at the first round
// too, and is not told for the same one.
func TestOnChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	var told atomic.Int32
	x.OnChange(func() { told.Add(1) })
	step := func(what string, want int32) {
		t.Helper()
		x.round(t.Context())
		if got := told.Load(); got != want {
			t.Errorf("%s: told %d times, want %d", what, got, want)
		}
	}
	step("the first round", 3)
	step("the same documents", 3)
	r := v3trusttest.Registry(w.now)
	r.Seq++
	w.publish(registryAt, r)
	step("a new root of the registry", 4)
	c := v3trusttest.Catalog(w.now)
	c.Timestamp.Seq++
	c.Timestamp.Expires = c.Timestamp.Expires.Add(time.Hour)
	w.publish(catalogAt, c)
	step("a new freshness of the catalog", 5)
	w.unreachable("https://")
	step("the network down", 5)
}

// What a place brings is told of as it comes: a source that does not answer holds up no word of the
// registry's, and what is at hand is given without waiting for any place.
func TestOnChangeDoesNotWaitForASlowPlace(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x, release := w.open(), make(chan struct{})
	x.net = slowNet{w, sourceAt, release}
	told, over := make(chan struct{}, 3), make(chan struct{})
	x.OnChange(func() { told <- struct{}{} })
	go func() { defer close(over); x.round(t.Context()) }()
	for range 2 {
		select {
		case <-told:
		case <-time.After(20 * time.Second):
			t.Fatal("a change waits for the source")
		}
	}
	came := make(chan struct{}, 3)
	go func() {
		_ = x.Read(t.Context(), func() { came <- struct{}{} }, v3trusttest.Telegram, v3trusttest.Notes)
	}()
	for range 2 {
		select {
		case <-came:
		case <-time.After(20 * time.Second):
			t.Fatal("the docs wait for the source")
		}
	}
	indexes, err := x.AtHand(t.Context())
	if err != nil || len(indexes) != 3 || indexes[0].Docs[v3trusttest.Telegram] == nil || indexes[1].Docs[v3trusttest.Notes] == nil || indexes[2].Root != nil {
		t.Errorf("at hand are %+v, %v", indexes, err)
	}
	close(release)
	<-over
}
