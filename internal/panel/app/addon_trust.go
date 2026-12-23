package app

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// addonTrustEvery is how often what is installed is judged when no index brings anything new: a version
// approved meanwhile, and a doc that could not be read before.
const addonTrustEvery = 10 * time.Minute

// addonTrust is the scanner of trust (spec §2.7): it holds what is installed to the indexes of the
// catalog, the registry and the sources, suspends the builds they revoke and has an installation follow
// its publisher to a new key (§2.6). One worker of the panel runs it.
type addonTrust struct {
	st *store.Store
	// atHand is the indexes the panel has, with no wait for the network (v3index.Index.AtHand), and read
	// brings the docs of refs into them, each place's with a call of came (v3index.Index.Read).
	atHand func(ctx context.Context) ([]*v3trust.Index, error)
	read   func(ctx context.Context, came func(), refs ...string) error
	grants *v3store.Grants
	log    *slog.Logger
	now    func() time.Time
	// What the admin is told of.
	tellSuspended func(ctx context.Context, n addonSuspension)
	tellRotated   func(ctx context.Context, n addonRotation)

	// wake asks for a scan and for what the indexes lack to be read, and came for a scan of what a read
	// has brought.
	wake, came chan struct{}
	// refused is why an installation did not follow its publisher, by iid: said once, not at every scan.
	refused map[string]string
}

// addonTrust wires the scanner to the index, which wakes it when it has read something new.
func (w *wiring) addonTrust() {
	p := w.p
	if p.addonIndex == nil {
		return
	}
	scanner := &addonTrust{st: w.st, atHand: p.addonIndex.AtHand, read: p.addonIndex.Read, grants: p.AddonGrants, log: w.o.Log, now: w.o.Now,
		tellSuspended: p.tellAdminOfAddonSuspension, tellRotated: p.tellAdminOfAddonRotation, wake: make(chan struct{}, 1), came: make(chan struct{}, 1)}
	p.addonIndex.OnChange(scanner.Wake)
	p.addonV3Workers = append(p.addonV3Workers, scanner.Run)
}

// Wake asks for a scan and does not wait for it. One asked for during another follows it.
func (s *addonTrust) Wake() { leaveWord(s.wake) }

// leaveWord leaves a word in c, unless there is one.
func leaveWord(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// Run scans when it is woken, which the index does once it has read what there is at the start of the
// panel, and every addonTrustEvery until ctx ends. It goes by the indexes at hand at once, and again as
// the docs they lack come from each place: a source is a stranger's, and one that is slow to answer
// holds up no revocation the panel knows of.
func (s *addonTrust) Run(ctx context.Context) {
	tick := time.NewTicker(addonTrustEvery)
	defer tick.Stop()
	var reads sync.WaitGroup
	defer reads.Wait()
	for {
		lacking := true
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-tick.C:
		case <-s.came:
			lacking = false
		}
		refs, err := s.scan(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Error("addons v3: what is installed is not judged by the indexes in full", "err", err)
		}
		if lacking && len(refs) > 0 {
			reads.Go(func() {
				if err := s.read(ctx, func() { leaveWord(s.came) }, refs...); err != nil && ctx.Err() == nil {
					s.log.Error("addons v3: the docs of what is installed are not read", "err", err)
				}
			})
		}
	}
}

// judgedInstall is an installation with the builds its grant is for.
type judgedInstall struct {
	iid, ref    string
	publisherFP string
	place       v3index.Place
	builds      []judgedBuild // current first
}

// judgedBuild is the build of a slot and what the indexes say against it.
type judgedBuild struct {
	manifest, version, signer string
	decision                  v3trust.Decision
}

// scan judges everything installed once by the indexes at hand, and gives the refs it is of. A repeat
// over the same indexes changes nothing. The error is of the database; one installation it is about
// holds up no other.
func (s *addonTrust) scan(ctx context.Context) ([]string, error) {
	installs, err := s.installs(ctx)
	if err != nil || len(installs) == 0 {
		return nil, err
	}
	refs := make([]string, len(installs))
	for i, inst := range installs {
		refs[i] = inst.ref
	}
	slices.Sort(refs)
	refs = slices.Compact(refs)
	indexes, err := s.atHand(ctx)
	if err != nil {
		return refs, err
	}
	now := s.now()
	var follow sync.WaitGroup
	defer follow.Wait()
	var errs []error
	for _, inst := range installs {
		if err := s.suspend(ctx, inst, now, indexes, &follow); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, s.followPublishers(ctx, installs, now, indexes))
	return refs, errors.Join(errs...)
}

