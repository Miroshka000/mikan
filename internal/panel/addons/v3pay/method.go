package v3pay

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
)

// Method is a payment method as billing and the admin see it. All but the states is what the signed
// manifest of the build in force says (§8.14): the adapter is not asked.
type Method struct {
	IID, Version string
	// Name and Help are by language, fit to be shown. Help says where the admin finds the keys.
	Name, Help                              map[string]string
	Currencies, Capabilities, CheckoutHosts []string
	// State is that of the installation, as the panel stores it.
	State v3auth.InstallState
	// Enabled: the admin offers the method. Live: the adapter takes work now.
	Enabled, Live bool
	// Suspended: the grant is, by the admin or as the version was revoked. Stopped: the adapter does not
	// run, by the admin, by the host or as it kept crashing.
	Suspended, Stopped bool
	// Missing are the required settings and the secrets without a value, the settings first; Reenter
	// those of the secrets the admin has entered, and the panel no longer reads.
	Missing, Reenter []string
	// LastError is the last failure of the adapter since the panel started, nil for none.
	LastError *LastError
}

// LastError is a failure of a method: the code of its Error.
type LastError struct {
	Code string
	// Host is where the page of a payment was, of CodeCheckoutHost alone.
	Host string
	At   time.Time
}

// Ready: the method may be offered to a buyer who pays in currency. One that is not makes no new
// invoice; the webhooks, statuses and refunds of the old ones go on.
func (m Method) Ready(currency string) bool {
	return m.Enabled && m.Live && !m.Suspended && !m.Stopped && len(m.Missing) == 0 && slices.Contains(m.Currencies, currency)
}

// adapter is a method with what its items carry.
type adapter struct {
	Method
	build  *build
	sum    string         // the hex sha256 of its manifest
	rev    int64          // of the settings, 0 for none saved
	values map[string]any // the settings the form of its build takes
	set    []string       // the secrets with a value to use
}

// Methods are the payment methods of protocol v3 by iid: two queries whatever their number.
func (s *Service) Methods(ctx context.Context) ([]Method, error) {
	adapters, err := s.adapters(ctx, "")
	if err != nil {
		return nil, err
	}
	methods := make([]Method, len(adapters))
	for i, a := range adapters {
		methods[i] = a.Method
	}
	return methods, nil
}

// Method is the one of iid, false when it is no payment method.
func (s *Service) Method(ctx context.Context, iid string) (Method, bool, error) {
	a, err := s.adapter(ctx, iid)
	if errors.Is(err, ErrNoMethod) {
		return Method{}, false, nil
	}
	if err != nil {
		return Method{}, false, err
	}
	return a.Method, true, nil
}

// adapter is the one of iid, or ErrNoMethod.
func (s *Service) adapter(ctx context.Context, iid string) (*adapter, error) {
	if iid == "" {
		return nil, ErrNoMethod
	}
	found, err := s.adapters(ctx, iid)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrNoMethod
	}
	return found[0], nil
}

// adapters are all of them, or the one of iid when it is not "".
func (s *Service) adapters(ctx context.Context, iid string) ([]*adapter, error) {
	known := s.known()
	read, err := s.d.Store.Adapters(ctx, iid, slices.Sorted(maps.Keys(known)))
	if err != nil {
		return nil, err
	}
	builds := s.learn(known, read.Manifests, iid == "")
	declared := map[string]map[string]manifest.Secret{}
	for _, row := range read.Adapters {
		if b := builds[row.Grant.ManifestSHA256]; b != nil && len(b.secrets) > 0 {
			declared[row.IID] = b.declared
		}
	}
	missing, err := s.d.Secrets.Missing(ctx, declared)
	if err != nil {
		return nil, fmt.Errorf("v3pay: the secrets of the payment methods: %w", err)
	}
	var out []*adapter
	for _, row := range read.Adapters {
		b := builds[row.Grant.ManifestSHA256]
		if b == nil {
			continue // learn said why
		}
		a, err := s.adapterOf(row, b, missing[row.IID])
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// adapterOf is the adapter of row, whose build is b and lacks the secrets of missing.
func (s *Service) adapterOf(row v3store.PaymentAdapter, b *build, missing map[string]v3secrets.State) (*adapter, error) {
	saved, err := v3store.FormValues([]byte(row.Values))
	if err != nil {
		return nil, fmt.Errorf("v3pay: the settings of %q: %w", row.IID, err)
	}
	a := &adapter{build: b, rev: row.Rev, sum: row.Grant.ManifestSHA256, values: b.settings.Fitting(saved), set: []string{}, Method: Method{
		IID: row.IID, Version: b.version, Name: maps.Clone(b.name), Help: maps.Clone(b.help),
		Currencies: slices.Clone(b.currencies), Capabilities: slices.Clone(b.capabilities), CheckoutHosts: slices.Clone(b.hosts),
		State: row.State, Enabled: row.Enabled, Live: s.d.Inbox.Live(row.IID, lane),
		Suspended: row.Grant.State != v3auth.GrantActive || row.Grant.DevOver(s.d.Now()),
		Stopped:   row.State.Halted() || row.StoppedByHost,
		LastError: s.lastError(row.IID),
	}}
	for _, name := range b.required {
		if _, ok := a.values[name]; !ok {
			a.Missing = append(a.Missing, name)
		}
	}
	for _, name := range b.secrets {
		state, lacks := missing[name]
		if !lacks {
			a.set = append(a.set, name)
			continue
		}
		a.Missing = append(a.Missing, name)
		if state == v3secrets.StateReenter {
			a.Reenter = append(a.Reenter, name)
		}
	}
	return a, nil
}

// build is what a manifest says of its payment method. It is read alone: the calls share it.
type build struct {
	version                         string
	name, help                      map[string]string
	currencies, capabilities, hosts []string
	settings                        *manifest.Settings
	required, secrets               []string                   // the names, in order
	declared                        map[string]manifest.Secret // what each of secrets is for
}

// helpMax bounds the help on a method's card, in characters: the schema lets it be as long.
const helpMax = 2000

// buildOf reads a manifest; nil for one that has no payment method, as a version that dropped it.
func buildOf(body []byte) (*build, error) {
	m, err := manifest.Parse(body)
	if err != nil {
		return nil, err
	}
	pay := m.Contributes.Payment
	if pay == nil {
		return nil, nil
	}
	b := &build{version: m.Version, name: spec.TextsOf(m).Name, help: spec.CleanText(pay.Help, helpMax),
		currencies: pay.Currencies, capabilities: pay.Capabilities, settings: m.Settings, declared: spec.UsableSecrets(m)}
	b.secrets = slices.Sorted(maps.Keys(b.declared))
	if m.Settings != nil {
		b.required = slices.Sorted(slices.Values(m.Settings.Required))
	}
	for _, name := range pay.CheckoutHosts {
		host, err := manifest.NormalizeHost(name)
		if err != nil {
			return nil, err
		}
		b.hosts = append(b.hosts, host)
	}
	return b, nil
}
