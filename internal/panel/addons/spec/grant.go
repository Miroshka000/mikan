package spec

// Permission is one permission of a grant (§4.1) with what the admin chose at consent.
type Permission struct {
	Scope string
	// Objects is the selector; empty means the scope's default.
	Objects Selector
	// Fields are the classes asked above the scope's base.
	Fields []FieldClass
	// Segment is the predicate of objects segment, which the admin sets at consent (§4.1).
	Segment Segment
	// Refs are the addons whose events events.x:read reads (§7.4).
	Refs []string
	// Limits are numeric budgets. In what a manifest asks an unset one is the default
	// (WithDefaults); in a grant an unset one allows nothing (§4.6).
	Limits map[string]int64
	// Lists are allowlist budgets such as tariffs.
	Lists map[string][]int64
	// Ranges are range budgets such as price_per_30d_bounds, one range a currency.
	Ranges map[string][]PriceRange
}

// PriceRange bounds a price in minor units of one currency.
type PriceRange struct {
	Currency string
	Min, Max int64
}

// Grant is what an installation asks by its manifest or holds by consent: its permissions,
// everything else of the manifest that can carry data out of the panel, and the runtime and
// publisher a version's consent covers (§4.8).
type Grant struct {
	// Namespace is the publisher's namespace, the <ns> of its own annotations x.<ns>.*.
	Namespace   string
	Permissions []Permission
	// ContactsWindowDays is contacts.window_days with the manifest's default: how far back a
	// contact opens an account to the selector contacts (§4.1).
	ContactsWindowDays int
	Egress             []EgressRule
	Secrets            []Secret
	// SettingsExtensions are the extensions the settings fields use, such as x-mikan-egress.
	SettingsExtensions []string
	// SettingsPorts are the ports x-mikan-egress opens a host the admin enters on, by the field it is
	// entered in, and SettingsLinks the fields with x-mikan-links. A field is its JSON pointer below
	// the properties of the form: crm, mail/properties/imap inside an object, boxes/items/properties/imap
	// in the objects of an array.
	SettingsPorts map[string][]int
	SettingsLinks []string
	// Contributes are the contributions that work, by path of contributes (bot.commands,
	// ui.pages, events.subscribe and so on); one the panel does not run is in Inactive instead.
	Contributes []string
	// LinkHosts are the hosts of contributes.bot.links (§8.3).
	LinkHosts []string
	Payment   PaymentAdapter
	Runtime   Runtime
	// PublisherFP is the fingerprint of the publisher's key, "" for an unsigned local (§3.2).
	PublisherFP string
	// PublicChats: among the chats the admin granted for bot:chats is one with a public name, which
	// anybody reads (§8.9). No manifest asks it. The hash of a window leaves out a false one.
	PublicChats bool `json:",omitempty"`
	// Inactive are the contributions and scopes of the manifest the installation holds
	// without them working (§3.4): they count in no level until a consent opens them.
	Inactive []Inactive
}

// The settings extensions that add a host the admin enters (§3.3): to egress, and to the hosts
// of links in the bot's messages.
const (
	ExtensionEgress = "x-mikan-egress"
	ExtensionLinks  = "x-mikan-links"
)

// EgressRule is a host of the manifest's egress with its ports, the manifest's default of 443
// filled in by whoever reads the manifest (§3.2, §10.4).
type EgressRule struct {
	Host  string
	Ports []int
}

// How a secret reaches the addon (§9.3): by reference, the default, or by value.
const (
	DeliveryRef   = "ref"
	DeliveryValue = "value"
)

// Secret is a secret of the manifest as consent covers it (§9.3).
type Secret struct {
	Name string
	// Hosts are the hosts the panel sends it to, HostSettings the settings fields with
	// x-mikan-egress whose host the admin approves with the field.
	Hosts, HostSettings []string
	// Inject is where the panel puts it in a request, in a form that compares as a string:
	// a change is a widening (§9.3).
	Inject string
	// Delivery is DeliveryRef or DeliveryValue; empty is DeliveryRef.
	Delivery string
}

// delivery is how the secret reaches the addon, its default filled in.
func (s Secret) delivery() string {
	if s.Delivery == "" {
		return DeliveryRef
	}
	return s.Delivery
}

// hasHosts says whether the panel sends the secret anywhere: without a host it only verifies
// signatures (§9.3).
func (s Secret) hasHosts() bool {
	return len(s.Hosts) > 0 || len(s.HostSettings) > 0
}

// PaymentAdapter is what of contributes.payment a consent covers (§8.14): API are the adapter's
// only egress, Checkout the hosts a pay_url may lead a buyer to, and Capabilities what the
// panel gives it: telegram_buyer the buyer's Telegram ID, receipt_email the buyer's e-mail
// (points.yaml invoice_fields), refund the refunds.
type PaymentAdapter struct {
	API, Checkout, Capabilities []string
}

// Runtime is what of the manifest's runtime a consent covers (§3.2). The digest is the build's
// and changes with every version, so it is not here: the grant is bound to it apart.
type Runtime struct {
	Type, Image string
	MemMB       int
	CPUs        float64
}

// Inactive is a contribution (Point, its path of contributes such as bot.commands) or a scope
// of the manifest the installation holds without it working, and why: InactivePhase or
// InactiveUnsupported (§3.4, §12.2).
type Inactive struct {
	Point, Scope string
	Reason       string
}
