package v3install

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// featureAddonsV3 is the capability of a host that runs addons v3 (host_features.yaml).
const featureAddonsV3 = "addons-v3"

// Deps are what an installation is made of.
type Deps struct {
	Store  *store.Store
	Grants *v3store.Grants
	// Host runs what is approved, and HostFeatures are the capabilities it reports
	// (v3host.Reader.HostFeatures).
	Host         v3auth.Host
	HostFeatures func() []string
	// Build is the host's record of an image mikan addon build made on this server, by the image's ID
	// (v3host.Reader.Build). nil: there are none.
	Build func(imageID string) (v3host.Build, bool)
	// HostIDs are the ids of v1 and v2 the host has or is asked to run, which no iid takes until the
	// move of each is settled (v3migrate). nil: none.
	HostIDs func() ([]string, error)
	// Moving: the addons of before v3 are being moved, and nothing else is installed meanwhile
	// (v3migrate.Runner.Pending). nil: never.
	Moving func() bool
	// Resolve looks a registry up (addons.CheckRegistry); nil is the system's resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Settings reads what the admin saved in the form of an installation, nil for nothing: the hosts
	// it opens are in the window, with those a version comes to open by it. A nil Settings is a panel
	// that keeps no such form.
	Settings func(ctx context.Context, q *db.Queries, iid string) (map[string]any, error)
	// Seed gives a new installation what an addon of v1 had saved under its iid (v3migrate), in the
	// transaction q that approves it, and tells what takes it back when the approval is undone. nil: such
	// settings wait where they are.
	Seed func(ctx context.Context, q *db.Queries, iid string) (Unseed, error)
	// Identify has the panel learn, outside of any transaction, of which repositories the addons of the
	// registry of v2 were, before a window tells whose data a version of the registry may get. What it does
	// not learn the window has as unknown. nil: nothing is learnt.
	Identify func(ctx context.Context)
	// Explain tells what became of the rights of v2 (v3migrate.Explain); nil tells nothing.
	Explain func(rights []string) []v3consent.PreviousRight
	// Bot turns the bot to an installation whose grant holds it.
	Bot *holder.Holder
	Log *slog.Logger
	Now func() time.Time
}

// Unseed gives back what Seed took for an installation, in the transaction q that deletes it.
type Unseed func(ctx context.Context, q *db.Queries) error

// Service installs, updates and rolls back.
type Service struct{ d Deps }

// New makes a Service of d.
func New(d Deps) *Service { return &Service{d: d} }

// Request is a version an admin looks at or approves.
type Request struct {
	// Version is what his choice of a version, or his own manifest, was verified to.
	Version v3trust.Verified
	// Indexes are the indexes the version is judged by (v3index.Found.Indexes; for an addon of the
	// admin's own v3index.Index.Snapshot).
	Indexes []*v3trust.Index
	// IID is the installation he updates; "" finds the one the version is of, or makes a new one.
	IID string
	// By is the admin, and Choices what he chose in the window.
	By      int64
	Choices v3consent.ConsentChoices
}

// Order is an approval of a window.
type Order struct {
	Request
	// ConsentSHA256 is the hash of the window he saw, and Ack his word on code mikan has not looked at.
	ConsentSHA256 string
	Ack           bool
	// Kept is what he decides on the data of an installation of before (kept.go).
	Kept KeptData
	// TakeHolder: an addon that asks to hold the bot takes it from the one that holds it. Without it such
	// an addon is refused with holder_taken.
	TakeHolder bool
	// Confirm asks what the level of the approval wants, his password for crit (Р10). Its error is
	// the refusal.
	Confirm func(ctx context.Context, danger spec.Danger) error
}

// Done is what an approval came to.
type Done struct {
	IID string
	// Slot is next for an update the host has yet to start, and current for a new installation and
	// for the build in force approved again.
	Slot v3auth.GrantSlot
}

var (
	// ErrNotAcknowledged: the addon is not official, and the admin has not said that he takes code
	// nobody at mikan has looked at (Р33).
	ErrNotAcknowledged = errors.New("v3install: the admin's word on unofficial code is missing")
	// ErrHostFailed: the host did not take the request, and the approval is undone.
	ErrHostFailed = errors.New("v3install: the host did not take the request")
)

// ElsewhereError: the addon is installed from another place than the version comes from.
type ElsewhereError struct{ IID string }

func (e *ElsewhereError) Error() string { return "v3install: installed from another place as " + e.IID }

