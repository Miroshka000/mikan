package api

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// The sources of addons as protocol 3 has them (internal/panel/addons/v3index): an index the source
// signs, whose key is pinned when the admin adds it. Nothing here runs while addons v3 are off
// (Deps.AddonIndex is nil), and the sources are those of protocol 2 then.

// sourcesV3 is what the sources have of protocol 3: how the index of each stands, and which
// installations hold it.
type sourcesV3 struct {
	on     bool // addons v3 are on
	states map[int64]v3index.SourceState
	holds  map[int64][]string // iids by source
}

func (h *handlers) sourcesV3(ctx context.Context, list []db.AddonSource) (sourcesV3, error) {
	v := sourcesV3{on: h.d.AddonIndex != nil}
	var err error
	if v.holds, err = h.sourceInstalls(ctx); err != nil || !v.on {
		return v, err
	}
	v.states = h.d.AddonIndex.SourceStates(ctx, list)
	return v, nil
}

// sourceInstalls are the installations of protocol 3 each source holds: it is not removed under
// them, whether addons v3 are on now or not.
func (h *handlers) sourceInstalls(ctx context.Context) (map[int64][]string, error) {
	rows, err := h.d.Store.Q.ListAddonSourceInstalls(ctx)
	if err != nil {
		return nil, err
	}
	holds := map[int64][]string{}
	for _, r := range rows {
		holds[r.SourceID] = append(holds[r.SourceID], r.Iid)
	}
	return holds, nil
}

// show adds to the view of the source s what it has of protocol 3. The index of protocol 3 is what
// a source with one stands for: its key, its last read and what is wrong with it take the place of
// those of its file of protocol 2, whose entries stay beside.
func (v sourcesV3) show(sv *SourceView, s db.AddonSource) {
	sv.Installed = append(sv.Installed, v.holds[s.ID]...)
	slices.Sort(sv.Installed)
	// Where addons v3 were on and are off again, a source with a file of protocol 2 is one of
	// protocol 2.
	if s.KeyV3 != "" && (v.on || !addons.ReadsV2(s)) {
		sv.Signed, sv.Fingerprint, sv.NewFingerprint, sv.Error = true, v3index.Fingerprint(s.KeyV3), "", s.Error
	}
	state, known := v.states[s.ID]
	if !known {
		return
	}
	// One that has not been read since the panel started stands as its row says.
	if s.KeyV3 != "" && (state.State != v3index.StateUnread || state.Err != nil) {
		sv.Error = state.Code()
	}
	if state.NewKey != "" && (s.KeyV3 != "" || sv.Error == "") {
		// Of a source of protocol 2 it is the first index of protocol 3, with a key the admin has
		// not compared yet: its addons of protocol 2 are offered as before.
		sv.Error, sv.NewFingerprint = state.Code(), v3index.Fingerprint(state.NewKey)
	}
	sv.Entries += len(state.Entries)
	for _, skip := range state.Skipped {
		sv.Skipped = append(sv.Skipped, SourceSkipView{ID: skip.ID, Reason: skip.Reason})
	}
}

// typedSourceKey is the key of a source as the admin typed it in, in the form of either protocol;
// nil for none.
func typedSourceKey(text string) (ed25519.PublicKey, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	key, err := addontrust.ParsePublisherKey(text)
	if err == nil {
		return key, nil
	}
	if key, ok := addons.ParseSourceKey(text); ok {
		return key, nil
	}
	return nil, fieldErr("body.key", "source_key_invalid")
}

