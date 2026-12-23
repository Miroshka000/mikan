package spec

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// officialImages is where the images of official addons are, and those of no one else (§2.5).
const officialImages = "ghcr.io/getmikan/"

// runtime takes the runtime by the tier (§11): a process is the admin's own, and an image the
// host pulls on the author's word comes from a public registry.
func (c *manifestCheck) runtime() *InstallError {
	r, tier := c.m.Runtime, c.env.Tier
	switch {
	case r.Type == manifest.RuntimeExternal && tier != TierLocal:
		return invalid("/runtime/type", "external is a process of the admin's: only a local addon runs so")
	case r.Type != manifest.RuntimeContainer:
	case tier == TierOfficial && !strings.HasPrefix(r.Image, officialImages):
		return invalid("/runtime/image", "the image of an official addon is in %s", officialImages)
	case tier != TierLocal && !PublicRegistry(r.Image):
		return invalid("/runtime/image", "%s is no public registry", RegistryHost(r.Image))
	}
	c.asked.Runtime = Runtime{Type: r.Type, Image: r.Image, MemMB: r.MemMB, CPUs: r.CPUs}
	return runtimeNumbers(c.asked.Runtime)
}

// runtimeNumbers holds the memory and the CPU to the contract's bounds once more after Parse: 0
// is no limit at all to docker, so a number lost on the way would give the addon the whole host.
func runtimeNumbers(r Runtime) *InstallError {
	for _, n := range []struct {
		field string
		value float64
	}{{"mem_mb", float64(r.MemMB)}, {"cpus", r.CPUs}} {
		l, bound := RuntimeLimits[r.Type+"."+n.field]
		if !bound || n.value == 0 && !l.HasDefault { // left out, and the contract has no number for it
			continue
		}
		if !(n.value >= l.Min && n.value <= l.Max) { // NaN is neither
			return invalid("/runtime/"+n.field, "want %v to %v", l.Min, l.Max)
		}
	}
	return nil
}

// source wants the repository and the commit of a verified addon, which the marketplace builds.
func (c *manifestCheck) source() *InstallError {
	if c.env.Tier == TierVerified && c.m.Source == nil {
		return invalid("/source", "a verified addon names the source it is built from")
	}
	return nil
}

// The namespaces of official addons and of the admin's own unsigned ones (§2.1).
const (
	officialNamespace = "getmikan"
	localNamespace    = "local"
)

// closedNamespaces are nobody's.
var closedNamespaces = []string{"mikan", "core", "legacy", "x"}

// ReservedNamespace says whether an addon of the tier may not come in the namespace ns (§2.1):
// getmikan is of official ones, local of those the admin uploads unsigned, the rest nobody's.
func ReservedNamespace(ns string, tier Tier, signed bool) bool {
	switch ns {
	case officialNamespace:
		return tier != TierOfficial
	case localNamespace:
		return tier != TierLocal || signed
	}
	return slices.Contains(closedNamespaces, ns)
}

func namespaceOf(ref string) string {
	ns, _, _ := strings.Cut(ref, "/")
	return ns
}

// publisher holds the namespace to its owner (§2.1, §2.5) and takes the fingerprint of the key.
func (c *manifestCheck) publisher() *InstallError {
	ns, official := c.asked.Namespace, c.env.Tier == TierOfficial
	switch {
	case c.m.Publisher == nil && (c.env.Tier != TierLocal || ns != localNamespace):
		return &InstallError{Code: manifest.CodeSignature, Reason: "only local/<name>, which the admin uploads, goes unsigned"}
	case ReservedNamespace(ns, c.env.Tier, c.m.Publisher != nil):
		return &InstallError{Code: CodeNSReserved, Value: ns, Reason: "the namespace is not for an addon that comes this way"}
	case ns != officialNamespace && official:
		return &InstallError{Code: CodePublisherMismatch, Reason: "the catalog has the addons of getmikan alone"}
	case c.m.Publisher == nil:
		return nil
	}
	key, err := addontrust.ParsePublisherKey(c.m.Publisher.Key)
	if err != nil {
		return invalid("/publisher/key", "%v", err)
	}
	c.asked.PublisherFP = addontrust.Fingerprint(key)
	return nil
}

// contributesPrefix comes before a path of contributes where a refusal or a capability of the
// host names it (host_features.yaml needed_for).
const contributesPrefix = "contributes."

