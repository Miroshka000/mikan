package spec

import (
	"fmt"
	"maps"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// CheckEnv is what the check of a manifest goes by besides the manifest.
type CheckEnv struct {
	// Tier follows from where the manifest came from, never from the manifest (§2.5): official is
	// the catalog's alone and local what the admin uploaded.
	Tier Tier
	// DevMode is the owner's developer mode (§2.8). It matters to a process of the tier local.
	DevMode bool
	// PanelFeatures and HostFeatures are the capabilities the panel and its host have now (§12.2).
	PanelFeatures, HostFeatures []string
	// PanelHosts are the panel's own names: no secret goes to them (§9.3).
	PanelHosts []string
}

// Checked is a manifest this panel can install, as the consent and the install take it.
type Checked struct {
	// Grant is what the manifest asks and this panel gives. What it asks of a later phase, and
	// what is optional and unknown here, waits in Grant.Inactive (§3.4).
	Grant Grant
	// Assessment is the danger of Grant for the tier (§4.2).
	Assessment Assessment
	// Optional are the scopes of Grant the admin may leave out (§4.8), in its order.
	Optional []string
	// Events are the types of the subscription whose events the panel delivers now, each with a
	// scope of Grant that reads it (EventTypes).
	Events []string
	// DevMode says that Grant holds what local has in developer mode alone: it is assessed as
	// such and lasts as long as the mode (dev_until, §2.8).
	DevMode bool
	// Texts are the author's words, fit to be shown.
	Texts Texts
}

// The codes of an InstallError besides those of package manifest, all of errors.yaml.
const (
	CodeNSReserved        = "ns_reserved"
	CodePublisherMismatch = "publisher_mismatch"
	CodeTierDenied        = "tier_denied"
	CodeHostOutdated      = "host_outdated"
)

// InstallError is why the panel does not install a manifest.
type InstallError struct {
	// Code is a code of errors.yaml.
	Code string
	// Value is what errors[0].value carries: the JSON pointer of the field under
	// manifest_invalid, the scope or contributes.<path> under tier_denied, the namespace under
	// ns_reserved, the missing capability under panel_outdated and host_outdated.
	Value string
	// Reason says what is wrong, for the addon's author.
	Reason string
}

func (e *InstallError) Error() string {
	if e.Value == "" {
		return e.Code + ": " + e.Reason
	}
	return fmt.Sprintf("%s %q: %s", e.Code, e.Value, e.Reason)
}

// ParseRefusal is the refusal of a manifest manifest.Parse did not take.
func ParseRefusal(e *manifest.Error) *InstallError {
	value := e.Pointer
	if e.Code == manifest.CodePanelOutdated {
		value = e.Feature
	}
	if e.Code == manifest.CodeSignature {
		value = ""
	}
	return &InstallError{Code: e.Code, Value: value, Reason: e.Reason}
}

// invalid refuses the manifest for the field at the JSON pointer.
func invalid(pointer, format string, args ...any) *InstallError {
	return &InstallError{Code: manifest.CodeInvalid, Value: pointer, Reason: fmt.Sprintf(format, args...)}
}

// CheckManifest checks a manifest Parse gave against the contract and what this panel is (§4.5)
// and turns it into the grant it asks. In this order, the first refusal ending it:
//
//  1. engines.features: capabilities the panel has not, 409 panel_outdated;
//  2. what is wrong on any panel or for the tier, 422 manifest_invalid: the words, the scopes
//     with their selectors, fields and limits, why, the contributions and the subscription, the
//     hosts, the secrets, the runtime;
//  3. what the tier may not hold: a reserved namespace, 403 ns_reserved, and a scope or a
//     contribution, 403 tier_denied;
//  4. phases, which refuse nothing: what this panel opens later goes to Grant.Inactive;
//  5. what the open rest needs of the host, 409 host_outdated.
//
// It asks nothing of the network and does not change m, so one parsed manifest may be checked
// by many requests at once. The registry of the image is judged by its name; whoever has the
// image pulled looks the name up right before.
func CheckManifest(m *manifest.Manifest, env CheckEnv) (Checked, *InstallError) {
	c := &manifestCheck{m: m, env: env, devMode: inDevMode(env.Tier, env.DevMode, m.Runtime.Type), texts: TextsOf(m)}
	c.asked.Namespace = namespaceOf(m.Ref)
	c.asked.ContactsWindowDays = m.Contacts.WindowDays
	for _, step := range []func() *InstallError{
		c.panelFeatures,
		c.words, c.permissions, c.contributions, c.subscription, c.egress, c.secrets, c.runtime, c.source,
		c.publisher, func() *InstallError { return c.tier(c.asked, c.devMode) },
	} {
		if e := step(); e != nil {
			return Checked{}, e
		}
	}
	g := c.openGrant()
	if e := c.hostFeatures(g); e != nil {
		return Checked{}, e
	}
	return c.checked(g)
}

// manifestCheck is one run of CheckManifest. Its steps fill asked, the whole of what the
// manifest asks with what waits for a later phase.
type manifestCheck struct {
	m   *manifest.Manifest
	env CheckEnv
	// devMode is inDevMode's for the manifest.
	devMode bool
	texts   Texts
	asked   Grant
	// unsupported are the optional scopes and contributions this panel does not know, and closed
	// the secrets of a kind it does not run yet.
	unsupported, closed []Inactive
	optional            []string
	events              []string
}

// checked assesses the grant and gives the answer of the check.
func (c *manifestCheck) checked(g Grant) (Checked, *InstallError) {
	// A grant that holds nothing of the developer mode outlives it, so it counts without the mode.
	devMode := c.devMode && c.tier(g, false) != nil
	a, err := Assess(g, c.env.Tier, devMode)
	if err != nil {
		return Checked{}, invalid("", "%v", err)
	}
	return Checked{
		Grant: g, Assessment: a, DevMode: devMode, Events: c.events, Texts: c.texts,
		Optional: slices.DeleteFunc(slices.Clone(c.optional), func(s string) bool { return !asksScope(g, s) }),
	}, nil
}

// panelFeatures wants every capability engines.features names.
func (c *manifestCheck) panelFeatures() *InstallError {
	for _, f := range c.m.Requires.Features {
		if !slices.Contains(c.env.PanelFeatures, f) {
			return &InstallError{Code: manifest.CodePanelOutdated, Value: f, Reason: "this panel has no such capability"}
		}
	}
	return nil
}

// words wants every text the schema requires, and the why of contacts, to show something: what
// hides is gone from the texts by now, so a name of invisible characters is none.
func (c *manifestCheck) words() *InstallError {
	texts := map[string]manifest.Text{"/name": c.texts.Name, "/description": c.texts.Description}
	if c.m.Contacts.Why != nil {
		texts["/contacts/why"] = c.texts.Contacts
	}
	for i, p := range c.m.Permissions {
		if p.Why != nil {
			texts[fmt.Sprintf("/permissions/%d/why", i)] = c.texts.Why[p.Scope]
		}
	}
	for name, s := range c.texts.Secrets {
		texts["/secrets/"+name+"/title"] = s.Title
	}
	if ui := c.m.Contributes.UI; ui != nil {
		for i, p := range ui.Pages {
			texts[fmt.Sprintf("/contributes/ui/pages/%d/title", i)] = c.texts.Pages[p.ID]
		}
	}
	for at, f := range c.m.Settings.All() {
		if f.Title != nil {
			texts[at+"/title"] = CleanText(f.Title, titleMax)
		}
	}
	for _, at := range slices.Sorted(maps.Keys(texts)) {
		if !shown(texts[at]) {
			return invalid(at, "the text shows nothing in ru or en")
		}
	}
	return nil
}

// asksScope says whether the grant has a permission of the scope.
func asksScope(g Grant, scope string) bool {
	return slices.ContainsFunc(g.Permissions, func(p Permission) bool { return p.Scope == scope })
}