// installs are the installations with a grant, by one query.
func (s *addonTrust) installs(ctx context.Context) ([]judgedInstall, error) {
	rows, err := s.st.Q.ListAddonBuildsToJudge(ctx)
	if err != nil {
		return nil, fmt.Errorf("the builds installed: %w", err)
	}
	var out []judgedInstall
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].iid != r.Iid {
			out = append(out, judgedInstall{iid: r.Iid, ref: r.Ref, publisherFP: r.PublisherFp,
				place: v3index.Place{Kind: v3auth.SourceKind(r.SourceKind), SourceID: r.SourceID.Int64}})
		}
		inst := &out[len(out)-1]
		inst.builds = append(inst.builds, judgedBuild{manifest: r.ManifestSha256, version: r.Version, signer: r.SignerFp})
	}
	return out, nil
}

// suspend suspends the builds of inst that indexes speak against, in one transaction of its own. Once
// it commits no request of theirs gets in; the admin hears of the build that lost its approval by it, not
// of one he has heard of before, and what is outside the database (the host, which may take seconds to
// stop an addon) follows in follow.
func (s *addonTrust) suspend(ctx context.Context, inst judgedInstall, now time.Time, indexes []*v3trust.Index, follow *sync.WaitGroup) error {
	verdicts := s.verdicts(inst, now, indexes)
	if len(verdicts) == 0 {
		return nil
	}
	var done v3auth.Suspension
	var told judgedBuild
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		done, told = v3auth.Suspension{}, judgedBuild{} // the transaction may run again
		for _, v := range verdicts {
			one, err := s.grants.SuspendBuilds(ctx, q, inst.iid, v.Verdict)
			if err != nil {
				return err
			}
			if one.Changed && done.Slot == "" {
				told = v.build(one.ManifestSHA256)
			}
			done = done.And(one)
		}
		return nil
	})
	switch {
	case errors.Is(err, v3auth.ErrNotFound):
		return nil // removed meanwhile
	case err != nil:
		return fmt.Errorf("suspend %s: %w", inst.iid, err)
	case !done.Changed:
		return nil
	}
	s.log.Warn("addons v3: an addon is suspended by an index", "addon", inst.iid, "version", told.version, "reason", told.decision.Reason, "by", told.decision.By)
	if done.Slot != "" {
		follow.Go(func() {
			s.tellSuspended(ctx, addonSuspension{iid: inst.iid, ref: inst.ref, build: told, inForce: done.Slot == v3auth.SlotCurrent, at: now})
		})
	}
	follow.Go(func() {
		if err := s.grants.AfterSuspend(ctx, inst.iid, done); err != nil {
			s.log.Warn("addons v3: a suspended addon is not stopped yet", "addon", inst.iid, "err", err)
		}
	})
	return nil
}

// buildVerdict is a verdict with the builds the scan found it holds for, that in force first.
type buildVerdict struct {
	v3auth.Verdict
	builds []judgedBuild
}

// build is the one of manifest. Another build took its slot since the scan looked when there is none, and
// the first stands for it.
func (v buildVerdict) build(manifest string) judgedBuild {
	return v.builds[max(0, slices.IndexFunc(v.builds, func(b judgedBuild) bool { return b.manifest == manifest }))]
}

// verdicts are what indexes say against the builds of inst, one a reason. By a revoked key the verdict
// names the key, which holds for whatever it signed.
func (s *addonTrust) verdicts(inst judgedInstall, now time.Time, indexes []*v3trust.Index) []buildVerdict {
	var verdicts []buildVerdict
	for _, b := range inst.builds {
		var err error
		b.decision, err = v3trust.Verdict(v3trust.Build{Kind: inst.place.Kind, SourceID: inst.place.SourceID, Ref: inst.ref,
			Version: b.version, SignerFP: b.signer}, now, indexes...)
		if err != nil {
			// The index has written down why it could not read the doc. What is known counts all the same.
			s.log.Debug("addons v3: a build is judged without the doc of its addon", "addon", inst.iid, "version", b.version, "err", err)
		}
		if b.decision.Reason == "" {
			continue
		}
		i := slices.IndexFunc(verdicts, func(v buildVerdict) bool { return v.Reason == b.decision.Reason })
		if i < 0 {
			i = len(verdicts)
			verdicts = append(verdicts, buildVerdict{Verdict: v3auth.Verdict{Reason: b.decision.Reason}})
		}
		v := &verdicts[i]
		v.builds = append(v.builds, b)
		if v.Reason == v3auth.SuspendKeyRevoked {
			v.Keys = append(v.Keys, b.signer)
		} else {
			v.Manifests = append(v.Manifests, b.manifest)
		}
	}
	return verdicts
}