// Window is the window of consent of a version, or with choices the preview of them, in lang. It
// changes nothing.
func (s *Service) Window(ctx context.Context, r Request, lang spec.Lang) (v3consent.ConsentWindow, error) {
	if s.d.Identify != nil && r.Version.Kind == v3auth.SourceRegistry {
		s.d.Identify(ctx)
	}
	l, err := s.look(ctx, s.d.Store.Q, r)
	if err != nil {
		return v3consent.ConsentWindow{}, err
	}
	if err := s.measure(ctx, s.d.Store.Q, l.input.Previous); err != nil {
		return v3consent.ConsentWindow{}, err
	}
	return v3consent.Build(l.input, lang)
}

// Install carries an approval out (package doc: the order).
func (s *Service) Install(ctx context.Context, o Order) (Done, error) {
	if err := s.ready(); err != nil {
		return Done{}, err
	}
	a, err := s.approve(ctx, s.d.Store.Q, o)
	if err != nil {
		return Done{}, err
	}
	if err := o.Confirm(ctx, a.danger); err != nil {
		return Done{}, err
	}
	if err := s.checkRegistry(ctx, o.Version); err != nil {
		return Done{}, err
	}
	hostIDs, err := s.hostIDs()
	if err != nil {
		return Done{}, err
	}
	var w written
	err = s.d.Store.Tx(ctx, func(q *db.Queries) error {
		w = written{}
		return s.write(ctx, q, o, a.danger, hostIDs, &w)
	})
	if err != nil {
		return Done{}, err
	}
	done := Done{IID: w.iid, Slot: w.slot}
	s.tookOver(ctx, w)
	s.botMoved(ctx, w)
	if w.apply == nil { // it stays stopped until the admin starts it
		return done, nil
	}
	if err := s.d.Host.Apply(ctx, *w.apply); err != nil {
		return done, s.compensate(ctx, w, o.By, err)
	}
	return done, nil
}

// ready refuses while nothing can be installed here.
func (s *Service) ready() error {
	// Asked first: the host tells of what it can do only when it has seen the move done.
	if s.d.Moving != nil && s.d.Moving() {
		return v3auth.ErrMigrationPending
	}
	if s.d.Host == nil || !slices.Contains(s.d.HostFeatures(), featureAddonsV3) {
		return v3auth.ErrHostOutdated
	}
	return nil
}

// hostIDs are the ids of v1 and v2 no iid takes (Deps.HostIDs).
func (s *Service) hostIDs() ([]string, error) {
	if s.d.HostIDs == nil {
		return nil, nil
	}
	ids, err := s.d.HostIDs()
	if err != nil {
		return nil, fmt.Errorf("v3install: the ids the host has: %w", err)
	}
	return ids, nil
}

// approval is what an order approves, as the panel is now.
type approval struct {
	look
	// from is the installation whose place or data the version takes, nil for none.
	from   *predecessor
	record v3auth.GrantRecord
	danger spec.Danger
}

// approve holds the order to the window of now.
func (s *Service) approve(ctx context.Context, q *db.Queries, o Order) (approval, error) {
	l, err := s.look(ctx, q, o.Request)
	if err != nil {
		return approval{}, err
	}
	w, err := v3consent.Build(l.input, spec.LangEn) // the hash is of no language
	switch {
	case buildGone(l.input, err):
		return approval{}, v3auth.ErrStale
	case err != nil:
		return approval{}, err
	case w.ConsentSHA256 != o.ConsentSHA256:
		return approval{}, v3auth.ErrStale
	case w.RequiresAck && !o.Ack:
		return approval{}, ErrNotAcknowledged
	}
	a := approval{look: l}
	if a.from, err = o.Kept.pick(l.previous); err != nil {
		return approval{}, err
	}
	if a.from != nil && !a.from.scanned {
		return approval{}, v3auth.ErrMigrationPending
	}
	if a.record, a.danger, err = v3consent.Apply(w); err != nil {
		return a, err
	}
	// Asked before the password too: a code of 2FA is good for one request, and the admin's word on the
	// holder takes another.
	return a, s.checkHolder(ctx, q, o, a)
}

// checkRegistry looks the registry of a stranger's image up right before the host is asked to pull it:
// a public name may lead into the server's own network by now. The official images have one registry,
// and where his own addon's is the admin says himself.
func (s *Service) checkRegistry(ctx context.Context, v v3trust.Verified) error {
	stranger := v.Kind == v3auth.SourceRegistry || v.Kind == v3auth.SourceThirdParty
	if !stranger || v.Manifest.Runtime.Type != manifest.RuntimeContainer {
		return nil
	}
	return addons.CheckRegistry(ctx, v.Manifest.Runtime.Image, s.d.Resolve)
}
