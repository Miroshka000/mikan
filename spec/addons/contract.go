// Package addonspec is the addon protocol v3 contract: scopes, field classes, events,
// extension points, operations, budgets, errors, the Bot API methods of the bot holder, the
// capabilities of the panel and the SDK, the inbox, the documents of trust, the files the panel
// and the host exchange and an addon's way out. The YAML and JSON Schema files next to this one
// are the only source; generators and checks read them through Load, which refuses unknown keys
// so a typo cannot silently drop a rule.
package addonspec

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

//go:embed *.yaml official/*.yaml operations/*.yaml manifest.schema.json trust/*.schema.json
var files embed.FS

// manifestSchemaFile is the JSON Schema of the manifest, as trust.yaml names it.
const manifestSchemaFile = "manifest.schema.json"

// Contract is every file of the contract, parsed.
type Contract struct {
	Scopes       ScopesFile
	Fields       map[string]map[string]string // schema or model -> field -> class
	Events       EventsFile
	Points       PointsFile
	Never        []NeverRule
	Budgets      BudgetsFile
	Errors       ErrorsFile
	HostFeatures HostFeaturesFile
	Features     FeaturesFile
	Inbox        InboxFile
	Trust        TrustFile
	Host         HostFile
	Egress       EgressFile
	Bridge       BridgeFile
	BotMethods   BotMethodsFile
	Telegram     OfficialAddonFile
	Operations   []OperationsFile // in file name order
	AddonAPI     AddonAPIFile
	// ManifestSchema is the JSON Schema of the v3 manifest, kept raw for validators.
	ManifestSchema json.RawMessage
	// TrustSchemas are the JSON Schemas of trust/ by path, such as trust/catalog_index.schema.json.
	TrustSchemas map[string]json.RawMessage
}

// Text is a human text by language: ru, en.
type Text map[string]string

// Ordered is a YAML mapping that keeps the file's key order, which the author docs follow.
// Each value is decoded strictly on its own.
type Ordered[T any] struct {
	Keys  []string
	Items map[string]T
}

// Get returns the value under key.
func (o Ordered[T]) Get(key string) (T, bool) {
	v, ok := o.Items[key]
	return v, ok
}

// UnmarshalYAML keeps the key order and refuses duplicate keys.
func (o *Ordered[T]) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: want a mapping", n.Line)
	}
	o.Keys, o.Items = nil, map[string]T{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i].Value, n.Content[i+1]
		if _, dup := o.Items[key]; dup {
			return fmt.Errorf("line %d: duplicate key %q", n.Content[i].Line, key)
		}
		var v T
		if err := decodeStrict(val, &v); err != nil {
			return fmt.Errorf("%s (line %d): %w", key, val.Line, err)
		}
		o.Keys = append(o.Keys, key)
		o.Items[key] = v
	}
	return nil
}

// decodeStrict decodes a node refusing unknown fields. yaml.v3 drops KnownFields once a
// custom unmarshaler takes over, so the node goes through a fresh strict decoder.
func decodeStrict(n *yaml.Node, out any) error {
	b, err := yaml.Marshal(resolveAliases(n))
	if err != nil {
		return err
	}
	return decodeBytes(b, out)
}

// resolveAliases copies n with every alias replaced by its target: a sub-node marshalled
// alone would otherwise refer to an anchor outside it.
func resolveAliases(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.AliasNode && n.Alias != nil {
		return resolveAliases(n.Alias)
	}
	c := *n
	c.Anchor = ""
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, sub := range n.Content {
		c.Content[i] = resolveAliases(sub)
	}
	return &c
}