// followPublishers has every installation whose publisher changed the key follow it.
func (s *addonTrust) followPublishers(ctx context.Context, installs []judgedInstall, now time.Time, indexes []*v3trust.Index) error {
	var moving []judgedInstall
	docs, keys := map[string]*v3trust.Document{}, map[string]ed25519.PublicKey{}
	var first []string // those of a key the chain has by its fingerprint alone
	for _, inst := range installs {
		doc := ownDoc(inst, now, indexes)
		if doc == nil {
			continue // it may be on its way, and what was refused by it stands
		}
		if inst.publisherFP == "" || addontrust.Fingerprint(doc.Key) == inst.publisherFP {
			delete(s.refused, inst.iid)
			continue
		}
		moving, docs[inst.iid] = append(moving, inst), doc
		if doc.KeyOf(inst.publisherFP) == nil {
			first = append(first, inst.iid)
		}
	}
	if len(moving) == 0 {
		return nil
	}
	errs := []error{s.manifestKeys(ctx, first, keys)}
	for _, inst := range moving {
		chain, err := rotation(inst, docs[inst.iid], keys[inst.iid], now, indexes)
		if err != nil {
			s.refuse(inst, err)
			continue
		}
		errs = append(errs, s.move(ctx, inst, chain))
	}
	return errors.Join(errs...)
}

// rotation are the fingerprints of the chain from the key inst has, whose bytes are key when a manifest
// has them, to that of doc's publisher now. A chain to a revoked key is refused, as whoever stole it may
// hold it: no chain leads on from a revoked key, so the installation would never follow its publisher to
// the next.
func rotation(inst judgedInstall, doc *v3trust.Document, key ed25519.PublicKey, now time.Time, indexes []*v3trust.Index) ([]string, error) {
	chain, err := v3trust.VerifyRotation(doc, v3trust.Installed{FP: inst.publisherFP, Key: key}, now, indexes...)
	if err != nil {
		return nil, err
	}
	to := chain[len(chain)-1]
	// What the doc of another index says of versions is no matter here: a key is revoked by a root.
	d, _ := v3trust.Verdict(v3trust.Build{Kind: inst.place.Kind, SourceID: inst.place.SourceID, Ref: inst.ref,
		Version: inst.builds[0].version, SignerFP: to}, now, indexes...)
	if d.Reason == v3auth.SuspendKeyRevoked {
		return nil, d.Refusal()
	}
	return chain, nil
}

// ownDoc is the doc of inst's addon in the index it was installed from, nil when that is out of date or
// has none at hand.
func ownDoc(inst judgedInstall, now time.Time, indexes []*v3trust.Index) *v3trust.Document {
	for _, x := range indexes {
		if x.CheckFresh(now) != nil { // of one that is Unread there is no Root either
			continue
		}
		if o := x.Root.Origin; o.Kind == inst.place.Kind && o.SourceID == inst.place.SourceID {
			return x.Docs[inst.ref]
		}
	}
	return nil
}

// manifestKeys puts the publisher's keys of iids into keys, from the manifests they signed.
func (s *addonTrust) manifestKeys(ctx context.Context, iids []string, keys map[string]ed25519.PublicKey) error {
	if len(iids) == 0 {
		return nil
	}
	rows, err := s.st.Q.ListInstallPublisherManifests(ctx, iids)
	if err != nil {
		return fmt.Errorf("the publishers' keys: %w", err)
	}
	var errs []error
	for _, r := range rows {
		m, err := manifest.Parse(r.Body)
		if err != nil {
			errs = append(errs, fmt.Errorf("the manifest of %s: %w", r.Iid, err))
			continue
		}
		if keys[r.Iid], err = addontrust.ParsePublisherKey(m.Publisher.Key); err != nil {
			errs = append(errs, fmt.Errorf("the publisher's key of %s: %w", r.Iid, err))
		}
	}
	return errors.Join(errs...)
}

// move has inst go over to its publisher's key now, the last of chain.
func (s *addonTrust) move(ctx context.Context, inst judgedInstall, chain []string) error {
	var moved bool
	to := chain[len(chain)-1]
	err := s.st.Tx(ctx, func(q *db.Queries) (err error) {
		moved, err = s.grants.MovePublisher(ctx, q, inst.iid, chain)
		return err
	})
	if err != nil {
		return err
	}
	if !moved {
		s.refuse(inst, errors.New("the ref is installed under the new key as well, or it has moved meanwhile"))
		return nil
	}
	delete(s.refused, inst.iid)
	s.log.Info("addons v3: the publisher of an addon changed the key", "addon", inst.iid, "from", inst.publisherFP, "to", to)
	s.tellRotated(ctx, addonRotation{iid: inst.iid, ref: inst.ref, to: to})
	return nil
}

// refuse says in the log, once a reason, why inst does not follow its publisher.
func (s *addonTrust) refuse(inst judgedInstall, why error) {
	if s.refused[inst.iid] == why.Error() {
		return
	}
	if s.refused == nil {
		s.refused = map[string]string{}
	}
	s.refused[inst.iid] = why.Error()
	s.log.Warn("addons v3: an addon stays with the publisher's key it has", "addon", inst.iid, "key", inst.publisherFP, "err", why)
}
