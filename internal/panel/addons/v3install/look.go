package v3install

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/addonkv"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// look is a version as the panel stands to it: what the window is built from, and the installation
// that takes the version.
type look struct {
	input v3consent.WindowInput
	// target is the installation it updates, nil for a new one, and chain the fingerprints the
	// installation takes the version by (v3auth.Approval.ChainFPs).
	target *v3store.InstallCard
	chain  []string
	// previous are the installations whose data a new one may get.
	previous []predecessor
}

// look judges the version of r and reads what its window is built from, through q: the same in the
// transaction of an approval as for a window. It asks no network.
func (s *Service) look(ctx context.Context, q *db.Queries, r Request) (look, error) {
	now := s.d.Now()
	if err := judge(r.Version, r.Indexes, now); err != nil {
		return look{}, err
	}
	target, chain, err := s.target(ctx, q, r, now)
	if err != nil {
		return look{}, err
	}
	l := look{target: target, chain: chain, input: v3consent.WindowInput{Version: r.Version, HostFeatures: s.d.HostFeatures(), Choices: r.Choices}}
	if r.Version.Kind == v3auth.SourceLocal { // the developer mode is of the admin's own addons alone (§2.8)
		if l.input.DevUntil, err = s.d.Grants.DevModeUntil(ctx, q, r.By); err != nil {
			return look{}, err
		}
		l.input.Build = s.buildOf(r.Version)
	}
	if err := s.readPanel(ctx, q, &l.input); err != nil {
		return look{}, err
	}
	if target == nil {
		if l.previous, err = s.previous(ctx, q, r.Version); err != nil {
			return look{}, err
		}
		for _, p := range l.previous {
			l.input.Previous = append(l.input.Previous, p.Previous)
		}
	}
	if target != nil && target.Current != nil {
		l.input.Installed, err = s.installed(ctx, q, *target)
	}
	return l, err
}

// judge refuses a version the documents of trust speak against, those out of date too (Р34), and any
// while one of them that has a say on it is out of date by now or was not read.
func judge(v v3trust.Verified, indexes []*v3trust.Index, now time.Time) error {
	decision, err := v3trust.InstallVerdict(v.Build(), now, indexes...)
	if refused := decision.Refusal(); refused != nil { // what is known counts before what is not
		return refused
	}
	return err
}