// installTiers are the tiers an addon installs at: core is the panel's own code.
var installTiers = []Tier{TierOfficial, TierVerified, TierCommunity, TierLocal}

// tier wants every part of the grant for the tier (§2.5), alone and together: what a tier holds
// only without a way out of the panel (§7.6) refuses a grant that has one.
func (c *manifestCheck) tier(g Grant, devMode bool) *InstallError {
	tier := c.env.Tier
	if !slices.Contains(installTiers, tier) {
		return tierDenied(string(tier), errors.New("no addon installs at this tier"))
	}
	for _, p := range g.Permissions {
		if err := Eligible(p, tier, devMode, c.m.Runtime.Type, c.env.HostBuilt); err != nil {
			return tierDenied(p.Scope, err)
		}
	}
	for _, path := range g.Contributes {
		if err := eligibleContribution(path, tier, devMode); err != nil {
			return tierDenied(contributesPrefix+path, err)
		}
	}
	if slices.Contains(g.Contributes, hooksPath) {
		for _, h := range c.m.Contributes.Hooks {
			if err := eligibleHook(h.Point, tier, devMode); err != nil {
				return tierDenied(contributesPrefix+hooksPath, err)
			}
		}
	}
	_, err := Assess(g, tier, devMode)
	var held *outputChannelsError
	switch {
	case errors.As(err, &held):
		return tierDenied(held.held[0], err)
	case err != nil:
		return invalid("", "%v", err)
	}
	return nil
}

func tierDenied(what string, err error) *InstallError {
	return &InstallError{Code: CodeTierDenied, Value: what, Reason: err.Error()}
}

// openGrant is what this panel gives now of the grant asked (§3.4): a contribution or a scope of
// a later phase waits in Inactive. Those that carry hosts into the grant, bot.links and payment,
// are of the phase that is open.
func (c *manifestCheck) openGrant() Grant {
	g := c.asked
	g.Contributes, g.Permissions = nil, nil
	for _, path := range c.asked.Contributes {
		// A subscription whose every event waits for a later phase waits with them.
		if contributionPhase(path, c.env.Tier) > OpenPhase || path == subscribePath && len(c.events) == 0 {
			g.Inactive = append(g.Inactive, Inactive{Point: path, Reason: InactivePhase})
			continue
		}
		g.Contributes = append(g.Contributes, path)
	}
	for _, p := range c.asked.Permissions {
		if !c.opens(p.Scope) {
			g.Inactive = append(g.Inactive, Inactive{Scope: p.Scope, Reason: InactivePhase})
			continue
		}
		g.Permissions = append(g.Permissions, p)
	}
	g.Inactive = slices.Concat(g.Inactive, c.closed, c.unsupported)
	return g
}

// opens says whether a scope the manifest asks does anything in this phase: it is open, and the
// manifest asks each scope it needs now. bot:chats without the holder waits for that of bot:send.
func (c *manifestCheck) opens(scope string) bool {
	return scopeOpen(Scopes[scope]) && MissingScope(scope, func(needed string) bool { return asksScope(c.asked, needed) }) == ""
}

// hostFeatures wants the capabilities of the host the runtime and the open contributions need
// (§14.2, host_features.yaml needed_for).
func (c *manifestCheck) hostFeatures(g Grant) *InstallError {
	needs := []string{"runtime." + g.Runtime.Type}
	for _, path := range g.Contributes {
		needs = append(needs, contributesPrefix+path)
	}
	for _, name := range slices.Sorted(maps.Keys(HostFeatures)) {
		i := slices.IndexFunc(needs, func(n string) bool { return slices.Contains(HostFeatures[name].NeededFor, n) })
		if i < 0 {
			continue
		}
		if missing := missingHostFeature(name, c.env.HostFeatures); missing != "" {
			return &InstallError{Code: CodeHostOutdated, Value: missing, Reason: "the host has no such capability, and " + needs[i] + " needs it"}
		}
	}
	return nil
}

// missingHostFeature is the capability the host lacks to have the one named: that itself, one of
// a later phase included, or one it makes no sense without; "" for none.
func missingHostFeature(name string, have []string) string {
	f := HostFeatures[name]
	if f.Phase > OpenPhase || !slices.Contains(have, name) {
		return name
	}
	for _, r := range f.Requires {
		if missing := missingHostFeature(r, have); missing != "" {
			return missing
		}
	}
	return ""
}
