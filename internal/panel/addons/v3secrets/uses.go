package v3secrets

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/netfetch"
	"mikan/internal/panel/addons/spec"
)

// Uses are the secrets as the addons use them: in a request of net/fetch, to check a signature, and
// read, where the manifest lets the addon read one. A secret by reference goes no further than the
// request or a yes or no.
//
// What refuses a use is a *netfetch.Error, or a *netfetch.FieldError for a signature that is not of the
// contract's form; any other error is of the database.
type Uses struct {
	secrets  *Service
	builds   Builds
	items    Items
	now      func() time.Time
	failures failures
	// blocked is told of a secret whose checks failed too often, once a window.
	blocked func(ctx context.Context, iid, name string)
}

// Builds tells what the build an installation runs asks of its secrets (v3settings.Service).
type Builds interface {
	// Build is the build of iid by its manifest, the hex sha256 of it. v3auth.ErrNotFound: iid is
	// removed, or has no grant.
	Build(ctx context.Context, iid, manifestSHA256 string) (Build, error)
}

// Build is a manifest with the values the admin saved in its form and the hosts these open by it. All
// are read alone.
type Build struct {
	Manifest *manifest.Manifest
	Values   map[string]any
	Opened   []manifest.OpenedHost
}

// User is whose addon uses a secret.
type User struct {
	IID string
	// ManifestSHA256 names the manifest of the build that runs, by which its secrets are.
	ManifestSHA256 string
	// Item is the item of the inbox the request is about (Mikan-Item), "" for none: with the one of a
	// configure the values are those the admin is about to save.
	Item string
	// PaymentProvider: the build is a payment adapter by its grant (v3auth.Principal), not by what its
	// manifest says of it.
	PaymentProvider bool
}

// NewUses are the uses of secrets by the manifests of builds, about the items the addons have in hand.
// blocked hears, once in egress.VerifyFailuresWindow, of a secret whose checks failed too often; nil:
// nobody does.
func NewUses(secrets *Service, builds Builds, items Items, now func() time.Time, blocked func(ctx context.Context, iid, name string)) *Uses {
	return &Uses{secrets: secrets, builds: builds, items: items, now: now, blocked: blocked}
}

// Of are the secrets of user for a request of net/fetch.
func (u *Uses) Of(user User) netfetch.Secrets { return userSecrets{u, user} }

type userSecrets struct {
	uses *Uses
	user User
}

// Open implements netfetch.Secrets.
func (s userSecrets) Open(ctx context.Context, names []string) ([]netfetch.Secret, error) {
	build, err := s.uses.declaring(ctx, s.user, names...)
	if err != nil {
		return nil, err
	}
	ref, err := s.uses.secrets.ByReference(ctx, s.user.IID, s.user.Item, names, build.Manifest.Secrets)
	if err != nil {
		return nil, refusedUse(err)
	}
	values, opened := build.Values, build.Opened
	if ref.Settings != nil {
		values, opened = ref.Settings, ref.Opened
	}
	secrets := make([]netfetch.Secret, len(names))
	for i, name := range names {
		if secrets[i], err = netfetch.SecretOf(build.Manifest, values, opened, name); err != nil {
			return nil, err
		}
		secrets[i].Value = ref.Values[i]
	}
	return secrets, nil
}

// Read is the value of a secret the manifest lets the addon read (delivery: value). It is the one
// saved, whatever item user names: a value that is not saved yet the addon does not see.
func (u *Uses) Read(ctx context.Context, user User, name string) (string, error) {
	build, err := u.declaring(ctx, user, name)
	if err != nil {
		return "", err
	}
	if build.Manifest.Secrets[name].Delivery != manifest.DeliveryValue {
		return "", netfetch.RefOnly(name)
	}
	values, err := u.secrets.Values(ctx, user.IID, []string{name}, build.Manifest.Secrets)
	if err != nil {
		return "", refusedUse(err)
	}
	return values[0], nil
}

// declaring is the build of user, whose manifest declares names (spec.UsableSecrets).
func (u *Uses) declaring(ctx context.Context, user User, names ...string) (Build, error) {
	build, err := u.builds.Build(ctx, user.IID, user.ManifestSHA256)
	if err != nil {
		return Build{}, fmt.Errorf("v3secrets: the build of %q: %w", user.IID, err)
	}
	usable := spec.UsableSecrets(build.Manifest)
	for _, name := range names {
		if _, ok := usable[name]; !ok {
			return Build{}, netfetch.UnknownSecret(name)
		}
	}
	return build, nil
}

// refusedUse is err as a use refuses: a secret without a value by its code, and not by why it does
// not open.
func refusedUse(err error) error {
	var unset *UnsetError
	if errors.As(err, &unset) {
		return netfetch.UnsetSecret(unset.Name, unset.State == StateReenter)
	}
	return err
}