// target is the installation the version of r is of, nil for none.
func (s *Service) target(ctx context.Context, q *db.Queries, r Request, now time.Time) (*v3store.InstallCard, []string, error) {
	cards, err := s.d.Grants.Cards(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	v := r.Version
	cards = slices.DeleteFunc(cards, func(c v3store.InstallCard) bool {
		return c.Install.Ref != v.Ref || r.IID != "" && c.Install.IID != r.IID
	})
	switch {
	case len(cards) == 0 && r.IID != "":
		return nil, nil, v3auth.ErrNotFound
	case len(cards) == 0:
		return nil, nil, nil
	}
	// The one of the very key comes before those the key's chain leads to.
	slices.SortStableFunc(cards, func(a, b v3store.InstallCard) int { return ofKey(b, v) - ofKey(a, v) })
	keys, err := publisherKeys(ctx, q, cards, v)
	if err != nil {
		return nil, nil, err
	}
	for i, c := range cards {
		installed := v3trust.Installed{FP: c.PublisherFP, Key: keys[c.Install.IID], Former: c.FormerFPs}
		chain, err := v3trust.ChainFPs(v, installed, now, r.Indexes...)
		switch {
		case err == nil && !cameFrom(cards[i].Install, v):
			return nil, nil, &ElsewhereError{IID: cards[i].Install.IID}
		case err == nil:
			return &cards[i], chain, nil
		case r.IID != "" || !otherPublisher(err):
			return nil, nil, err
		}
	}
	return nil, nil, nil
}

func ofKey(c v3store.InstallCard, v v3trust.Verified) int {
	if c.PublisherFP == v.PublisherFP {
		return 1
	}
	return 0
}

func cameFrom(inst v3auth.Install, v v3trust.Verified) bool {
	return inst.SourceKind == v.Kind && inst.SourceID == v.SourceID
}

// otherPublisher: the version is another publisher's to the installation, or it cannot follow its key,
// which was revoked: under the new one it is a new installation (§2.6).
func otherPublisher(err error) bool {
	var refused *spec.InstallError
	return errors.As(err, &refused) && (refused.Code == spec.CodePublisherMismatch || refused.Code == v3trust.CodePublisherRevoked)
}

// publisherKeys are the keys the installations of cards belong to, by iid, from the manifests they
// signed: a chain of rotations has its first key by the fingerprint alone. None is read for v's own key.
func publisherKeys(ctx context.Context, q *db.Queries, cards []v3store.InstallCard, v v3trust.Verified) (map[string]ed25519.PublicKey, error) {
	var iids []string
	for _, c := range cards {
		if c.PublisherFP != v.PublisherFP {
			iids = append(iids, c.Install.IID)
		}
	}
	if len(iids) == 0 {
		return nil, nil
	}
	rows, err := q.ListInstallPublisherManifests(ctx, iids)
	if err != nil {
		return nil, fmt.Errorf("v3install: the publishers' keys of %s: %w", v.Ref, err)
	}
	keys := map[string]ed25519.PublicKey{}
	for _, r := range rows {
		// One this panel no longer reads tells no key: the chain has to do without it.
		m, err := manifest.Parse(r.Body)
		if err != nil || m.Publisher == nil {
			continue
		}
		if key, err := addontrust.ParsePublisherKey(m.Publisher.Key); err == nil {
			keys[r.Iid] = key
		}
	}
	return keys, nil
}

// readPanel reads what the panel itself brings to a window: its names, its tariffs and the quota of KV.
func (s *Service) readPanel(ctx context.Context, q *db.Queries, in *v3consent.WindowInput) error {
	set := settings.New(q)
	var err error
	if in.PanelHosts, err = panelHosts(ctx, set); err != nil {
		return err
	}
	if in.KVLimitMiB, _, err = addonkv.LimitMiB(ctx, set); err != nil {
		return fmt.Errorf("v3install: the quota of KV: %w", err)
	}
	tariffs, err := q.ListTariffs(ctx)
	if err != nil {
		return fmt.Errorf("v3install: tariffs: %w", err)
	}
	for _, t := range tariffs {
		in.Tariffs = append(in.Tariffs, v3consent.ConsentOption{ID: t.ID, Name: t.Name})
	}
	return nil
}

// panelHosts are the names the panel answers at, the former ones too: no secret goes to them (§9.3).
func panelHosts(ctx context.Context, set *settings.Settings) ([]string, error) {
	address, err := set.Address(ctx)
	if err != nil {
		return nil, fmt.Errorf("v3install: the panel's names: %w", err)
	}
	former, err := set.Formers(ctx)
	if err != nil {
		return nil, fmt.Errorf("v3install: the panel's former names: %w", err)
	}
	names := []string{address.Domain, address.SubDomain, address.AddonsDomain, address.PublicHost}
	for _, f := range former {
		names = append(names, f.Name)
	}
	var hosts []string
	for _, name := range names {
		if name = settings.FormerName(name); name != "" && !slices.Contains(hosts, name) {
			hosts = append(hosts, name)
		}
	}
	return hosts, nil
}

func (s *Service) installed(ctx context.Context, q *db.Queries, card v3store.InstallCard) (*v3consent.Installed, error) {
	in := &v3consent.Installed{Version: card.Install.Version, Grant: *card.Install.Grant, Next: card.Install.Next, Manifest: card.Current.Manifest, PublicChats: card.Install.PublicChats}
	if s.d.Settings == nil {
		return in, nil
	}
	var err error
	if in.Settings, err = s.d.Settings(ctx, q, card.Install.IID); err != nil {
		return nil, fmt.Errorf("v3install: the settings of %q: %w", card.Install.IID, err)
	}
	return in, nil
}
