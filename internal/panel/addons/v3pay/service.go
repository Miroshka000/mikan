package v3pay

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/store/db"
)

// Deps is what the payment methods go by.
type Deps struct {
	Store   *v3store.Payments
	Tx      func(ctx context.Context, fn func(q *db.Queries) error) error // store.Store.Tx
	Secrets *v3secrets.Service
	Inbox   *inbox.Dispatcher
	// Reads counts the items with personal data the adapters get (§6.9); nil counts nothing.
	Reads *activity.Recorder
	Log   *slog.Logger
	Now   func() time.Time
}

// Service is the payment methods of protocol v3.
type Service struct {
	d Deps

	mu sync.Mutex
	// builds are what the manifests of the methods say, by their hex sha256: nil for one that says
	// nothing of payments, or does not read. The map is replaced whole and never changed.
	builds map[string]*build
	// failures are the last of each method, by iid.
	failures map[string]LastError
}

func New(d Deps) *Service {
	return &Service{d: d, failures: map[string]LastError{}}
}

// Known: iid is a payment method, whether or not it takes work now, or is to become one once its move
// to v3 is done: a provider's webhook that it does not take gets 503 and comes again, where an address
// of nobody's gets 404 (§8.14).
func (s *Service) Known(ctx context.Context, iid string) (bool, error) {
	return s.d.Store.Known(ctx, iid)
}

// SetEnabled switches the payment method iid on or off in the caller's transaction q, and checks
// nothing: whether it is complete and its provider takes the keys, the caller finds out before. The
// rev of the settings stays as it is, and the caller writes the journal. v3auth.ErrNotFound: nothing is
// saved in the form of iid yet, so there is nothing to switch on.
func SetEnabled(ctx context.Context, q *db.Queries, iid string, on bool) error {
	switched, err := q.SetAddonPaymentEnabled(ctx, db.SetAddonPaymentEnabledParams{Iid: iid, Enabled: on})
	if err != nil {
		return fmt.Errorf("v3pay: switch %q: %w", iid, err)
	}
	if switched == 0 && on {
		return v3auth.ErrNotFound
	}
	return nil
}

// known is what the service has read of the manifests.
func (s *Service) known() map[string]*build {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.builds
}

// learn is known with manifests, whose body is empty for one that is there. all: manifests are those
// of every method, so what is not among them is no longer needed.
func (s *Service) learn(known map[string]*build, manifests map[string][]byte, all bool) map[string]*build {
	builds := make(map[string]*build, len(manifests))
	if !all {
		maps.Copy(builds, known)
	}
	for sum, body := range manifests {
		b, ok := known[sum]
		if !ok {
			var err error
			if b, err = buildOf(body); err != nil {
				// An older panel took it, by rules less strict than this one's.
				s.d.Log.Error("a payment method is off: its manifest does not read", "manifest", sum, "err", err)
			}
		}
		builds[sum] = b
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.builds = builds
	return builds
}

// note keeps failed as the last failure of iid.
func (s *Service) note(iid string, failed *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[iid] = LastError{Code: failed.Code, Host: failed.host, At: s.d.Now()}
}

func (s *Service) lastError(iid string) *LastError {
	s.mu.Lock()
	defer s.mu.Unlock()
	last, ok := s.failures[iid]
	if !ok {
		return nil
	}
	return &last
}