func decodeBytes(b []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// ── scopes.yaml ──────────────────────────────────────────────────────────────

// ScopesFile is scopes.yaml.
type ScopesFile struct {
	Format int            `yaml:"format"`
	Combos Ordered[Combo] `yaml:"combos"`
	Scopes Ordered[Scope] `yaml:"scopes"`
}

// Combo is a danger rule over a combination of permissions.
type Combo struct {
	When         yaml.Node           `yaml:"when"`
	SelfWritable map[string][]string `yaml:"self_writable"`
	Then         yaml.Node           `yaml:"then"`
}

// Scope is one scope of the catalogue.
type Scope struct {
	Since            string               `yaml:"since"`
	Phase            string               `yaml:"phase"`
	Resource         string               `yaml:"resource"`
	Title            Text                 `yaml:"title"`
	Consent          Text                 `yaml:"consent"`
	Objects          Objects              `yaml:"objects"`
	Fields           FieldsSpec           `yaml:"fields"`
	Danger           ScopeDanger          `yaml:"danger"`
	Tiers            []string             `yaml:"tiers"`
	DevMode          bool                 `yaml:"dev_mode"`
	Exclusive        bool                 `yaml:"exclusive"`
	Limits           Ordered[Limit]       `yaml:"limits"`
	TierLimits       map[string]TierLimit `yaml:"tier_limits"`
	Review           Review               `yaml:"review"`
	V2               []string             `yaml:"v2"`
	Requires         []string             `yaml:"requires"`
	RequiresInPhase1 []string             `yaml:"requires_in_phase_1"`
}

// Objects are the selectors a permission may use.
type Objects struct {
	Allowed []string `yaml:"allowed"`
	Default *string  `yaml:"default"`
}

// FieldsSpec is the base field class and the classes that can be asked for.
type FieldsSpec struct {
	Base     string   `yaml:"base"`
	Optional []string `yaml:"optional"`
}

// ScopeDanger is the base danger level and its raises.
type ScopeDanger struct {
	Base    string            `yaml:"base"`
	Objects map[string]string `yaml:"objects"`
	Fields  map[string]string `yaml:"fields"`
	Tiers   map[string]string `yaml:"tiers"`
	Combos  []string          `yaml:"combos"`
}

// Limit is a scope's budget: default and maximum (units and windows are in budgets.yaml).
// Default and Max are a number, a size string such as 100TiB, null or a {min, max} range.
type Limit struct {
	Default any      `yaml:"default"`
	Max     any      `yaml:"max"`
	Tiers   []string `yaml:"tiers"`
}

// TierLimit narrows a scope for one tier.
type TierLimit struct {
	Decisions        []string `yaml:"decisions"`
	NoOutputChannels bool     `yaml:"no_output_channels"`
}

// Review is the registry indexer's rule for the scope.
type Review struct {
	Registry string    `yaml:"registry"`
	ManualIf *ManualIf `yaml:"manual_if"`
}

// ManualIf lists what turns an automatic review into a manual one.
type ManualIf struct {
	Objects []string `yaml:"objects"`
	Fields  []string `yaml:"fields"`
}

// ── never.yaml and operations/*.yaml ─────────────────────────────────────────

// NeverRule closes operations for every addon.
type NeverRule struct {
	Match  NeverMatch `yaml:"match"`
	Reason string     `yaml:"reason"`
}

// NeverMatch matches by OpenAPI tag or by operationId.
type NeverMatch struct {
	Tag string   `yaml:"tag"`
	Ops []string `yaml:"ops"`
}

// OperationsFile is one file of operations/.
type OperationsFile struct {
	Name       string      `yaml:"-"`
	Format     int         `yaml:"format"`
	Area       string      `yaml:"area"`
	Operations []Operation `yaml:"operations"`
}

// Operation is one panel API operation with its scope or its never reason. RequiresFields
// are the classes the permission must hold for the call to be taken at all: an object
// addressed by a pii key such as tg_id tells who is a client by 200 or 404 alone.
// ExcludedObjects are selectors of the scope that do not open the operation.
type Operation struct {
	Op              string     `yaml:"op"`
	Method          string     `yaml:"method"`
	Path            string     `yaml:"path"`
	Scope           string     `yaml:"scope"`
	Never           string     `yaml:"never"`
	Object          *ObjectRef `yaml:"object"`
	Fields          []string   `yaml:"fields"`
	RequiresFields  []string   `yaml:"requires_fields"`
	ExcludedObjects []string   `yaml:"excluded_objects"`
	Budget          []string   `yaml:"budget"`
	Idempotency     string     `yaml:"idempotency"`
	Note            string     `yaml:"note"`
}

// ObjectRef says where the operation's object comes from.
type ObjectRef struct {
	From     string `yaml:"from"`
	Name     string `yaml:"name"`
	Resource string `yaml:"resource"`
}

// ── addon_api.yaml ─────────────────────────────────────────────────────────────

// AddonAPIFile is addon_api.yaml: the /api/v1 operations v3 adds for addons only. They are
// not routes of the panel yet, so they stay out of operations/, which a test holds to the router.
type AddonAPIFile struct {
	Format int            `yaml:"format"`
	Areas  []AddonAPIArea `yaml:"areas"`
}

// AddonAPIArea is a group of addon-only operations with its intro.
type AddonAPIArea struct {
	Name       string              `yaml:"name"`
	Title      Text                `yaml:"title"`
	Intro      Text                `yaml:"intro"`
	Operations []AddonAPIOperation `yaml:"operations"`
}

// Rates of an addon-only operation. One without a rate counts by its method: a GET in rps alone,
// any other in mutations too.
const (
	// RateProtocol marks a call of the protocol itself: it counts in rps, never in mutations (§6.5).
	RateProtocol = "protocol"
	// RateRead marks a call that changes nothing in the panel though its method is no GET, such as
	// net/fetch: it counts in rps, never in mutations, and takes no Idempotency-Key.
	RateRead = "read"
)

// ItemOptional is the Item of an operation that takes the header Mikan-Item: the id of the inbox
// item the addon makes the call for. The call then sees the secrets the admin has entered in the
// form that item checks and not saved yet (§12.5).
const ItemOptional = "optional"

// AddonAPIOperation is one addon-only operation with example bodies.
type AddonAPIOperation struct {
	Op          string     `yaml:"op"`
	Method      string     `yaml:"method"`
	Path        string     `yaml:"path"`
	Scope       string     `yaml:"scope"`
	Object      *ObjectRef `yaml:"object"`
	Interaction string     `yaml:"interaction"`
	Idempotency string     `yaml:"idempotency"`
	Item        string     `yaml:"item"`
	Rate        string     `yaml:"rate"`
	Ru          string     `yaml:"ru"`
	Query       string     `yaml:"query"`
	Request     yaml.Node  `yaml:"request"`
	Status      int        `yaml:"status"`
	Response    yaml.Node  `yaml:"response"`
}

// ── budgets.yaml ─────────────────────────────────────────────────────────────

// BudgetsFile is budgets.yaml.
type BudgetsFile struct {
	Format  int             `yaml:"format"`
	Budgets Ordered[Budget] `yaml:"budgets"`
}

// Budget is one budget. Default is a number or a map by tier or a {min, max} range.
type Budget struct {
	Unit         string        `yaml:"unit"`
	Window       *string       `yaml:"window"`
	Counter      string        `yaml:"counter"`
	Kind         string        `yaml:"kind"`
	Default      any           `yaml:"default"`
	Max          any           `yaml:"max"`
	Applies      []string      `yaml:"applies"`
	Tiers        []string      `yaml:"tiers"`
	Phase        string        `yaml:"phase"`
	Holder       *HolderBudget `yaml:"holder"`
	HolderCounts string        `yaml:"holder_counts"`
	Note         Text          `yaml:"note"`
}

// HolderBudget is how the bot holder counts the budget.
type HolderBudget struct {
	PerInteraction  int `yaml:"per_interaction"`
	InstallationMax int `yaml:"installation_max"`
}

// ── errors.yaml ──────────────────────────────────────────────────────────────

// ErrorsFile is errors.yaml.
type ErrorsFile struct {
	Format int                `yaml:"format"`
	Errors Ordered[ErrorCode] `yaml:"errors"`
}

// ErrorCode is one error code of the addon API. Values is the closed list of what Value may
// be, each with its meaning, when the list is fixed: the reasons of grant_suspended.
type ErrorCode struct {
	Status  int           `yaml:"status"`
	Since   string        `yaml:"since"`
	Where   []string      `yaml:"where"`
	Value   string        `yaml:"value"`
	Values  Ordered[Text] `yaml:"values"`
	Headers []string      `yaml:"headers"`
	Retry   bool          `yaml:"retry"`
	Text    Text          `yaml:"text"`
	Hint    Text          `yaml:"hint"`
	Note    Text          `yaml:"note"`
	Refs    []string      `yaml:"refs"`
}

// ── events.yaml ──────────────────────────────────────────────────────────────

// EventsFile is events.yaml.
type EventsFile struct {
	Format         int                 `yaml:"format"`
	Types          Ordered[FieldType]  `yaml:"types"`
	ClassesAllowed []string            `yaml:"classes_allowed"`
	Envelope       yaml.Node           `yaml:"envelope"`
	Fieldsets      Ordered[EventData]  `yaml:"fieldsets"`
	Groups         Ordered[EventGroup] `yaml:"groups"`
	Events         Ordered[Event]      `yaml:"events"`
	Notices        yaml.Node           `yaml:"notices"`
}

// FieldType is a field type of events and their JSON form.
type FieldType struct {
	JSON    string            `yaml:"json"`
	Format  string            `yaml:"format"`
	Unit    string            `yaml:"unit"`
	Pattern string            `yaml:"pattern"`
	Open    bool              `yaml:"open"`
	Shape   map[string]string `yaml:"shape"`
}

// EventGroup is a group of events with its read scope.
type EventGroup struct {
	Scope   *string     `yaml:"scope"`
	Since   string      `yaml:"since"`
	Phase   int         `yaml:"phase"`
	Title   Text        `yaml:"title"`
	Objects Objects     `yaml:"objects"`
	Fields  FieldsSpec  `yaml:"fields"`
	Danger  GroupDanger `yaml:"danger"`
	Tiers   []string    `yaml:"tiers"`
}

// GroupDanger is the danger of an event group.
type GroupDanger struct {
	Base    string   `yaml:"base"`
	Combine []string `yaml:"combine"`
}

// Event is one event type.
type Event struct {
	Group    string              `yaml:"group"`
	Since    string              `yaml:"since"`
	Phase    int                 `yaml:"phase"`
	NewInV3  bool                `yaml:"new_in_v3"`
	Template bool                `yaml:"template"`
	Title    Text                `yaml:"title"`
	Note     Text                `yaml:"note"`
	Subject  []string            `yaml:"subject"`
	Rules    map[string][]string `yaml:"rules"`
	Data     EventData           `yaml:"data"`
}

// EventData is the data of an event: fields, plus $include of a fieldset or a $schema.
type EventData struct {
	Include string
	Schema  string
	Fields  Ordered[EventField]
}

// UnmarshalYAML splits the $-keys from the fields.
func (d *EventData) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: want a mapping", n.Line)
	}
	rest := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "$include":
			d.Include = v.Value
		case "$schema":
			d.Schema = v.Value
		default:
			if strings.HasPrefix(k.Value, "$") {
				return fmt.Errorf("line %d: unknown key %q", k.Line, k.Value)
			}
			rest.Content = append(rest.Content, k, v)
		}
	}
	return d.Fields.UnmarshalYAML(rest)
}

