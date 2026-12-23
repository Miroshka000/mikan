package manifest

import (
	"encoding/json"
	"fmt"
)

// Contributes is what the addon adds to the panel (§3.4). A nil field is a key the manifest
// leaves out.
type Contributes struct {
	Events    *Events    `json:"events,omitempty"`
	Bot       *Bot       `json:"bot,omitempty"`
	UI        *UI        `json:"ui,omitempty"`
	Routes    []Route    `json:"routes,omitempty"`
	Jobs      []Job      `json:"jobs,omitempty"`
	Notify    *Notify    `json:"notify,omitempty"`
	Transform *Transform `json:"transform,omitempty"`
	Identity  *Identity  `json:"identity,omitempty"`
	Hooks     []Hook     `json:"hooks,omitempty"`
	Node      *Node      `json:"node,omitempty"`
	Payment   *Payment   `json:"payment,omitempty"`

	// Paths are the contributions the manifest makes, sorted, each by the path that points.yaml
	// gives a point: bot.commands, routes. One switched off, false or an empty list, is not here.
	Paths []string `json:"-"`
	// Unsupported are the keys this package does not know, sorted, each marked optional by the
	// manifest: the panel installs the addon without them and says so (inactive{unsupported}).
	Unsupported []string `json:"-"`
}

// Events are the events the addon gets and those it publishes (§7).
type Events struct {
	Optional  bool      `json:"optional,omitempty"`
	Subscribe []string  `json:"subscribe,omitempty"`
	Publish   []Publish `json:"publish,omitempty"`
}

// Publish is an event of the addon, known to others as x.<ns>.<name>.<Type>.
type Publish struct {
	Type   string      `json:"type"`
	Schema EventSchema `json:"schema"`
}

// EventSchema is the body of an event of the addon.
type EventSchema struct {
	Type       string                 `json:"type"`
	Properties map[string]*EventField `json:"properties"`
	Required   []string               `json:"required,omitempty"`
}

// EventField is a field of an event, with the class that says who may read it (§7.4).
type EventField struct {
	Type        string                 `json:"type"`
	Description Text                   `json:"description,omitempty"`
	Enum        []any                  `json:"enum,omitempty"` // strings and json.Number
	Class       string                 `json:"x-mikan-class"`
	Items       *EventField            `json:"items,omitempty"`
	Properties  map[string]*EventField `json:"properties,omitempty"`
	Required    []string               `json:"required,omitempty"`
}

// Bot are the points of the service's Telegram bot (§8.1–§8.7).
type Bot struct {
	Optional  bool       `json:"optional,omitempty"`
	Commands  []Command  `json:"commands,omitempty"`
	Menu      []MenuItem `json:"menu,omitempty"`
	Deeplinks []Deeplink `json:"deeplinks,omitempty"`
	Callbacks bool       `json:"callbacks,omitempty"`
	Input     *Input     `json:"input,omitempty"`
	Links     []string   `json:"links,omitempty"` // hosts
	Holder    bool       `json:"holder,omitempty"`
	MiniApp   *MiniApp   `json:"miniapp,omitempty"`
}

// Command is a command of the bot, without its slash.
type Command struct {
	Command     string `json:"command"`
	Description Text   `json:"description"`
	PassThrough bool   `json:"pass_through,omitempty"`
}

// MenuItem is a button the panel puts into the bot's menu.
type MenuItem struct {
	ID   string `json:"id"`
	Text Text   `json:"text"`
}

// Deeplink is a prefix of /start links that lead to the addon.
type Deeplink struct {
	Prefix string `json:"prefix"`
}

// Input is free text the bot passes to the addon by a lease.
type Input struct {
	Dialog bool `json:"dialog,omitempty"`
}

// MiniApp are pages of the addon inside Telegram.
type MiniApp struct {
	Pages []MiniAppPage `json:"pages"`
}

// MiniAppPage is a page of a MiniApp.
type MiniAppPage struct {
	ID    string `json:"id"`
	Title Text   `json:"title,omitempty"`
}

// UI are the addon's pages in the admin (§8.6). Bundle is the sha256 of the archive with them.
type UI struct {
	Optional bool   `json:"optional,omitempty"`
	Bundle   string `json:"bundle"`
	Pages    []Page `json:"pages,omitempty"`
	Slots    []Slot `json:"slots,omitempty"`
}

