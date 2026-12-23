package v3index

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store/db"
)

// Codes of what is wrong with the index of a source, besides those of the way out to it and of
// protocol 2 (addons.SourceCode).
const (
	codeRolledBack  = "source_rolled_back"
	codeTermInvalid = "source_term_invalid"
	codeStale       = "source_stale"
)

// SourceCode is the code of what is wrong with a source, for its row, the admin's page and the
// answer to an install from it; "" for nil and for a source that has no index of protocol 3.
func SourceCode(err error) string {
	var refused *spec.InstallError
	switch {
	case err == nil, errors.Is(err, ErrAbsent):
		return ""
	case errors.Is(err, v3trust.ErrRolledBack):
		return codeRolledBack
	case errors.Is(err, v3trust.ErrTerm):
		return codeTermInvalid
	case errors.Is(err, v3trust.ErrSignature):
		return addons.ErrSourceSignature.Error()
	case errors.As(err, &refused) && refused.Code == v3trust.CodeCatalogStale:
		return codeStale
	}
	var broken *v3trust.DocumentError
	if errors.As(err, &broken) {
		return addons.ErrSourceBadAnswer.Error()
	}
	return addons.SourceCode(err)
}

// recordOf is the name of the record of a source on the disk.
func recordOf(sourceID int64) string { return "source-" + strconv.FormatInt(sourceID, 10) }

// sourcePlaces are the sources there are now, by their id. What was held of those that are gone is
// let go.
func (x *Index) sourcePlaces(ctx context.Context) ([]*place, error) {
	rows, err := x.rows.ListAddonSources(ctx)
	if err != nil {
		return nil, err
	}
	var places []*place
	held := map[int64]bool{}
	for _, s := range rows {
		p, err := x.sourcePlace(s)
		if err != nil {
			continue // an address the panel no longer goes to: its page says so (SourceStates)
		}
		held[s.ID] = true
		places = append(places, p)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for id := range x.sources {
		if !held[id] {
			delete(x.sources, id)
		}
	}
	return places, nil
}

// sourcePlace is the place of a source: the one held while its address and its key are the same.
func (x *Index) sourcePlace(s db.AddonSource) (*place, error) {
	key, keyText := sourceKey(s)
	x.mu.Lock()
	defer x.mu.Unlock()
	if p := x.sources[s.ID]; p != nil && p.row.Url == s.Url && p.keyText() == keyText {
		if s.KeyV3 != "" {
			p.setPinned()
		}
		return p, nil
	}
	root, err := x.net.SourceFile(s.Url, v3trust.RootFile)
	if err != nil {
		return nil, err
	}
	o := v3trust.Source(s.ID, key)
	o.SeqFloor = s.Seq
	p := newPlace(o, root, recordOf(s.ID))
	p.row, p.pinned = s, s.KeyV3 != ""
	x.sources[s.ID] = p
	return p, nil
}

// sourceKey is the key an index of protocol 3 of the source must be signed with, and its text: the
// one pinned for it, else the one its file of protocol 2 is pinned to, which vouches for both
// alike. nil and "" for a source that has given no key yet.
func sourceKey(s db.AddonSource) (ed25519.PublicKey, string) {
	if s.KeyV3 != "" {
		if key, err := addontrust.ParsePublisherKey(s.KeyV3); err == nil {
			return key, s.KeyV3
		}
		return nil, ""
	}
	if key, ok := addons.ParseSourceKey(s.Key); ok {
		return key, v3trust.KeyText(key)
	}
	return nil, ""
}

func (p *place) keyText() string {
	if len(p.origin.Key) == 0 {
		return ""
	}
	return v3trust.KeyText(p.origin.Key)
}

// otherSigner tells a source that has changed its key from one whose signature does not hold,
// which err is about: the index names another key, and that one signed it. An index without a
// key in it at a source without one is one the admin has to bring the key of.
func otherSigner(p *place, b, sig []byte, now time.Time, err error) error {
	if !p.isSource() || !errors.Is(err, v3trust.ErrSignature) {
		return err
	}
	key, keyErr := v3trust.SourceKey(b)
	switch {
	case keyErr != nil:
		return keyErr // no index at all, whatever its signature
	case key == nil && len(p.origin.Key) == 0:
		return addons.ErrSourceKeyNeeded
	case key == nil || key.Equal(p.origin.Key):
		return err
	}
	if _, namedErr := v3trust.VerifyRoot(v3trust.Source(p.SourceID, key), b, sig, v3trust.Seen{}, now); namedErr != nil {
		return namedErr
	}
	return &addons.KeyChangedError{Key: v3trust.KeyText(key)}
}

// recordSource keeps in the row of a source how its index was read: the key on the first one that
// holds, the newest seq, and of a source of protocol 3 the time and what is wrong.
func (x *Index) recordSource(ctx context.Context, p *place, c *chain, readErr error) {
	if p.SourceID == 0 {
		return // an address that is being looked at: no source yet (Probe)
	}
	if readErr == nil {
		if err := x.recordTaken(ctx, p, c.root.Seq); err != nil {
			x.log.Warn("addons: record the index of a source", "id", p.SourceID, "err", err)
		}
	}
	if !p.isPinned() {
		return // the row is still about its file of protocol 2
	}
	if err := x.rows.SetAddonSourceFetch(ctx, db.SetAddonSourceFetchParams{ID: p.SourceID, FetchedAt: x.now().Unix(), Error: SourceCode(readErr)}); err != nil {
		x.log.Warn("addons: record the read of a source", "id", p.SourceID, "err", err)
	}
}

// recordTaken pins the key of p when the row has none yet and raises the row's seq.
func (x *Index) recordTaken(ctx context.Context, p *place, seq int64) error {
	if !p.isPinned() {
		if err := x.pin(ctx, p.SourceID, p.keyText(), ""); err != nil {
			return err
		}
		p.setPinned()
		x.log.Info("addons: a source has an index of protocol 3, signed with the key of its file of protocol 2", "id", p.SourceID)
	}
	return x.rows.RaiseAddonSourceSeq(ctx, db.RaiseAddonSourceSeqParams{ID: p.SourceID, Seq: seq, KeyV3: p.keyText()})
}

func (p *place) setPinned() {
	p.mu.Lock()
	p.pinned = true
	p.mu.Unlock()
}

func (p *place) isPinned() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pinned
}

