package v3secrets

import (
	"context"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/netfetch"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/store/db"
)

// The codes of what is wrong with a value, beside those a value of the form has too
// (manifest.Problem). The admin's side has a text for each.
const (
	ProblemControlCharacters = "control_characters" // a line break, say, in what goes into one line of a request
	ProblemHostDenied        = "host_denied"        // an address of a host the secret may not go to
	ProblemGuessable         = "guessable"          // a value the addon would find out by trying (netfetch.Secret.Weak), or one that repeats itself
)

// Changes are the secrets an admin entered or cleared in the form of an installation and has not
// saved yet. They print as nothing.
type Changes struct {
	set   map[string]string
	clear []string
}

// ChangesOf reads the fields of the form he touched, by the names of the secrets: a text is a
// value, less the white space a paste leaves around it, and nil clears the secret.
func ChangesOf(entered map[string]*string) Changes {
	c := Changes{set: map[string]string{}}
	for _, name := range slices.Sorted(maps.Keys(entered)) {
		if value := entered[name]; value != nil {
			c.set[name] = strings.TrimSpace(*value)
		} else {
			c.clear = append(c.clear, name)
		}
	}
	return c
}

// String keeps the values out of print and log lines.
func (Changes) String() string { return "v3secrets.Changes{…}" }

// GoString keeps them out of %#v.
func (c Changes) GoString() string { return c.String() }

// Problem is a secret that is not taken as it was entered. It has nothing of the value.
type Problem struct {
	Name string
	Code string
}

// Problems are what is wrong with the changes, in the order of the names. manifests are the one of
// the build in force and, behind it, an approved update's: a secret is of the first that declares
// it, as the addon that runs uses it now. values are the form's, saved with the secrets: a secret
// may take its hosts from them, and what it does not take then no request does.
func (c Changes) Problems(manifests []*manifest.Manifest, values map[string]any) []Problem {
	var problems []Problem
	for _, name := range slices.Sorted(maps.Keys(c.set)) {
		if code := problemOf(manifests, values, name, c.set[name]); code != "" {
			problems = append(problems, Problem{Name: name, Code: code})
		}
	}
	for _, name := range c.clear {
		if Declaring(manifests, name) == nil {
			problems = append(problems, Problem{Name: name, Code: manifest.ProblemUnknown})
		}
	}
	return problems
}

// DeclaredBy are the secrets of manifests by name, each as the first that declares it does.
func DeclaredBy(manifests []*manifest.Manifest) map[string]manifest.Secret {
	declared := map[string]manifest.Secret{}
	for _, m := range slices.Backward(manifests) {
		maps.Copy(declared, spec.UsableSecrets(m))
	}
	return declared
}

// Declaring is the first of manifests that declares the secret name, nil for none.
func Declaring(manifests []*manifest.Manifest, name string) *manifest.Manifest {
	for _, m := range manifests {
		if _, ok := spec.UsableSecrets(m)[name]; ok {
			return m
		}
	}
	return nil
}

func problemOf(manifests []*manifest.Manifest, values map[string]any, name, value string) string {
	m := Declaring(manifests, name)
	if m == nil {
		return manifest.ProblemUnknown
	}
	var opened []manifest.OpenedHost
	if slices.ContainsFunc(m.Secrets[name].Hosts, func(h manifest.Value) bool { return h.Setting != "" }) {
		opened = m.Settings.OpenedHosts(values)
	}
	secret, err := netfetch.SecretOf(m, values, opened, name)
	if err != nil {
		return manifest.ProblemUnknown
	}
	secret.Value = value
	byReferenceToHosts := !secret.Delivered && len(m.Secrets[name].Hosts) > 0
	switch {
	case value == "":
		return manifest.ProblemRequired
	case len(value) > egress.SecretValueMaxBytes:
		return manifest.ProblemTooLong
	case byReferenceToHosts && utf8.RuneCountInString(value) < egress.SecretValueMinWithHosts:
		return manifest.ProblemTooShort
	case inOneLine(secret.Inject) && strings.ContainsFunc(value, unicode.IsControl):
		return ProblemControlCharacters
	case secret.Inject == nil:
		return ""
	}
	if secret.Inject.URL {
		if code := addressProblem(secret.Hosts, value); code != "" {
			return code
		}
	}
	switch {
	case byReferenceToHosts && secret.Weak(), secret.Repeats():
		return ProblemGuessable
	case secret.Inject.Header != "" && !netfetch.HeaderFits(secret.Inject.Format, value):
		return manifest.ProblemTooMany
	}
	return ""
}

// inOneLine: the value goes into a header or an address, which no control character may stand in.
// A member of a JSON body and the key of a signature take any, a key of several lines among them.
func inOneLine(in *manifest.Inject) bool {
	return in != nil && in.Body == "" && in.SigV4 == nil
}

// addressProblem is what is wrong with an address that is a secret itself.
func addressProblem(hosts []string, address string) string {
	const https = "https://"
	if len(address) < len(https) || !strings.EqualFold(address[:len(https)], https) {
		return manifest.ProblemHTTPS
	}
	host, err := netfetch.AddressHost(address)
	switch {
	case err != nil:
		return manifest.ProblemURL
	case !slices.Contains(hosts, host):
		return ProblemHostDenied
	}
	return ""
}

// Credential is the first credential no addon gets among the values (credscan), nil for none: its
// path is the name of the secret. liveOnly is for an installation that takes payments, whose
// provider's key may have the shape of someone's token (credscan.PanelSecrets.LiveOnly).
func (c Changes) Credential(ctx context.Context, q *db.Queries, liveOnly bool) (*credscan.Finding, error) {
	if len(c.set) == 0 {
		return nil, nil
	}
	panel, err := credscan.LoadSecrets(ctx, q, c.set)
	if err != nil {
		return nil, err
	}
	if liveOnly {
		panel = panel.LiveOnly()
	}
	return credscan.Scan(c.set, panel), nil
}

// CanSave is ErrUnavailable for changes with a value on a panel without its master key: they are
// refused before the addon hears of them.
func (s *Service) CanSave(c Changes) error {
	if len(c.set) > 0 && s.KeyID() == "" {
		return ErrUnavailable
	}
	return nil
}

// Save keeps the changes for iid in the caller's transaction q, by Put and Clear.
func (s *Service) Save(ctx context.Context, q *db.Queries, iid string, c Changes, declared map[string]manifest.Secret, by int64) error {
	if err := s.Put(ctx, q, iid, c.set, declared, by); err != nil {
		return err
	}
	return s.Clear(ctx, q, iid, c.clear, by)
}

// SetWith are the names of those of declared that have a value to use for iid once the changes are
// saved, in order.
func (s *Service) SetWith(ctx context.Context, iid string, declared map[string]manifest.Secret, c Changes) ([]string, error) {
	if len(declared) == 0 {
		return nil, nil
	}
	states, err := s.State(ctx, iid, declared)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Sorted(maps.Keys(declared)), func(name string) bool {
		_, entered := c.set[name]
		return !entered && (states[name].State != StateSet || slices.Contains(c.clear, name))
	}), nil
}
