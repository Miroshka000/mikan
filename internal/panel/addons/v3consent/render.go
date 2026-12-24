package v3consent

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// Build is the window of consent of a version in the language lang (§4.8): what the addon asks,
// what the admin gives of it by in.Choices, and the hash of the two (Р8). It has no side effects,
// so the preview of a choice is the same call as the first look. A version the panel does not
// install is an *spec.InstallError with the code of the answer, a choice the window does not take
// a *ChoiceError.
func Build(in WindowInput, lang spec.Lang) (ConsentWindow, error) {
	o, err := newOffer(in)
	if err != nil {
		return ConsentWindow{}, err
	}
	if err := o.choose(in.Choices); err != nil {
		return ConsentWindow{}, err
	}
	o.denyIdle()
	d, err := o.decide()
	if err != nil {
		return ConsentWindow{}, err
	}
	return o.window(d, lang)
}

// window renders the decision.
func (o *offer) window(d *decision, lang spec.Lang) (ConsentWindow, error) {
	v, texts, g := o.in.Version, o.checked.Texts, d.grant
	w := ConsentWindow{
		Ref: v.Ref, Version: v.Version, Name: words(texts.Name, lang), Description: words(texts.Description, lang), Homepage: texts.Homepage,
		Tier: string(o.tier), Publisher: publisherOf(v.Manifest, v.PublisherFP), Source: sourceOf(v.Source), Digest: v.Digest,
		Runtime: ConsentRuntime(g.Runtime), Build: o.in.Build,
		Danger: d.danger.String(), RequiresReauth: d.danger >= spec.DangerCrit, RequiresAck: o.tier != spec.TierOfficial, Ready: d.unset == "",
		Contacts: o.contactsOf(lang), Contributions: o.contributions(d, lang), Inactive: inactive(d.assessed, lang), Egress: o.egress(g, lang),
		Secrets: secrets(g, texts, lang), KVLimitMiB: o.in.KVLimitMiB, Unfilled: o.unfilled(lang), Previous: o.previous(lang), ConsentSHA256: d.record.ConsentSHA256, decision: d,
	}
	if o.in.Installed != nil {
		w.InstalledVersion, w.Suspended = o.in.Installed.Version, o.in.Installed.suspended()
	}
	if doc := v.Doc; doc != nil && w.Publisher != nil {
		w.Publisher.FormerKey = addontrust.Fingerprint(doc.Key) != v.PublisherFP
	}
	if !d.record.DevUntil.IsZero() {
		until := d.record.DevUntil.UTC()
		w.DevUntil = &until
	}
	var err error
	if w.Scopes, err = o.scopeRows(d, lang); err != nil {
		return ConsentWindow{}, err
	}
	if w.Pairs, err = o.pairs(d.assessed, lang); err != nil {
		return ConsentWindow{}, err
	}
	if w.Links, err = o.links(g, lang); err != nil {
		return ConsentWindow{}, err
	}
	if w.Diff, err = o.diff(d.changes, lang); err != nil {
		return ConsentWindow{}, err
	}
	return w, nil
}

// suspended is the latest suspension of the installation, nil while its build in force runs: a stop by
// the admin may be of an update alone, when the build in force was suspended for something harder to lift.
func (in *Installed) suspended() *ConsentSuspension {
	if in.Grant.State != v3auth.GrantSuspended {
		return nil
	}
	latest := slices.MaxFunc(in.suspensions(), func(a, b suspension) int { return cmp.Compare(a.At, b.At) })
	return &ConsentSuspension{Reason: string(latest.Reason), At: time.Unix(latest.At, 0).UTC()}
}

func publisherOf(m *manifest.Manifest, fp string) *ConsentPublisher {
	if m.Publisher == nil {
		return nil
	}
	return &ConsentPublisher{NS: m.Publisher.NS, FP: fp}
}

// sourceMax bounds what a document says of the source: it is a stranger's word.
const sourceMax = 256

func sourceOf(s *manifest.Source) *ConsentSource {
	if s == nil {
		return nil
	}
	return &ConsentSource{Repo: spec.CleanLine(s.Repo, sourceMax), Commit: spec.CleanLine(s.Commit, sourceMax)}
}

// contactsOf is the window of contacts, nil when no scope the admin gives goes by contacts.
func (o *offer) contactsOf(lang spec.Lang) *ConsentContacts {
	if !slices.ContainsFunc(o.scopes, func(s scopeOffer) bool { return !s.denied && s.given.Objects == spec.SelectorContacts }) {
		return nil
	}
	return &ConsentContacts{WindowDays: o.contacts, MaxDays: o.checked.Grant.ContactsWindowDays, Why: words(o.checked.Texts.Contacts, lang)}
}

// pairs are what the addon reads by every way out, with the hosts the admin entered by name.
func (o *offer) pairs(a spec.Assessment, lang spec.Lang) ([]ConsentPair, error) {
	var hosts []spec.SettingsHost
	for _, h := range o.opened {
		if h.Egress {
			hosts = append(hosts, spec.SettingsHost{Extension: spec.ExtensionEgress, Host: h.Host})
		}
		if h.Links {
			hosts = append(hosts, spec.SettingsHost{Extension: spec.ExtensionLinks, Host: h.Host})
		}
	}
	lines, err := spec.PairLines(spec.Pairs(a, hosts), lang)
	if err != nil {
		return nil, fmt.Errorf("v3consent: %w", err)
	}
	out := make([]ConsentPair, 0, len(lines))
	for _, l := range lines {
		out = append(out, ConsentPair(l))
	}
	return out, nil
}

