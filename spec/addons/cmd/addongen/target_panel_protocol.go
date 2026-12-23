package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"

	addonspec "mikan/spec/addons"
)

// panelMinor is a minor of the addon API, 3.N.
var panelMinor = regexp.MustCompile(`^([0-9]+)\.([0-9]+)$`)

// writeFeatures writes the addon-api version and the capabilities of the panel and the SDK.
func (w *panelWriter) writeFeatures(f addonspec.FeaturesFile) error {
	versions, err := panelAPIVersions(f.AddonAPI)
	if err != nil {
		return err
	}
	fmt.Fprintf(&w.b, "\n// AddonAPI is the minor of the addon API this panel speaks (§14.1).\nconst AddonAPI = %q\n", f.AddonAPI)
	fmt.Fprintf(&w.b, "\n// AddonAPIVersions are the minors the panel serves, oldest first: 3.x only adds (§14.2).\nvar AddonAPIVersions = %s\n", panelStrings(versions))
	w.b.WriteString("\n// Features are the capabilities of the panel and the SDK by name (§12.2): the handshake\n// returns those of the panel's open phase the SDK names too.\nvar Features = map[string]Feature{\n")
	for _, name := range slices.Sorted(maps.Keys(f.Features.Items)) {
		ft := f.Features.Items[name]
		title, err := panelText(ft.Title)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		side := map[string]string{addonspec.FeatureSidePanel: "FeatureOfPanel", addonspec.FeatureSideSDK: "FeatureOfSDK"}[ft.Side]
		if side == "" {
			return fmt.Errorf("%s: side %q", name, ft.Side)
		}
		fmt.Fprintf(&w.b, "\t%q: {Name: %q, Side: %s, Since: %q, Phase: %d, Title: %s},\n", name, name, side, ft.Since, ft.Phase, title)
	}
	w.b.WriteString("}\n")
	return nil
}

// panelAPIVersions are 3.0 up to the given minor.
func panelAPIVersions(minor string) ([]string, error) {
	m := panelMinor.FindStringSubmatch(minor)
	if m == nil {
		return nil, fmt.Errorf("addon_api %q is not a minor such as 3.0", minor)
	}
	last, err := strconv.Atoi(m[2])
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, last+1)
	for n := 0; n <= last; n++ {
		out = append(out, m[1]+"."+strconv.Itoa(n))
	}
	return out, nil
}

// writeHostFeatures writes the capabilities of the host (§12.2, §14.1).
func (w *panelWriter) writeHostFeatures(f addonspec.HostFeaturesFile) error {
	w.b.WriteString("\n// HostFeatures are the capabilities of the host by name: what each needs and what the panel\n// does not run without it (§14.2).\nvar HostFeatures = map[string]HostFeature{\n")
	for _, name := range slices.Sorted(maps.Keys(f.Features.Items)) {
		h := f.Features.Items[name]
		title, err := panelText(h.Title)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fmt.Fprintf(&w.b, "\t%q: {Name: %q, Since: %q, Phase: %d, Requires: %s, NeededFor: %s, Title: %s},\n",
			name, name, h.Since, h.Phase, panelStrings(h.Requires), panelStrings(h.NeededFor), title)
	}
	w.b.WriteString("}\n")
	return nil
}