// ErrPinnedSince: the source is gone, or has another key than the one the caller saw.
var ErrPinnedSince = errors.New("v3index: the source has another key by now, or is gone")

// ErrKeyNotTaken: the admin takes a key by an index that could not be read. SourceCode of the error is why.
var ErrKeyNotTaken = errors.New("v3index: the new key is not taken, the index was not read")

func (x *Index) pin(ctx context.Context, id int64, key, was string) error {
	n, err := x.rows.PinAddonSourceV3(ctx, db.PinAddonSourceV3Params{ID: id, KeyV3: key, Was: was})
	if err == nil && n == 0 {
		err = ErrPinnedSince
	}
	return err
}

// SourceState is a source as the admin's page shows what it has of protocol 3.
type SourceState struct {
	PlaceFreshness
	// NewKey is the key the source signs with now when it is not the pinned one, as the documents
	// write a key: nothing of the source is offered until the admin takes it (RefreshSource). Err is
	// still how the last read went, which may have failed for another reason.
	NewKey string
	// Entries are what it offers, Skipped what is left out and why.
	Entries []Entry
	Skipped []addons.SourceSkip
}

// Code is the code of what is wrong with the source, "" for nothing.
func (s SourceState) Code() string {
	if s.Err == nil && s.State == StateStale {
		return codeStale
	}
	return SourceCode(s.Err)
}

// SourceStates are the states of the sources given, by id. One that has not been read yet is waited
// for as long as a page may wait.
func (x *Index) SourceStates(ctx context.Context, rows []db.AddonSource) map[int64]SourceState {
	states := make([]SourceState, len(rows))
	each(len(rows), func(i int) {
		p, err := x.sourcePlace(rows[i])
		if err != nil {
			states[i] = SourceState{PlaceFreshness: PlaceFreshness{Place: Place{Kind: v3auth.SourceThirdParty, SourceID: rows[i].ID}, State: StateUnread, Err: err}}
			return
		}
		wait, cancel := context.WithTimeout(ctx, x.pageWait)
		defer cancel()
		x.await(wait, p, x.registry)
		states[i] = x.sourceState(wait, p)
	})
	byID := make(map[int64]SourceState, len(rows))
	for i, s := range rows {
		byID[s.ID] = states[i]
	}
	return byID
}

// sourceState is the state of p by what is at hand. ctx bounds the look at the entries whose
// namespace the registry has.
func (x *Index) sourceState(ctx context.Context, p *place) SourceState {
	s := SourceState{PlaceFreshness: x.freshness(p, x.now()), NewKey: p.recorded().NewKey}
	if s.NewKey != "" {
		return s
	}
	if c := p.atHand(); c != nil {
		s.Entries, s.Skipped = x.sourceEntries(ctx, p, c)
	}
	return s
}