// Page is a page of the admin; Nav puts it into the menu.
type Page struct {
	ID    string `json:"id"`
	Title Text   `json:"title"`
	Nav   bool   `json:"nav,omitempty"`
}

// Slot shows a page of UI.Pages at a point of the admin.
type Slot struct {
	Point string `json:"point"`
	Page  string `json:"page"`
}

// Route is a public route of the addon on the panel's domain for addons (§8.7).
type Route struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Path     string   `json:"path"`
	Auth     string   `json:"auth,omitempty"`
	Headers  []string `json:"headers,omitempty"`
	CORS     []string `json:"cors,omitempty"`
	Optional bool     `json:"optional,omitempty"`
}

// Job is a task the panel starts by Cron or Every, exactly one of which is set (§8.8).
type Job struct {
	ID        string `json:"id"`
	Cron      string `json:"cron,omitempty"`
	Every     string `json:"every,omitempty"`
	DeadlineS int    `json:"deadline_s,omitempty"`
	Optional  bool   `json:"optional,omitempty"`
}

// Notify are channels of notices to subscribers (§8.8).
type Notify struct {
	Optional bool      `json:"optional,omitempty"`
	Channels []Channel `json:"channels"`
}

// Channel is a channel of notices and where a recipient's address in it comes from.
type Channel struct {
	ID      string  `json:"id"`
	Title   Text    `json:"title"`
	Address Address `json:"address"`
}

// addressEmail is the address of a channel that writes to the account's e-mail.
const addressEmail = "email"

// Address is the account's e-mail, an external identity of it or a field of it: exactly one is
// set.
type Address struct {
	Email    bool
	Identity string
	Field    string
}

// addressRef is an Address other than the e-mail as the manifest writes it.
type addressRef struct {
	Identity string `json:"identity,omitempty"`
	Field    string `json:"field,omitempty"`
}

func (a Address) MarshalJSON() ([]byte, error) {
	if a.Email {
		return json.Marshal(addressEmail)
	}
	return json.Marshal(addressRef{Identity: a.Identity, Field: a.Field})
}

func (a *Address) UnmarshalJSON(b []byte) error {
	*a = Address{}
	if isJSONString(b) {
		var name string
		if err := json.Unmarshal(b, &name); err != nil || name != addressEmail {
			return fmt.Errorf("manifest: an address is %q, or the identity or the field it is in", addressEmail)
		}
		a.Email = true
		return nil
	}
	var ref addressRef
	err := json.Unmarshal(b, &ref)
	a.Identity, a.Field = ref.Identity, ref.Field
	return err
}

// Transform changes what a subscription gives out (§8.10).
type Transform struct {
	Optional bool     `json:"optional,omitempty"`
	Policy   bool     `json:"policy,omitempty"`
	Servers  bool     `json:"servers,omitempty"`
	Formats  []Format `json:"formats,omitempty"`
}

// Format is a format of the subscription a WASM module renders.
type Format struct {
	ID     string `json:"id"`
	Module string `json:"module"`
}

// Identity is a namespace of external identities such as discord (§8.13).
type Identity struct {
	Optional bool   `json:"optional,omitempty"`
	NS       string `json:"ns"`
	Title    Text   `json:"title,omitempty"`
}

// Hook is a before.* point the panel asks the addon at (§7.6).
type Hook struct {
	Point    string `json:"point"`
	Optional bool   `json:"optional,omitempty"`
}

// Node are the points on the nodes (§8.11, §8.12).
type Node struct {
	Optional bool          `json:"optional,omitempty"`
	Protocol *NodeProtocol `json:"protocol,omitempty"`
	Data     bool          `json:"data,omitempty"`
}

// NodeProtocol is a protocol an addon runs on the nodes, its images by architecture.
type NodeProtocol struct {
	ID     string               `json:"id"`
	Images map[string]NodeImage `json:"images"`
}

// NodeImage is the image of a NodeProtocol for one architecture.
type NodeImage struct {
	Image  string `json:"image"`
	Digest string `json:"digest"`
}

// Payment is the internal point of the payment adapters (§8.14).
type Payment struct {
	Currencies    []string `json:"currencies"`
	Capabilities  []string `json:"capabilities,omitempty"`
	APIHosts      []string `json:"api_hosts"`
	CheckoutHosts []string `json:"checkout_hosts"`
	// Help says where the admin finds the keys and enters the address of notifications.
	Help Text `json:"help,omitempty"`
}