// addSourceV3 adds the source at address by its index of protocol 3, or gives nil when there is none
// there: it may be a source of protocol 2 then.
func (h *handlers) addSourceV3(ctx context.Context, st addons.State, address string, key ed25519.PublicKey) (*sourcesOutput, error) {
	if h.d.AddonIndex == nil {
		return nil, nil
	}
	offer, err := h.d.AddonIndex.Probe(ctx, address, key)
	switch {
	case errors.Is(err, v3index.ErrAbsent):
		return nil, nil
	case errors.Is(err, addons.ErrSourceKeyChanged):
		return nil, fieldErr("body.key", v3index.SourceCode(err))
	case err != nil:
		return nil, fieldErr("body.url", v3index.SourceCode(err))
	case len(offer.Entries) == 0:
		return nil, fieldErrValue("body.url", addons.ErrSourceEmpty.Error(), offer.Skipped)
	}
	now := h.d.Now().Unix()
	row, err := h.keepSource(ctx, offer.URL, func(q *db.Queries) (db.AddonSource, error) {
		return q.AddAddonSourceV3(ctx, db.AddAddonSourceV3Params{Url: offer.URL, Title: offer.Title, KeyV3: offer.Key, Seq: offer.Seq,
			AddedBy: sql.NullInt64{Int64: sessionOf(ctx).AdminID, Valid: true}, AddedAt: now, FetchedAt: now})
	})
	if err != nil {
		return nil, err
	}
	refs := make([]string, 0, len(offer.Entries))
	for _, e := range offer.Entries {
		refs = append(refs, e.Ref)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "addon.source.add", "addon_source", strconv.FormatInt(row.ID, 10), map[string]any{"url": row.Url, "title": row.Title,
		"format": addons.FormatV3, "signed": true, "fingerprint": v3index.Fingerprint(row.KeyV3), "entries": refs})
	// It is at hand for the page from now on; how that read goes the page says.
	if _, err := h.d.AddonIndex.RefreshSource(ctx, row, ""); err != nil {
		return nil, err
	}
	v, err := h.sourcesView(ctx, st, h.officialCatalog(ctx), false)
	if err != nil {
		return nil, err
	}
	return &sourcesOutput{Body: v}, nil
}

// keepSource adds the source at url to the table, by insert: one at a time, so that the limit is
// judged by what the other adds left, and no index is there twice under two addresses.
func (h *handlers) keepSource(ctx context.Context, url string, insert func(q *db.Queries) (db.AddonSource, error)) (db.AddonSource, error) {
	var row db.AddonSource
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.LockAddonSources(ctx); err != nil {
			return err
		}
		rows, err := q.ListAddonSources(ctx)
		if err != nil {
			return err
		}
		if len(rows) >= addons.MaxSources {
			return huma.Error409Conflict("source_limit")
		}
		// The same address added at the same moment: the one that got here first stays.
		if slices.ContainsFunc(rows, func(s db.AddonSource) bool { return h.sameSource(s.Url, url) }) {
			return fieldErr("body.url", "source_exists")
		}
		row, err = insert(q)
		return err
	})
	if store.IsUnique(err) {
		return row, fieldErr("body.url", "source_exists")
	}
	return row, err
}

// sameSource says whether two addresses are one source: the same address, or two files next to one
// index of protocol 3 while that is what is read.
func (h *handlers) sameSource(a, b string) bool {
	if a == b || h.d.AddonIndex == nil {
		return a == b
	}
	indexA, errA := h.d.Addons.SourceFile(a, v3trust.RootFile)
	indexB, errB := h.d.Addons.SourceFile(b, v3trust.RootFile)
	return errA == nil && errB == nil && indexA == indexB
}

// refreshSourceV3 reads the source's index of protocol 3 again now. accept is the fingerprint of its
// new key the admin has compared, of protocol 3 alone: when the index cannot be read the key is not
// taken, and the answer is why.
func (h *handlers) refreshSourceV3(ctx context.Context, src db.AddonSource, accept string) error {
	if h.d.AddonIndex == nil {
		return nil
	}
	state, err := h.d.AddonIndex.RefreshSource(ctx, src, accept)
	if errors.Is(err, v3index.ErrPinnedSince) {
		return huma.Error409Conflict(addons.ErrSourceKeyChanged.Error())
	}
	if errors.Is(err, v3index.ErrKeyNotTaken) {
		return huma.Error502BadGateway(v3index.SourceCode(err))
	}
	if err != nil || accept == "" || state.NewKey != "" {
		return err
	}
	now, err := h.d.Store.Q.GetAddonSource(ctx, src.ID)
	if err != nil || now.KeyV3 == src.KeyV3 {
		return err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "addon.source.key", "addon_source", strconv.FormatInt(src.ID, 10),
		map[string]any{"url": src.Url, "format": addons.FormatV3, "from": v3index.Fingerprint(src.KeyV3), "to": v3index.Fingerprint(now.KeyV3)})
	return nil
}