// writeInbox writes the limits of a poll and of texts, the lanes and the kinds (§12.3).
func (w *panelWriter) writeInbox(in addonspec.InboxFile) error {
	fmt.Fprintf(&w.b, "\n// Limits of the inbox (§12.3).\nconst (\n\tInboxPollMaxItems = %d\n\tInboxPollWaitMaxMS = %d\n\tInboxPendingPollsMax = %d\n",
		in.Poll.Max.Max, in.Poll.WaitMS.Max, in.Poll.PendingMax)
	fmt.Fprintf(&w.b, "\tInboxProblemsMax = %d\n\tInboxMessageMax = %d\n\tInboxLeasePrefix = %q\n\tInboxLeaseBits = %d\n)\n",
		in.Problems.Max, in.Problems.MessageMax, in.Lease.Prefix, in.Lease.Bits)
	fmt.Fprintf(&w.b, "\n// InboxCodePattern is what a code an addon gives the admin looks like: in problems, answers and status.\nconst InboxCodePattern = %s\n",
		strconv.Quote(in.Problems.Code))
	fmt.Fprintf(&w.b, "\n// LaneOrder is the order a poll fills its answer in.\nvar LaneOrder = %s\n", panelStrings(in.Poll.Order))
	w.b.WriteString("\n// Lanes of the inbox by name (§12.3).\nvar Lanes = map[string]Lane{\n")
	for _, name := range slices.Sorted(maps.Keys(in.Lanes.Items)) {
		l := in.Lanes.Items[name]
		if l.ID != addonspec.InboxIDInteger && l.ID != addonspec.InboxIDString {
			return fmt.Errorf("lane %s: id %q is neither %s nor %s", name, l.ID, addonspec.InboxIDInteger, addonspec.InboxIDString)
		}
		fmt.Fprintf(&w.b, "\t%q: {Name: %q, Since: %q, Phase: %d, IntegerIDs: %t, InFlight: %d, DeadlineMS: %s,\n\t\tLeaseMS: %d, Extend: %t, ExtendMaxMS: %d, Ack: %t, Point: %q, Kinds: %s},\n",
			name, name, l.Since, l.Phase, l.ID == addonspec.InboxIDInteger, l.InFlight, panelRange(l.DeadlineMS),
			l.LeaseMS, l.Extend, l.ExtendMaxMS, l.Ack, l.Point, panelStrings(kindsOfLane(in, name)))
	}
	w.b.WriteString("}\n\n// InboxKinds are the kinds of items by name: the lane, the phase and what brings each (§12.3).\nvar InboxKinds = map[string]InboxKind{\n")
	for _, name := range slices.Sorted(maps.Keys(in.Kinds.Items)) {
		k := in.Kinds.Items[name]
		deadline := panelKindRange(k.DeadlineMS)
		fmt.Fprintf(&w.b, "\t%q: {Name: %q, Lane: %q, Since: %q, Phase: %d, Point: %q, Part: %q, Event: %q, DeadlineMS: %s, Ctx: %s},\n",
			name, name, k.Lane, k.Since, k.Phase, k.Point, k.Part, k.Event, deadline, panelStrings(k.Ctx))
	}
	w.b.WriteString("}\n")
	return nil
}

// kindsOfLane are the kinds of a lane in the file's order.
func kindsOfLane(in addonspec.InboxFile, lane string) []string {
	var out []string
	for _, name := range in.Kinds.Keys {
		if in.Kinds.Items[name].Lane == lane {
			out = append(out, name)
		}
	}
	return out
}

func panelRange(r addonspec.IntRange) string {
	return fmt.Sprintf("IntRange{Min: %d, Max: %d, Default: %d}", r.Min, r.Max, r.Default)
}

// panelKindRange is a kind's own deadline, the zero range when it takes the lane's.
func panelKindRange(r *addonspec.IntRange) string {
	if r == nil {
		return "IntRange{}"
	}
	return panelRange(*r)
}

// writeRatedOps writes the operations that count in rps alone whatever their method: those of the
// protocol itself (rate: protocol) and those that change nothing in the panel (rate: read).
func (w *panelWriter) writeRatedOps(f addonspec.AddonAPIFile) error {
	byRate := map[string][]string{addonspec.RateProtocol: nil, addonspec.RateRead: nil}
	for _, area := range f.Areas {
		for _, op := range area.Operations {
			if op.Rate == "" {
				continue
			}
			if _, known := byRate[op.Rate]; !known {
				return fmt.Errorf("%s: rate %q", op.Op, op.Rate)
			}
			byRate[op.Rate] = append(byRate[op.Rate], op.Op)
		}
	}
	w.b.WriteString("\n// ProtocolOps are the calls of the protocol itself: they count in rps and never in mutations,\n// or a poll and an answer would eat what the addon may change (§6.5).\nvar ProtocolOps = map[string]bool{\n")
	w.writeOpSet(byRate[addonspec.RateProtocol])
	w.b.WriteString("\n// ReadOps are the calls that change nothing in the panel though most of them are POST, such as\n// net/fetch: they count in rps and never in mutations, and need no Idempotency-Key (§9.3).\nvar ReadOps = map[string]bool{\n")
	w.writeOpSet(byRate[addonspec.RateRead])
	return nil
}

// writeOpSet writes the entries of a set of operations and closes it.
func (w *panelWriter) writeOpSet(ops []string) {
	for _, op := range slices.Sorted(slices.Values(ops)) {
		fmt.Fprintf(&w.b, "\t%q: true,\n", op)
	}
	w.b.WriteString("}\n")
}

