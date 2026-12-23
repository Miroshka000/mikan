package netfetch

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/spec"
)

// Secrets are the secrets of one installation, by the manifest of the build that runs now.
type Secrets interface {
	// Open gives the named secrets with their values, in the order of names, which has no name
	// twice. A name it cannot give is an *Error: UnknownSecret, UnsetSecret.
	Open(ctx context.Context, names []string) ([]Secret, error)
}

// Secret is a secret as a request needs it. SecretOf makes one of the manifest's.
type Secret struct {
	Value string
	// Delivered: the addon may read the value itself (delivery: value).
	Delivered bool
	// Hosts are where it may go, as manifest.NormalizeHost gives them.
	Hosts []string
	// Inject is its place, with what the manifest leaves to the settings filled in.
	Inject *manifest.Inject
}

// SecretOf is the secret of m under name, without its value: what its hosts and its inject take
// from the settings of the installation is filled in from values, the saved ones of the form, and
// opened, the hosts these open by it (manifest.Settings.Check): the caller works them out once, as it
// may take long. A field without a value leaves its host out and its place empty, which Prepare refuses.
func SecretOf(m *manifest.Manifest, values map[string]any, opened []manifest.OpenedHost, name string) (Secret, error) {
	declared, ok := spec.UsableSecrets(m)[name]
	if !ok {
		return Secret{}, UnknownSecret(name)
	}
	s := Secret{Delivered: declared.Delivery == manifest.DeliveryValue}
	for _, h := range declared.Hosts {
		if h.Setting == "" {
			if host, err := manifest.NormalizeHost(h.Const); err == nil {
				s.Hosts = append(s.Hosts, host)
			}
			continue
		}
		for _, o := range opened {
			if o.Egress && o.Field == h.Setting {
				s.Hosts = append(s.Hosts, o.Host)
			}
		}
	}
	if declared.Inject != nil {
		s.Inject = filled(*declared.Inject, values)
	}
	return s, nil
}

// filled is an inject whose user, region and key id are constants.
func filled(in manifest.Inject, values map[string]any) *manifest.Inject {
	fill := func(v manifest.Value) manifest.Value {
		if v.Setting == "" {
			return v
		}
		return manifest.Value{Const: settingText(values[v.Setting])}
	}
	if in.Basic != nil {
		in.Basic = &manifest.Basic{User: fill(in.Basic.User)}
	}
	if in.SigV4 != nil {
		in.SigV4 = &manifest.SigV4{Service: in.SigV4.Service, Region: fill(in.SigV4.Region), KeyID: fill(in.SigV4.KeyID)}
	}
	return &in
}

// settingText is the value of a settings field as a request writes it: a text as it is, a whole
// number in digits; "" for anything else, no value among them.
func settingText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		if n, err := strconv.ParseInt(v.String(), 10, 64); err == nil {
			return strconv.FormatInt(n, 10)
		}
		var x float64 // 7.0 is a whole number of the form too
		if addontrust.DecodeStrict([]byte(v), len(v), &x) == nil {
			return wholeText(x)
		}
	case float64:
		return wholeText(v)
	}
	return ""
}

// maxWhole bounds the whole numbers a float64 holds one by one.
const maxWhole = 1 << 53

func wholeText(x float64) string {
	if x != math.Trunc(x) || math.Abs(x) >= maxWhole {
		return ""
	}
	return strconv.FormatFloat(x, 'f', -1, 64)
}

// Weak: the value does not go out unseen, and Prepare refuses it. Cut out of an answer that lists all
// there are of its kind, it would show itself by the gap. One the addon may read itself has nothing to
// hide. s has an Inject.
func (s *Secret) Weak() bool {
	if s.Delivered {
		return false
	}
	if s.Inject.Header != "" {
		if header, ok := formatted(s.Inject.Format, s.Value); ok && egress.HeaderWeak(header) {
			return true
		}
	}
	return egress.SecretWeak(s.Value) || s.Inject.URL && egress.AddressWeak(s.Value)
}

// Repeats: the value, with what the manifest puts around it, repeats itself, and Prepare refuses it
// (repeats). s has an Inject.
func (s *Secret) Repeats() bool {
	switch {
	case s.Inject.Header != "":
		header, _ := formatted(s.Inject.Format, s.Value)
		return repeats(header) || repeats(s.Value)
	case s.Inject.Basic != nil:
		return repeats(s.Inject.Basic.User.Const+":"+s.Value) || repeats(s.Value)
	}
	return repeats(s.Value)
}

// short: the value is not looked for, as it would be found where it is not meant.
func (s *Secret) short() bool {
	return utf8.RuneCountInString(strings.TrimSpace(s.Value)) < egress.SecretValueMinWithHosts
}

// unseen says whether the addon has to be kept from the value in the answer as well as it can be: a
// signature sends none, and one it may read is no secret to it.
func (s *Secret) unseen() bool { return !s.Delivered && (s.Inject == nil || s.Inject.SigV4 == nil) }

// goesTo says whether the secret may go to host.
func (s *Secret) goesTo(host string) bool { return slices.Contains(s.Hosts, host) }