// EventField is one field of event data. Values are the enum's values.
type EventField struct {
	Type     string `yaml:"type"`
	Class    string `yaml:"class"`
	Optional bool   `yaml:"optional"`
	Values   []any  `yaml:"values"`
}

// ── points.yaml ──────────────────────────────────────────────────────────────

// PointsFile is points.yaml. InactiveReasons say why a contribution or a scope of a valid
// manifest is not active (§3.4, §12.2).
type PointsFile struct {
	Format          int            `yaml:"format"`
	Tiers           []string       `yaml:"tiers"`
	DangerLevels    []string       `yaml:"danger_levels"`
	InactiveReasons Ordered[Text]  `yaml:"inactive_reasons"`
	Points          Ordered[Point] `yaml:"points"`
}

// Point is one extension point.
type Point struct {
	Since            string              `yaml:"since"`
	Phase            Phase               `yaml:"phase"`
	Section          string              `yaml:"section"`
	Contributes      *string             `yaml:"contributes"`
	Internal         bool                `yaml:"internal"`
	Title            Text                `yaml:"title"`
	Contract         string              `yaml:"contract"`
	Scopes           []string            `yaml:"scopes"`
	OptionalScopes   []string            `yaml:"optional_scopes"`
	Requires         []string            `yaml:"requires"`
	RequiresPoint    string              `yaml:"requires_point"`
	Danger           PointDanger         `yaml:"danger"`
	Tiers            []string            `yaml:"tiers"`
	DevMode          bool                `yaml:"dev_mode"`
	Exclusive        bool                `yaml:"exclusive"`
	Budgets          []string            `yaml:"budgets"`
	Measures         []string            `yaml:"measures"`
	Lane             string              `yaml:"lane"`
	Capabilities     []string            `yaml:"capabilities"`
	DeadlineS        int                 `yaml:"deadline_s"`
	RouteTypes       []string            `yaml:"route_types"`
	Slots            []string            `yaml:"slots"`
	Items            []string            `yaml:"items"`
	Kinds            Ordered[IntentKind] `yaml:"kinds"`
	Hooks            Ordered[Hook]       `yaml:"hooks"`
	InvoiceFields    Ordered[ItemField]  `yaml:"invoice_fields"`
	ItemCommonFields Ordered[ItemField]  `yaml:"item_common_fields"`
	Bundle           *BundleRules        `yaml:"bundle"`
	Parts            Ordered[PointPart]  `yaml:"parts"`
}

