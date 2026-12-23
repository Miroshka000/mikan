package v3secrets

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// State is what the panel has of a secret, told in place of its value.
type State string

const (
	StateSet     State = "set"     // the admin entered a value, and it opens
	StateUnset   State = "unset"   // the admin entered none, or none for what the build does with it
	StateReenter State = "reenter" // there is one that does not open: the admin enters it again
)

// Status is a secret as its form shows it.
type Status struct {
	State State
	// SetAt is when the value was entered, zero for none.
	SetAt time.Time
}

// UnsetError is a secret without a value to use: the admin has not entered one (StateUnset), or it
// does not open (StateReenter) for the reason it wraps, an error of Keyring.Open.
type UnsetError struct {
	Name  string
	State State
	cause error
}

func (e *UnsetError) Error() string {
	text := fmt.Sprintf("v3secrets: secret %q: %s", e.Name, e.State)
	if e.cause != nil {
		text += ": " + e.cause.Error()
	}
	return text
}

func (e *UnsetError) Unwrap() error { return e.cause }

// Service keeps the secrets of the installations: it seals what the admin enters and opens it for
// a use. Which secrets there are, who may see a value and where it goes are the caller's, by the
// manifest of the running build. The Service holds each value to the terms it was entered for: the
// secrets it is asked for come as that manifest declares them, and one that asks for more than the
// admin agreed to has no value (spec.SecretKeeps).
type Service struct {
	keys  *Keyring
	store *v3store.Secrets

	// drafts are the forms the addons look at before they are saved (Offer).
	draftsMu sync.Mutex
	drafts   map[draftKey]draft
}

// NewService keeps the secrets in store under keys, nil for a panel without its master key.
func NewService(keys *Keyring, store *v3store.Secrets) *Service {
	return &Service{keys: keys, store: store, drafts: map[draftKey]draft{}}
}

// KeyID names the panel's master key, "" without one.
func (s *Service) KeyID() string { return s.keys.KeyID() }

// State tells of each secret of declared what the panel has of it for iid. It opens each value, so a
// secret told to be set is one Values gives.
func (s *Service) State(ctx context.Context, iid string, declared map[string]manifest.Secret) (map[string]Status, error) {
	sealed, err := s.sealed(ctx, iid, slices.Sorted(maps.Keys(declared)), declared)
	if err != nil {
		return nil, err
	}
	states := make(map[string]Status, len(declared))
	for name := range declared {
		states[name] = Status{State: StateUnset}
	}
	for _, x := range sealed {
		state := StateSet
		if _, err := s.keys.Open(iid, x); err != nil {
			state = StateReenter
		}
		states[x.Name] = Status{State: state, SetAt: x.SetAt}
	}
	return states, nil
}

// Missing are, of the secrets declared by iid, those without a value to use and why: StateUnset or
// StateReenter. It opens each value as State does, and asks the database once however many
// installations there are. One that lacks nothing is not there.
func (s *Service) Missing(ctx context.Context, declared map[string]map[string]manifest.Secret) (map[string]map[string]State, error) {
	if len(declared) == 0 {
		return nil, nil
	}
	sealed, err := s.store.SealedOf(ctx, slices.Sorted(maps.Keys(declared)))
	if err != nil {
		return nil, err
	}
	missing := map[string]map[string]State{}
	for iid, secrets := range declared {
		lacks := make(map[string]State, len(secrets))
		for name := range secrets {
			lacks[name] = StateUnset
		}
		usable, err := usableOf(iid, sealed[iid], secrets)
		if err != nil {
			return nil, err
		}
		for _, x := range usable {
			if _, asked := secrets[x.Name]; !asked {
				continue // left of a version before
			}
			if _, err := s.keys.Open(iid, x); err != nil {
				lacks[x.Name] = StateReenter
			} else {
				delete(lacks, x.Name)
			}
		}
		if len(lacks) > 0 {
			missing[iid] = lacks
		}
	}
	return missing, nil
}

// sealed are the secrets of iid among names whose values are for what declared does with them.
func (s *Service) sealed(ctx context.Context, iid string, names []string, declared map[string]manifest.Secret) ([]v3store.SealedSecret, error) {
	all, err := s.store.Sealed(ctx, iid, names)
	if err != nil {
		return nil, err
	}
	return usableOf(iid, all, declared)
}

// usableOf are those of the secrets all of iid whose values are for what declared does with them.
func usableOf(iid string, all []v3store.SealedSecret, declared map[string]manifest.Secret) ([]v3store.SealedSecret, error) {
	var usable []v3store.SealedSecret
	for _, x := range all {
		keeps, err := spec.SecretKeeps(x.Terms, declared[x.Name])
		if err != nil {
			return nil, fmt.Errorf("v3secrets: the terms of %q of %q: %w", x.Name, iid, err)
		}
		if keeps {
			usable = append(usable, x)
		}
	}
	return usable, nil
}

// Values are the values of the secrets of iid that names names, in its order: all of them, or an
// *UnsetError for the first there is none to give for. They are for the very use they are asked
// for: whoever takes them keeps them out of logs, answers and errors.
func (s *Service) Values(ctx context.Context, iid string, names []string, declared map[string]manifest.Secret) ([]string, error) {
	sealed, err := s.sealed(ctx, iid, names, declared)
	if err != nil {
		return nil, err
	}
	values := make([]string, len(names))
	for i, name := range names {
		at := slices.IndexFunc(sealed, func(x v3store.SealedSecret) bool { return x.Name == name })
		if at < 0 {
			return nil, &UnsetError{Name: name, State: StateUnset}
		}
		if values[i], err = s.keys.Open(iid, sealed[at]); err != nil {
			return nil, &UnsetError{Name: name, State: StateReenter, cause: err}
		}
	}
	return values, nil
}

// Put keeps values, by the names of their secrets, for iid in the caller's transaction q, with
// their line of the journal (v3store.Secrets.Put): whoever saves them writes no line of its own.
// The caller has checked what the manifest and the contract want of each, and gives the secrets as
// the form he entered them in declared them: the values are for these terms. ErrUnavailable: the
// panel has no master key, and nothing is written; no values at all need none.
func (s *Service) Put(ctx context.Context, q *db.Queries, iid string, values map[string]string, declared map[string]manifest.Secret, by int64) error {
	sealed := make([]v3store.SealedSecret, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		x, err := s.keys.Seal(iid, name, values[name])
		if err != nil {
			return fmt.Errorf("secret %q of %q: %w", name, iid, err)
		}
		if x.Terms, err = spec.SecretTerms(declared[name]); err != nil {
			return fmt.Errorf("v3secrets: the terms of %q of %q: %w", name, iid, err)
		}
		sealed = append(sealed, x)
	}
	return s.store.Put(ctx, q, iid, sealed, by)
}

// Clear deletes the secrets of iid among names in the caller's transaction q, with their line of
// the journal. It needs no key.
func (s *Service) Clear(ctx context.Context, q *db.Queries, iid string, names []string, by int64) error {
	return s.store.Clear(ctx, q, iid, names, by)
}

// Unreadable counts by iid the secrets the panel has no key for: those another key encrypted, all
// of them without a key. One whose bytes changed is not counted: only opening it tells.
func (s *Service) Unreadable(ctx context.Context) (map[string]int64, error) {
	return s.store.OfOtherKeys(ctx, s.keys.KeyID())
}