// contributions are what the addon adds to the panel, each with what it is of the manifest.
func (o *offer) contributions(d *decision, lang spec.Lang) []ConsentContribution {
	out := make([]ConsentContribution, 0, len(d.assessed.Contributions))
	for _, l := range spec.ContributionLines(d.assessed, lang) {
		c := ConsentContribution{Point: l.Point, Text: l.Text, Danger: l.Danger.String()}
		switch l.Point {
		case subscribePath:
			c.Items = d.record.Events
		case pagesPath:
			for _, p := range o.in.Version.Manifest.Contributes.UI.Pages {
				c.Items = append(c.Items, words(o.checked.Texts.Pages[p.ID], lang))
			}
		case paymentPath:
			for _, name := range d.grant.Payment.Capabilities {
				c.Items = append(c.Items, titled(capabilityTexts, name, lang))
			}
		}
		out = append(out, c)
	}
	return out
}

func inactive(a spec.Assessment, lang spec.Lang) []ConsentInactive {
	lines := spec.InactiveLines(a, lang)
	out := make([]ConsentInactive, 0, len(lines))
	for _, l := range lines {
		out = append(out, ConsentInactive(l))
	}
	return out
}

// egress are the hosts the addon connects to: those of the manifest and, by name, those the admin
// entered.
func (o *offer) egress(g spec.Grant, lang spec.Lang) []string {
	entered := spec.Grant{}
	for _, h := range o.opened {
		if h.Egress {
			entered.Egress = append(entered.Egress, spec.EgressRule{Host: h.Host, Ports: h.Ports})
		}
	}
	out := append([]string{}, spec.EgressLines(g, lang)...)
	return append(out, spec.EgressLines(entered, lang)...)
}

// links are the hosts links the subscribers get may lead to, whether or not the grant has a way to
// send one yet: of the bot's messages, the settings and a payment adapter's checkout (§8.3, §8.14).
func (o *offer) links(g spec.Grant, lang spec.Lang) ([]string, error) {
	var channels []spec.Channel
	for _, h := range slices.Concat(g.LinkHosts, g.Payment.Checkout) {
		channels = append(channels, spec.Channel{Kind: spec.ChannelLinks, Target: h})
	}
	entered := false
	for _, h := range o.opened {
		if h.Links {
			channels, entered = append(channels, spec.Channel{Kind: spec.ChannelLinks, Target: h.Host}), true
		}
	}
	if !entered && slices.Contains(g.SettingsExtensions, spec.ExtensionLinks) {
		channels = append(channels, spec.Channel{Kind: spec.ChannelSettingsLinks})
	}
	out := make([]string, 0, len(channels))
	for _, c := range channels {
		text, err := spec.ChannelText(c, lang)
		if err != nil {
			return nil, fmt.Errorf("v3consent: %w", err)
		}
		if !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	return out, nil
}

func secrets(g spec.Grant, texts spec.Texts, lang spec.Lang) []ConsentSecret {
	out := make([]ConsentSecret, 0, len(g.Secrets))
	for i, l := range spec.SecretLines(g, lang) {
		s := g.Secrets[i]
		out = append(out, ConsentSecret{Name: l.Name, Title: words(texts.Secrets[l.Name].Title, lang), Text: l.Text,
			Hosts: append([]string{}, s.Hosts...), Delivery: s.Delivery})
	}
	return out
}

// unfilled are the fields and the secrets a new version of a payment adapter wants that the version
// before did not: until the admin fills them in, the panel offers buyers no such method (§8.14).
func (o *offer) unfilled(lang spec.Lang) *ConsentUnfilled {
	if o.was == nil || !slices.Contains(o.checked.Grant.Contributes, paymentPath) {
		return nil
	}
	values := o.in.Installed.Settings
	var before []string
	if o.was.manifest != nil {
		before = missingFields(o.was.manifest.Settings, values)
	}
	var items []ConsentUnfilledItem
	for _, field := range missingFields(o.in.Version.Manifest.Settings, values) {
		if !slices.Contains(before, field) {
			items = append(items, ConsentUnfilledItem{Kind: "setting", Name: field, Title: o.settingTitle(field, lang)})
		}
	}
	for _, s := range o.checked.Grant.Secrets {
		if !slices.ContainsFunc(o.was.held.Secrets, func(h spec.Secret) bool { return h.Name == s.Name }) {
			items = append(items, ConsentUnfilledItem{Kind: "secret", Name: s.Name, Title: words(o.checked.Texts.Secrets[s.Name].Title, lang)})
		}
	}
	if len(items) == 0 {
		return nil
	}
	return &ConsentUnfilled{Note: noteUnfilled.In(lang), Items: items}
}

// missingFields are the fields of the form itself that are without a value they must have, or hold
// one without.
func missingFields(form *manifest.Settings, values map[string]any) []string {
	var out []string
	for _, p := range form.ValidateValues(values) {
		if (p.Code == manifest.ProblemRequired || p.Code == manifest.ProblemUnavailable) && !slices.Contains(out, p.Field) {
			out = append(out, p.Field)
		}
	}
	return out
}
