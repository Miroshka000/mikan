package addons

import (
	"context"
	"errors"
	"strings"
	"time"

	"mikan/internal/panel/store/db"
)

// What the panel keeps of each source: the last fetch, its entries and when it is fetched
// again, one fetch at a time.

// SourceState is the last fetch of a source: what it gave, or why it did not. After a failure
// that says nothing about the source itself (the network, a 5xx, a rate limit) Doc is what the
// last good fetch gave, still offered; after any other it is empty.
type SourceState struct {
	Doc   SourceDoc
	Err   error
	At    time.Time
	Fails int // fetches in a row that failed: the retry waits longer each time
}

// Offered: the entries of Doc may be offered and installed from.
func (s SourceState) Offered() bool {
	return s.Err == nil || errors.Is(s.Err, ErrSourceUnreachable) && len(s.Doc.Entries) > 0
}

// SourceStore is what recording a fetch needs; *db.Queries has it.
type SourceStore interface {
	SetAddonSourceFetch(ctx context.Context, arg db.SetAddonSourceFetchParams) error
	SetAddonSourceKey(ctx context.Context, arg db.SetAddonSourceKeyParams) error
}

// Source is the last fetch of the source, from memory; false before the first one.
func (m *Manager) Source(id int64) (SourceState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sources[id]
	return s, ok
}

// SetSource keeps a fetch the caller made itself (a source just added).
func (m *Manager) SetSource(id int64, doc SourceDoc) {
	m.mu.Lock()
	m.sources[id] = SourceState{Doc: doc, At: m.now()}
	m.mu.Unlock()
}

// ForgetSource drops what is kept of a removed source.
func (m *Manager) ForgetSource(id int64) {
	m.mu.Lock()
	delete(m.sources, id)
	m.mu.Unlock()
}

// sourceTTL is how long the last fetch of a source holds: a good one for the fresh time, a
// failed one for a minute and twice as long after each failure in a row.
func sourceTTL(rawURL string, st SourceState) time.Duration {
	fresh := sourceFresh
	if strings.HasPrefix(rawURL, "github.com/") {
		fresh = githubFresh
	}
	if st.Err == nil {
		return fresh
	}
	return min(sourceFailedFor<<min(max(st.Fails-1, 0), 8), fresh)
}

// sourceFlight is a fetch of one source under way: whoever asks for the source meanwhile joins
// it instead of starting another.
type sourceFlight struct {
	done chan struct{}
	st   SourceState
}

// RefreshSource gives the state of the source, fetching it when the last fetch is not fresh
// (force: always) and recording how it went: the time and the code of the error in the table,
// the key when a signature newly pins one.
//
// A fetch is one per source at a time and does not belong to the request that started it: a
// request that is cancelled leaves it running, and it never records the cancellation as the
// source's fault. A page (not force) is not made to wait for a source it already knows: it
// gets the old state at once, and the fetch brings the new one for the next ask; for a source
// it does not know yet it waits a few seconds at most. An install or a refresh (force) waits
// for the answer.
func (m *Manager) RefreshSource(ctx context.Context, q SourceStore, s db.AddonSource, force bool, accept string) SourceState {
	cached, have := m.Source(s.ID)
	if have && !force && m.now().Sub(cached.At) < sourceTTL(s.Url, cached) {
		return cached
	}
	f := m.fetchFlight(ctx, q, s, accept)
	if have && !force {
		return cached
	}
	var late <-chan time.Time
	if !force {
		t := time.NewTimer(sourceWait)
		defer t.Stop()
		late = t.C
	}
	select {
	case <-f.done:
		return f.st
	case <-ctx.Done():
	case <-late:
	}
	// Nothing is known yet: no entries, and no fault of the source to show.
	return cached
}

func (m *Manager) fetchFlight(ctx context.Context, q SourceStore, s db.AddonSource, accept string) *sourceFlight {
	m.mu.Lock()
	// An accept is the admin's own ask and is not folded into a fetch that does not carry it.
	if f, ok := m.flights[s.ID]; ok && accept == "" {
		m.mu.Unlock()
		return f
	}
	f := &sourceFlight{done: make(chan struct{})}
	m.flights[s.ID] = f
	m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	go func() {
		f.st = m.fetchAndRecord(ctx, q, s, accept)
		m.mu.Lock()
		if m.flights[s.ID] == f {
			delete(m.flights, s.ID)
		}
		m.mu.Unlock()
		close(f.done)
	}()
	return f
}

// fetchAndRecord fetches the source and keeps the outcome. A key that changed leaves no entries
// to install; a failure of the network keeps the last good ones.
func (m *Manager) fetchAndRecord(ctx context.Context, q SourceStore, s db.AddonSource, accept string) SourceState {
	prev, _ := m.Source(s.ID)
	doc, err := m.FetchSource(ctx, s.Url, SourcePin{Key: s.Key, Accept: accept, Unsigned: s.Key == ""})
	st := SourceState{Doc: doc, Err: err, At: m.now()}
	if err != nil {
		st.Fails = prev.Fails + 1
		st.Doc = SourceDoc{Skipped: doc.Skipped}
		var kc *KeyChangedError
		switch {
		case errors.As(err, &kc):
			st.Doc.Key = kc.Key // for the fingerprint the admin may accept
		case errors.Is(err, ErrSourceUnreachable) && prev.Offered():
			st.Doc = prev.Doc
		}
		m.log.Warn("addons: source", "id", s.ID, "url", s.Url, "err", SourceCode(err))
	}
	m.mu.Lock()
	m.sources[s.ID] = st
	m.mu.Unlock()
	code := ""
	if err != nil {
		code = SourceCode(err)
	}
	// Of a source with an index of protocol 3 the row tells how that one was read (v3index).
	if s.Format != FormatV3 {
		if err := q.SetAddonSourceFetch(ctx, db.SetAddonSourceFetchParams{ID: s.ID, FetchedAt: st.At.Unix(), Error: code}); err != nil {
			m.log.Warn("addons: record source fetch", "id", s.ID, "err", err)
		}
	}
	if st.Err == nil && st.Doc.Key != s.Key {
		if err := q.SetAddonSourceKey(ctx, db.SetAddonSourceKeyParams{ID: s.ID, Key: st.Doc.Key}); err != nil {
			m.log.Warn("addons: record source key", "id", s.ID, "err", err)
		}
	}
	return st
}

// SourceEntries is the entries a source lists now.
type SourceEntries struct {
	ID      int64
	Entries []Entry
}

// Owners says who holds each addon id: 0 is the panel's own (the official catalog, and what
// is installed with no source), a number is a source. An id an installed addon came from is
// that source's, then an id a source claimed (the first to list it keeps it; the claims are
// stored). An entry of a source is offered only under an id its source holds.
func Owners(taken map[string]bool, origins, claims map[string]int64) map[string]int64 {
	owner := map[string]int64{}
	for id := range taken {
		owner[id] = 0
	}
	for _, held := range []map[string]int64{origins, claims} {
		for id, src := range held {
			if _, ok := owner[id]; !ok {
				owner[id] = src
			}
		}
	}
	return owner
}