// writeEgressRules writes what the check of a manifest needs of egress.yaml: masks, the hosts of a
// tier, Telegram's names and the headers inject.header may not name (§3.2, §9.3, §10.4). The proxy
// and net/fetch take the whole of it from internal/egress.
func (w *panelWriter) writeEgressRules(e addonspec.EgressFile) error {
	tiers, err := w.refs("Tier", e.Hosts.MaskTiers)
	if err != nil {
		return err
	}
	w.b.WriteString("\n// EgressMaskPrefix starts a host of egress with a mask: \"*.example.com\" is one label over\n// example.com and never example.com itself (§10.4). What follows it is no public suffix.\n")
	fmt.Fprintf(&w.b, "const EgressMaskPrefix = %q\n\n// EgressMaskTiers are the tiers whose manifests may have masks.\nvar EgressMaskTiers = %s\n", e.Hosts.Mask.Prefix, tiers)
	w.b.WriteString("\n// EgressHostsMax bounds the hosts of egress in a manifest; a tier that is not here has the schema's\n// limit alone.\nvar EgressHostsMax = map[Tier]int{\n")
	for _, tier := range slices.Sorted(maps.Keys(e.Hosts.Max)) {
		ref, err := w.ref("Tier", tier)
		if err != nil {
			return err
		}
		fmt.Fprintf(&w.b, "\t%s: %d,\n", ref, e.Hosts.Max[tier])
	}
	fmt.Fprintf(&w.b, "}\n\n// EgressClosedPorts are the ports no manifest opens a host on: services that read lines of text\n// listen there (§10.4).\nvar EgressClosedPorts = %#v\n", e.Hosts.ClosedPorts)
	w.b.WriteString("\n// TelegramSuffixes are closed as names of Telegram, each one and all below it, in egress and in the\n// hosts of secrets (§10.4).\n")
	fmt.Fprintf(&w.b, "var TelegramSuffixes = %s\n", panelStrings(e.Telegram.Suffixes))
	w.b.WriteString("\n// DeniedInjectHeaders are the headers inject.header of a secret may not name, in lower case, those\n// net/fetch refuses, those it drops and those that ask for a part of an answer, and DeniedInjectHeaderPrefixes what such a header starts\n// with (§9.3).\nvar (\n")
	fmt.Fprintf(&w.b, "\tDeniedInjectHeaders = %s\n\tDeniedInjectHeaderPrefixes = %s\n)\n", panelStrings(lowerAll(slices.Concat(e.Fetch.DeniedHeaders, e.Fetch.DroppedHeaders, e.Fetch.RangeHeaders))), panelStrings(lowerAll(e.Fetch.DeniedHeaderPrefixes)))
	return nil
}

// panelRuntimeSchema is the part of manifest.schema.json with the runtimes and their numbers.
type panelRuntimeSchema struct {
	Defs struct {
		Runtime struct {
			Properties struct {
				Type struct {
					Enum []string `json:"enum"`
				} `json:"type"`
			} `json:"properties"`
			OneOf []struct {
				Properties map[string]struct {
					Type    string   `json:"type"`
					Const   string   `json:"const"`
					Minimum *float64 `json:"minimum"`
					Maximum *float64 `json:"maximum"`
					Default *float64 `json:"default"`
				} `json:"properties"`
			} `json:"oneOf"`
		} `json:"runtime"`
	} `json:"$defs"`
}

// writeRuntimeLimits writes the runtime kinds and the bounds of their numbers (§3.2, §11).
func (w *panelWriter) writeRuntimeLimits(schema json.RawMessage) error {
	var s panelRuntimeSchema
	if err := json.Unmarshal(schema, &s); err != nil {
		return err
	}
	fmt.Fprintf(&w.b, "\n// RuntimeTypes are the values of runtime.type (§11).\nvar RuntimeTypes = %s\n", panelStrings(s.Defs.Runtime.Properties.Type.Enum))
	limits := map[string]string{}
	for _, kind := range s.Defs.Runtime.OneOf {
		for prop, p := range kind.Properties {
			if p.Type != "integer" && p.Type != "number" {
				continue
			}
			if p.Minimum == nil || p.Maximum == nil {
				return fmt.Errorf("runtime %s.%s: want minimum and maximum", kind.Properties["type"].Const, prop)
			}
			def, hasDef := 0.0, p.Default != nil
			if hasDef {
				def = *p.Default
			}
			limits[kind.Properties["type"].Const+"."+prop] = fmt.Sprintf("{Integer: %t, Min: %v, Max: %v, Default: %v, HasDefault: %t}",
				p.Type == "integer", *p.Minimum, *p.Maximum, def, hasDef)
		}
	}
	w.b.WriteString("\n// RuntimeLimits bound the numbers of runtime by <type>.<field>, such as container.mem_mb (§3.2).\nvar RuntimeLimits = map[string]RuntimeLimit{\n")
	for _, key := range slices.Sorted(maps.Keys(limits)) {
		fmt.Fprintf(&w.b, "\t%q: %s,\n", key, limits[key])
	}
	w.b.WriteString("}\n")
	return nil
}