// BundleRules are what PUT /api/v1/addon/ui/bundle takes (§8.6). Sizes are strings such as
// 16MiB: UnpackedMax bounds the files' contents, StreamMax the whole tar stream after gunzip.
// EntriesMax counts files and directories. Name is the RE2 pattern of each path, a
// directory's checked without one DirSuffix; SegmentsDenied and SegmentPrefixesDenied keep
// out segments it lets through. Types map a lower-case extension to the Content-Type the
// file is served with, and no other extension is taken.
type BundleRules struct {
	Formats               []string        `yaml:"formats"`
	BodyMax               string          `yaml:"body_max"`
	UnpackedMax           string          `yaml:"unpacked_max"`
	StreamMax             string          `yaml:"stream_max"`
	FilesMax              int             `yaml:"files_max"`
	EntriesMax            int             `yaml:"entries_max"`
	PathMax               int             `yaml:"path_max"`
	Name                  string          `yaml:"name"`
	DirSuffix             string          `yaml:"dir_suffix"`
	SegmentsDenied        []string        `yaml:"segments_denied"`
	SegmentPrefixesDenied []string        `yaml:"segment_prefixes_denied"`
	Entry                 string          `yaml:"entry"`
	Types                 Ordered[string] `yaml:"types"`
}

// Phase is when a point opens: one phase, or one per part.
type Phase struct {
	Single int
	Parts  map[string]int
}

