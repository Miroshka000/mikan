package v3settings

import (
	"context"
	"maps"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3secrets"
)

// The secrets of a form (spec §9.3) are saved with it. v3secrets checks and keeps them; here is
// which there are, by the builds the form goes by, and what the addon is told of them.

// Secret is a secret as its admin sees it in the form: never the value.
type Secret struct {
	manifest.Secret
	v3secrets.Status
	// ForUpdate: the approved update declares it, and the build in force does not.
	ForUpdate bool
}

// secretsOf are the secrets of builds for iid by name, each as the first that declares it does.
func (s *Service) secretsOf(ctx context.Context, iid string, builds []build) (map[string]Secret, error) {
	secrets := map[string]Secret{}
	for i, b := range builds {
		for name, declared := range b.manifest.Secrets {
			if _, ok := secrets[name]; !ok {
				secrets[name] = Secret{Secret: declared, ForUpdate: i > 0}
			}
		}
	}
	if len(secrets) == 0 {
		return secrets, nil
	}
	states, err := s.secrets.State(ctx, iid, slices.Sorted(maps.Keys(secrets)))
	if err != nil {
		return nil, err
	}
	for name, secret := range secrets {
		secret.Status = states[name]
		secrets[name] = secret
	}
	return secrets, nil
}

// namesOf are the names of the secrets m declares, in order.
func namesOf(m *manifest.Manifest) []string { return slices.Sorted(maps.Keys(m.Secrets)) }

// manifestsOf are the manifests of builds in their order.
func manifestsOf(builds []build) []*manifest.Manifest {
	manifests := make([]*manifest.Manifest, len(builds))
	for i, b := range builds {
		manifests[i] = b.manifest
	}
	return manifests
}

// takesPayments: one of builds is a payment adapter by its grant, whatever its manifest says of it
// (v3auth.ProvidesPayments).
func takesPayments(builds []build) bool {
	return slices.ContainsFunc(builds, build.takesPayments)
}

// offer asks the addon what it makes of c. It hears which of its secrets would have a value, and
// until it answers may use those the admin entered by naming the item (v3secrets.Service.Offer).
func (s *Service) offer(ctx context.Context, c *Change) (inbox.Verdict, error) {
	iid := c.state.Install.IID
	set, err := s.secrets.SetWith(ctx, iid, c.declared, c.secrets)
	if err != nil {
		return inbox.Verdict{}, err
	}
	item := inbox.NewItemID()
	defer s.secrets.Offer(iid, item, c.values, c.secrets)()
	proposal := inbox.Proposal{ItemID: item, Values: c.values, SecretsSet: set}
	if s.Verifier != nil && c.state.Install.Grant.PaymentProvider {
		return s.Verifier.Verify(ctx, iid, proposal)
	}
	return s.addon.Configure(ctx, iid, proposal)
}