// RefreshSource reads the index of the source s again now and gives its state: a read that fails is
// what the state tells, and no error. accept is the fingerprint of the key the source signs with
// now, which the admin has compared with its owner, "" for none: that very key takes the place
// of the pinned one, and the count of seq starts anew. With accept a read that fails is ErrKeyNotTaken:
// the admin is not left to think that the key was taken.
func (x *Index) RefreshSource(ctx context.Context, s db.AddonSource, accept string) (SourceState, error) {
	p, err := x.sourcePlace(s)
	if err != nil {
		return SourceState{PlaceFreshness: PlaceFreshness{Place: Place{Kind: v3auth.SourceThirdParty, SourceID: s.ID}, State: StateUnread, Err: err}}, nil
	}
	err = x.refresh(ctx, p)
	var changed *addons.KeyChangedError
	if errors.As(err, &changed) && accept != "" && accept == Fingerprint(changed.Key) {
		if err := x.pin(ctx, s.ID, changed.Key, s.KeyV3); err != nil {
			return SourceState{}, err
		}
		s.KeyV3, s.Format, s.Seq = changed.Key, addons.FormatV3, 0
		if p, err = x.sourcePlace(s); err != nil {
			return SourceState{}, err
		}
		_ = x.refresh(ctx, p) // how it went the state says
	}
	if ctx.Err() != nil {
		return SourceState{}, ctx.Err()
	}
	x.tell(p)
	if accept != "" && err != nil && changed == nil && !errors.Is(err, ErrAbsent) {
		return SourceState{}, fmt.Errorf("%w: %w", ErrKeyNotTaken, err)
	}
	wait, cancel := context.WithTimeout(ctx, x.pageWait)
	defer cancel()
	return x.sourceState(wait, p), nil
}

// ForgetSource lets go of what is held of a source that was removed.
func (x *Index) ForgetSource(id int64) {
	x.mu.Lock()
	delete(x.sources, id)
	x.mu.Unlock()
	if err := x.disk.forget(recordOf(id)); err != nil {
		x.log.Warn("addons: forget a source of protocol 3", "id", id, "err", err)
	}
}

// Fingerprint is the fingerprint of a key as the documents write one, "" for what is no key.
func Fingerprint(key string) string {
	pub, err := addontrust.ParsePublisherKey(key)
	if err != nil {
		return ""
	}
	return addontrust.Fingerprint(pub)
}

// Offer is an index of protocol 3 at an address the admin wants to add as a source, verified: what
// the row of the source is made of and what it would offer.
type Offer struct {
	// URL is the address of the index, to keep the source under; a repository stays one.
	URL, Title string
	// Key signed the index, as the documents write a key.
	Key     string
	Seq     int64
	Entries []Entry
	Skipped []addons.SourceSkip
}

// Probe looks for an index of protocol 3 at an address, canonical as addons.Manager gives it: ErrAbsent
// when there is none, and what is there may be of protocol 2. key is the key the admin expects,
// nil for none: then the index says itself what it is signed with, and the admin compares the
// fingerprint. Nothing is kept of it.
func (x *Index) Probe(ctx context.Context, address string, key ed25519.PublicKey) (Offer, error) {
	root, err := x.net.SourceFile(address, v3trust.RootFile)
	if err != nil {
		return Offer{}, err
	}
	// The admin waits for all of it: for the index, the registry and the docs of both.
	ctx, cancel := context.WithTimeout(ctx, x.readTimeout)
	defer cancel()
	p := newPlace(v3trust.Source(0, key), root, "")
	err = x.refresh(ctx, p)
	var named *addons.KeyChangedError
	if errors.As(err, &named) && len(key) == 0 {
		if key, err = addontrust.ParsePublisherKey(named.Key); err != nil {
			return Offer{}, err
		}
		p = newPlace(v3trust.Source(0, key), root, "")
		err = x.refresh(ctx, p)
	}
	if err != nil {
		return Offer{}, err
	}
	c := p.atHand()
	if err := c.index().CheckFresh(x.now()); err != nil {
		return Offer{}, err
	}
	o := Offer{URL: root, Title: x.net.SourceTitle(address), Key: v3trust.KeyText(key), Seq: c.root.Seq}
	if addons.IsRepository(address) {
		o.URL = address
	}
	x.await(ctx, x.registry)
	o.Entries, o.Skipped = x.sourceEntries(ctx, p, c)
	return o, nil
}