// UnmarshalYAML takes an integer or a map of part or tier -> phase that names at least one.
func (p *Phase) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&p.Single)
	}
	if err := n.Decode(&p.Parts); err != nil {
		return err
	}
	if len(p.Parts) == 0 {
		return fmt.Errorf("line %d: a phase map names no part or tier", n.Line)
	}
	return nil
}

// Values are all phases the point uses, earliest first.
func (p Phase) Values() []int {
	if p.Parts == nil {
		return []int{p.Single}
	}
	out := make([]int, 0, len(p.Parts))
	for _, v := range p.Parts {
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}

// Of is the phase of key, a part or a tier of a point that opens by part or by tier; a point of
// one phase opens whole in it, whatever the key. ok is false for a key its phases do not name.
func (p Phase) Of(key string) (phase int, ok bool) {
	if p.Parts == nil {
		return p.Single, true
	}
	phase, ok = p.Parts[key]
	return phase, ok
}

// Contribution is the point, and the part when it has one, that a path of contributes declares.
type Contribution struct {
	Point, Part string
}

func (c Contribution) String() string {
	if c.Part == "" {
		return c.Point
	}
	return c.Point + " part " + c.Part
}

// Contributions map each path of contributes to the point or part that declares it (§3.4).
// The panel finds a contribution's phase, tiers and danger by its path, so a path claimed
// twice is an error.
func (f PointsFile) Contributions() (map[string]Contribution, error) {
	out := map[string]Contribution{}
	claim := func(path *string, c Contribution) error {
		if path == nil {
			return nil
		}
		if prev, dup := out[*path]; dup {
			return fmt.Errorf("contributes %s is %s's and %s's", *path, prev, c)
		}
		out[*path] = c
		return nil
	}
	for _, name := range f.Points.Keys {
		p := f.Points.Items[name]
		if err := claim(p.Contributes, Contribution{Point: name}); err != nil {
			return nil, err
		}
		for _, part := range p.Parts.Keys {
			if err := claim(p.Parts.Items[part].Contributes, Contribution{Point: name, Part: part}); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// PointDanger is the danger of a point, "scopes" meaning the max of its scopes.
type PointDanger struct {
	Base   string            `yaml:"base"`
	ByTier map[string]string `yaml:"by_tier"`
}

// PointPart is a sub-point; unset fields come from the point. Contributes is the manifest
// path that declares the part, when the part has one of its own.
type PointPart struct {
	Contributes              *string      `yaml:"contributes"`
	Contract                 string       `yaml:"contract"`
	Danger                   *PointDanger `yaml:"danger"`
	DevMode                  bool         `yaml:"dev_mode"`
	Scopes                   []string     `yaml:"scopes"`
	Tiers                    []string     `yaml:"tiers"`
	Budgets                  []string     `yaml:"budgets"`
	RequiresPoint            string       `yaml:"requires_point"`
	HooksAllowed             []string     `yaml:"hooks_allowed"`
	Input                    string       `yaml:"input"`
	May                      []string     `yaml:"may"`
	RequiresNoOutputChannels bool         `yaml:"requires_no_output_channels"`
}

// IntentKind is one intent kind and what the addon gets back.
type IntentKind struct {
	Result string `yaml:"result"`
}

// Hook is one before.* hook.
type Hook struct {
	DeadlineMs        int      `yaml:"deadline_ms"`
	May               []string `yaml:"may"`
	FailClosedAllowed bool     `yaml:"fail_closed_allowed"`
	Batch             bool     `yaml:"batch"`
}

// ItemField is a field of a point's item, such as payment.invoice.
type ItemField struct {
	Type      string             `yaml:"type"`
	Class     string             `yaml:"class"`
	Required  bool               `yaml:"required"`
	Format    string             `yaml:"format"`
	Exception string             `yaml:"exception"`
	Note      string             `yaml:"note"`
	Fields    Ordered[ItemField] `yaml:"fields"`
}

// ── host_features.yaml, bridge.yaml ──────────────────────────────────────────

// HostFeaturesFile is host_features.yaml.
type HostFeaturesFile struct {
	Format   int                  `yaml:"format"`
	Features Ordered[HostFeature] `yaml:"features"`
}

// HostFeature is a capability of the addon host.
type HostFeature struct {
	Since     string   `yaml:"since"`
	Phase     int      `yaml:"phase"`
	Title     Text     `yaml:"title"`
	Summary   Text     `yaml:"summary"`
	Spec      []string `yaml:"spec"`
	NeededFor []string `yaml:"needed_for"`
	Requires  []string `yaml:"requires"`
}

// BridgeFile is bridge.yaml: the UI bridge and the Telegram WebApp methods in a Mini App.
type BridgeFile struct {
	Format         int            `yaml:"format"`
	Bridge         Bridge         `yaml:"bridge"`
	TelegramWebApp TelegramWebApp `yaml:"telegram_webapp"`
}

// Bridge is the UI bridge v3.
type Bridge struct {
	Version   int                    `yaml:"version"`
	Transport string                 `yaml:"transport"`
	Port      BridgePort             `yaml:"port"`
	Shells    Ordered[BridgeShell]   `yaml:"shells"`
	Messages  Ordered[BridgeMessage] `yaml:"messages"`
	Never     []BridgeNever          `yaml:"never"`
	NotListed string                 `yaml:"not_listed"`
}

// BridgePort is how the page gets its message port.
type BridgePort struct {
	Handed        string `yaml:"handed"`
	After         string `yaml:"after"`
	OnForeignLoad string `yaml:"on_foreign_load"`
}

// BridgeShell is a page shell of the bridge.
type BridgeShell struct {
	Phase int    `yaml:"phase"`
	Point string `yaml:"point"`
}

// BridgeMessage is one bridge message.
type BridgeMessage struct {
	Direction      string              `yaml:"direction"`
	Phase          int                 `yaml:"phase"`
	Shells         []string            `yaml:"shells"`
	Fields         []string            `yaml:"fields"`
	Gesture        bool                `yaml:"gesture"`
	Rules          []string            `yaml:"rules"`
	Targets        []string            `yaml:"targets"`
	Types          []string            `yaml:"types"`
	Kinds          []string            `yaml:"kinds"`
	KindsFrom      string              `yaml:"kinds_from"`
	MethodsFrom    string              `yaml:"methods_from"`
	Hosts          []string            `yaml:"hosts"`
	DeliversAs     string              `yaml:"delivers_as"`
	ContextByPanel map[string][]string `yaml:"context_by_panel"`
	Note           string              `yaml:"note"`
}

// BridgeNever is what the bridge never offers.
type BridgeNever struct {
	What   string `yaml:"what"`
	Reason string `yaml:"reason"`
}

// TelegramWebApp is the closed list of Telegram WebApp methods in a Mini App.
type TelegramWebApp struct {
	Phase      int                  `yaml:"phase"`
	Allowed    Ordered[WebAppGroup] `yaml:"allowed"`
	UseInstead map[string]string    `yaml:"use_instead"`
	Never      []WebAppNever        `yaml:"never"`
	NotListed  string               `yaml:"not_listed"`
}

// WebAppGroup is a group of allowed WebApp methods, events and read-only fields.
type WebAppGroup struct {
	Methods []string `yaml:"methods"`
	Events  []string `yaml:"events"`
	Read    []string `yaml:"read"`
}

// WebAppNever is a WebApp method a Mini App never gets.
type WebAppNever struct {
	Method string `yaml:"method"`
	Reason string `yaml:"reason"`
}

// ── bot_methods.yaml ─────────────────────────────────────────────────────────

// BotMethodsFile is bot_methods.yaml: the Bot API methods of the bot holder.
type BotMethodsFile struct {
	Format        int                      `yaml:"format"`
	Since         string                   `yaml:"since"`
	Scope         string                   `yaml:"scope"`
	Endpoint      string                   `yaml:"endpoint"`
	ErrorFormat   BotErrorFormat           `yaml:"error_format"`
	Chats         Ordered[BotChatKind]     `yaml:"chats"`
	Checks        []BotCheck               `yaml:"checks"`
	Ledger        yaml.Node                `yaml:"ledger"`
	DeniedParams  Ordered[string]          `yaml:"denied_params"`
	Rules         Ordered[yaml.Node]       `yaml:"rules"`
	ParamGroups   Ordered[Ordered[string]] `yaml:"param_groups"`
	Methods       Ordered[BotMethod]       `yaml:"methods"`
	Never         Ordered[BotNever]        `yaml:"never"`
	GrantedDenied []string                 `yaml:"granted_denied"`
	Limits        BotLimits                `yaml:"limits"`
	Redaction     yaml.Node                `yaml:"redaction"`
	Updates       yaml.Node                `yaml:"updates"`
}

// BotErrorFormat is how the proxy answers a refusal: in the Bot API's own shape, so a
// Telegram framework raises it as a Telegram error instead of failing to parse it.
type BotErrorFormat struct {
	Ru      string    `yaml:"ru"`
	En      string    `yaml:"en"`
	Example yaml.Node `yaml:"example"`
}

// BotChatKind is a kind of chat a method may write to.
type BotChatKind struct {
	Ru        string   `yaml:"ru"`
	ChatTypes []string `yaml:"chat_types"`
	Scope     string   `yaml:"scope"`
	Since     string   `yaml:"since"`
	Error     string   `yaml:"error"`
}

// BotCheck is one step of the proxy's checks, in order.
type BotCheck struct {
	Step  string `yaml:"step"`
	Ru    string `yaml:"ru"`
	Error string `yaml:"error"`
}

// BotMethod is one allowed Bot API method. Params map a parameter to a rule name.
type BotMethod struct {
	Chats    []string        `yaml:"chats"`
	Call     string          `yaml:"call"`
	Message  bool            `yaml:"message"`
	Groups   []string        `yaml:"groups"`
	Params   Ordered[string] `yaml:"params"`
	Response string          `yaml:"response"`
	Ru       string          `yaml:"ru"`
}

// BotNever is a group of Bot API methods closed to the holder.
type BotNever struct {
	Methods []string `yaml:"methods"`
	Reason  string   `yaml:"reason"`
}

// BotLimits are the holder's limits.
type BotLimits struct {
	CallsPerInteraction int    `yaml:"calls_per_interaction"`
	InstallationRPS     int    `yaml:"installation_rps"`
	MessagesPerDay      string `yaml:"messages_per_day"`
	Outbox              string `yaml:"outbox"`
	TextMax             int    `yaml:"text_max"`
	CaptionMax          int    `yaml:"caption_max"`
	CopyTextMax         int    `yaml:"copy_text_max"`
}

// ── official/telegram.yaml ───────────────────────────────────────────────────

// OfficialAddonFile is the ceiling of an official addon.
type OfficialAddonFile struct {
	Format      int             `yaml:"format"`
	Since       string          `yaml:"since"`
	Addon       OfficialAddon   `yaml:"addon"`
	Ceiling     []CeilingEntry  `yaml:"ceiling"`
	Excluded    Ordered[string] `yaml:"excluded"`
	Storage     []string        `yaml:"storage"`
	V2          OfficialV2      `yaml:"v2"`
	AutoInstall AutoInstall     `yaml:"auto_install"`
	CI          []OfficialCheck `yaml:"ci"`
}

// OfficialAddon names the addon.
type OfficialAddon struct {
	Ref    string   `yaml:"ref"`
	IID    string   `yaml:"iid"`
	Tier   string   `yaml:"tier"`
	Major  int      `yaml:"major"`
	Image  string   `yaml:"image"`
	Build  string   `yaml:"build"`
	Points []string `yaml:"points"`
}

// CeilingEntry is a permission the addon may hold at most.
type CeilingEntry struct {
	Scope    string   `yaml:"scope"`
	Objects  []string `yaml:"objects"`
	Fields   []string `yaml:"fields"`
	Required bool     `yaml:"required"`
	Ru       string   `yaml:"ru"`
}

// OfficialV2 is the v2 grant and its mapping to v3.
type OfficialV2 struct {
	Grant []string            `yaml:"grant"`
	Map   Ordered[[]V2Target] `yaml:"map"`
}

// V2Target is a v3 permission a v2 permission maps to: a bare scope or a narrowed one.
type V2Target struct {
	Scope   string   `yaml:"scope"`
	Objects []string `yaml:"objects"`
	Fields  []string `yaml:"fields"`
}

// UnmarshalYAML takes a scope name or a {scope, objects, fields} mapping.
func (t *V2Target) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		t.Scope = n.Value
		return nil
	}
	type plain V2Target
	var p plain
	if err := decodeStrict(n, &p); err != nil {
		return err
	}
	*t = V2Target(p)
	return nil
}

// AutoInstall says when the panel installs the addon by itself.
type AutoInstall struct {
	From            string   `yaml:"from"`
	When            []string `yaml:"when"`
	OfficialInstall string   `yaml:"official_install"`
	Grant           string   `yaml:"grant"`
	Audit           bool     `yaml:"audit"`
	RetryAfter      string   `yaml:"retry_after"`
}

// OfficialCheck is a CI check of the marketplace.
type OfficialCheck struct {
	ID string `yaml:"id"`
	Ru string `yaml:"ru"`
}

// ── loading ──────────────────────────────────────────────────────────────────

// Load parses the embedded contract.
func Load() (*Contract, error) {
	return LoadFS(files)
}

// Files are the files of the contract by their slash paths in spec/addons, as the checkout
// holds them: every YAML file, manifest.schema.json and trust/*.schema.json. The spec asset
// for the marketplace packs them (WriteAsset), and history/3.N is a copy of them.
func Files() fs.FS {
	return files
}

// LoadFS parses a contract laid out like spec/addons; tests pass a modified copy.
func LoadFS(fsys fs.FS) (*Contract, error) {
	c := &Contract{}
	for name, out := range map[string]any{
		"scopes.yaml":            &c.Scopes,
		"fields.yaml":            &c.Fields,
		"events.yaml":            &c.Events,
		"points.yaml":            &c.Points,
		"never.yaml":             &c.Never,
		"budgets.yaml":           &c.Budgets,
		"errors.yaml":            &c.Errors,
		"host_features.yaml":     &c.HostFeatures,
		"features.yaml":          &c.Features,
		"inbox.yaml":             &c.Inbox,
		"trust.yaml":             &c.Trust,
		"host.yaml":              &c.Host,
		"egress.yaml":            &c.Egress,
		"bridge.yaml":            &c.Bridge,
		"bot_methods.yaml":       &c.BotMethods,
		"official/telegram.yaml": &c.Telegram,
		"addon_api.yaml":         &c.AddonAPI,
	} {
		if err := loadFile(fsys, name, out); err != nil {
			return nil, err
		}
	}
	var err error
	if c.Operations, err = loadOperations(fsys); err != nil {
		return nil, err
	}
	if c.ManifestSchema, err = loadSchema(fsys, manifestSchemaFile); err != nil {
		return nil, err
	}
	c.TrustSchemas, err = loadTrustSchemas(fsys)
	return c, err
}

func loadOperations(fsys fs.FS) ([]OperationsFile, error) {
	names, err := fs.Glob(fsys, "operations/*.yaml")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	out := make([]OperationsFile, 0, len(names))
	for _, name := range names {
		var f OperationsFile
		if err := loadFile(fsys, name, &f); err != nil {
			return nil, err
		}
		f.Name = path.Base(name)
		out = append(out, f)
	}
	return out, nil
}

// loadTrustSchemas reads trust/*.schema.json by path.
func loadTrustSchemas(fsys fs.FS) (map[string]json.RawMessage, error) {
	names, err := fs.Glob(fsys, "trust/*.schema.json")
	if err != nil {
		return nil, err
	}
	out := make(map[string]json.RawMessage, len(names))
	for _, name := range names {
		if out[name], err = loadSchema(fsys, name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// loadSchema reads a JSON Schema, kept raw, once it parses as a JSON object.
func loadSchema(fsys fs.FS, name string) (json.RawMessage, error) {
	schema, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}
	var probe map[string]any
	if err := json.Unmarshal(schema, &probe); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return schema, nil
}

func loadFile(fsys fs.FS, name string, out any) error {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return err
	}
	if err := decodeBytes(b, out); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// AllOperations are the operations of every file, in file and then file order.
func (c *Contract) AllOperations() []Operation {
	var out []Operation
	for _, f := range c.Operations {
		out = append(out, f.Operations...)
	}
	return out
}
