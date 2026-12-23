package v3secrets

import (
	"context"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The values an admin is about to save live here while the addon looks at them (configure, spec
// §12.5): it may try a new key by a real request that names the item. Such a request goes by them
// through ByReference alone. Values does not know of them: what gives a value away, the value
// itself and /hmac, never shows the addon one that was entered and not saved.

// draftKey is whose draft it is: an item of another installation finds none.
type draftKey struct{ iid, item string }

// draft is a form as it was sent to be saved.
type draft struct {
	settings map[string]any
	opened   []manifest.OpenedHost
	changes  Changes
}

// Reference is what a request that names secrets goes by.
type Reference struct {
	// Values are those of the secrets asked for, in their order.
	Values []string
	// Settings are the values of the form the item offers, for the places a secret takes from it
	// (netfetch.SecretOf); nil when no draft is meant, and those saved hold. They are read alone.
	Settings map[string]any
	// Opened are the hosts Settings open.
	Opened []manifest.OpenedHost
}

// String keeps the values out of print and log lines.
func (Reference) String() string { return "v3secrets.Reference{…}" }

// GoString keeps them out of %#v.
func (r Reference) GoString() string { return r.String() }

// Offer keeps what the form of iid is about to be saved with, and the hosts settings open by the form of
// the build in force, for the requests of item, whatever lane it is of, until withdraw. The caller calls it once the addon has answered, or did not.
func (s *Service) Offer(iid, item string, settings map[string]any, opened []manifest.OpenedHost, c Changes) (withdraw func()) {
	key := draftKey{iid, item}
	s.draftsMu.Lock()
	defer s.draftsMu.Unlock()
	s.drafts[key] = draft{settings: settings, opened: opened, changes: c}
	return func() {
		s.draftsMu.Lock()
		defer s.draftsMu.Unlock()
		delete(s.drafts, key)
	}
}

// ByReference is what a request of iid that names the secrets names goes by, for net/fetch and
// /verify: the draft of item (Mikan-Item) when there is one, and what is saved for the rest, or
// for all with an item without a draft or none (""), as far as it is for what declared does with it
// (Values). A secret without a value is an *UnsetError.
func (s *Service) ByReference(ctx context.Context, iid, item string, names []string, declared map[string]manifest.Secret) (Reference, error) {
	s.draftsMu.Lock()
	d := s.drafts[draftKey{iid, item}]
	s.draftsMu.Unlock()

	var saved []string
	for _, name := range names {
		if slices.Contains(d.changes.clear, name) {
			return Reference{}, &UnsetError{Name: name, State: StateUnset}
		}
		if _, entered := d.changes.set[name]; !entered {
			saved = append(saved, name)
		}
	}
	var kept []string
	if len(saved) > 0 {
		var err error
		if kept, err = s.Values(ctx, iid, saved, declared); err != nil {
			return Reference{}, err
		}
	}
	r := Reference{Values: make([]string, len(names)), Settings: d.settings, Opened: d.opened}
	for i, name := range names {
		if value, entered := d.changes.set[name]; entered {
			r.Values[i] = value
		} else {
			r.Values[i], kept = kept[0], kept[1:]
		}
	}
	return r, nil
}