// panelProtocolTypes are the types of the tables above, written after the header.
const panelProtocolTypes = `
// FeatureSide says who offers a feature.
type FeatureSide int

// Sides of a feature.
const (
	// FeatureOfPanel is offered by the panel: the handshake may return it and engines.features
	// of a manifest may name it.
	FeatureOfPanel FeatureSide = iota + 1
	// FeatureOfSDK is what an SDK says of itself; the panel only keeps it.
	FeatureOfSDK
)

// Feature is a capability of the panel or the SDK (§12.2); Phase is the phase of the release
// plan in which its side offers it.
type Feature struct {
	Name  string
	Side  FeatureSide
	Since string
	Phase int
	Title Text
}

// HostFeature is a capability of the host. NeededFor names what the panel does not run
// without it: runtime.<type> or contributes.<path>.
type HostFeature struct {
	Name      string
	Since     string
	Phase     int
	Requires  []string
	NeededFor []string
	Title     Text
}

// Point is an extension point (§8). It opens in Phase, or by Phases keyed by part or tier
// when they differ. Contributes is the manifest path that declares it, "" when a part or
// nothing does. Unset fields of a part come from its point.
type Point struct {
	Name           string
	Since          string
	Phase          int
	Phases         map[string]int
	Section        string
	Contributes    string
	Internal       bool
	Tiers          []Tier
	DevMode        bool
	Exclusive      bool
	Danger         PointDanger
	Scopes         []string
	OptionalScopes []string
	// Requires are host features or panel settings (addons_domain) the point needs.
	Requires      []string
	RequiresPoint string
	Budgets       []string
	Parts         map[string]PointPart
	Title         Text
}

// PointDanger is a point's level. The zero Danger is "scopes": the point has no level of
// its own and takes the max of its scopes'. ByTier replaces Base for a tier.
type PointDanger struct {
	Base   Danger
	ByTier map[Tier]Danger
}

// PointPart is a part of a point with its own path, scopes, tiers, danger or phase.
type PointPart struct {
	Contributes              string
	Scopes                   []string
	Tiers                    []Tier
	DevMode                  bool
	Danger                   *PointDanger
	RequiresPoint            string
	Budgets                  []string
	HooksAllowed             []string
	May                      []string
	RequiresNoOutputChannels bool
}

// Contribution is the point, and the part when it has one, of a contributes path.
type Contribution struct {
	Point, Part string
}

// IntRange bounds a number; Default is 0 when the range has none.
type IntRange struct {
	Min, Max, Default int
}

// Lane is a lane of the inbox (§12.3). InFlight is how many items of an installation it holds
// at once; ExtendMaxMS is the longest a lease lives with its extensions; Point, when set, is
// the point an installation needs to get the lane.
type Lane struct {
	Name        string
	Since       string
	Phase       int
	IntegerIDs  bool
	InFlight    int
	DeadlineMS  IntRange
	LeaseMS     int
	Extend      bool
	ExtendMaxMS int
	Ack         bool
	Point       string
	Kinds       []string
}

// InboxKind is a kind of item. Point and Part name the contribution that brings it, Event
// the events.yaml entry its body carries; a kind of neither is the protocol's own.
// DeadlineMS is the kind's own, the zero range when it takes the lane's.
type InboxKind struct {
	Name       string
	Lane       string
	Since      string
	Phase      int
	Point      string
	Part       string
	Event      string
	DeadlineMS IntRange
	Ctx        []string
}

// RuntimeLimit bounds a number of the manifest's runtime; Integer numbers have no fraction.
type RuntimeLimit struct {
	Integer         bool
	Min, Max        float64
	Default         float64
	HasDefault      bool
}
`
