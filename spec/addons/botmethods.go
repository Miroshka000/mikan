package addonspec

import (
	"fmt"
	"time"

	"go.yaml.in/yaml/v3"
)

// BotMethodsFile is bot_methods.yaml: the Bot API methods of the bot holder.
type BotMethodsFile struct {
	Format        int                      `yaml:"format"`
	Since         string                   `yaml:"since"`
	Scope         string                   `yaml:"scope"`
	Endpoint      string                   `yaml:"endpoint"`
	ErrorFormat   BotErrorFormat           `yaml:"error_format"`
	Chats         Ordered[BotChatKind]     `yaml:"chats"`
	Checks        []BotCheck               `yaml:"checks"`
	Ledger        BotLedger                `yaml:"ledger"`
	DeniedParams  Ordered[string]          `yaml:"denied_params"`
	Placeholders  BotPlaceholders          `yaml:"placeholders"`
	Links         BotLinks                 `yaml:"links"`
	Files         BotFiles                 `yaml:"files"`
	Rules         Ordered[BotRule]         `yaml:"rules"`
	ParamGroups   Ordered[Ordered[string]] `yaml:"param_groups"`
	Methods       Ordered[BotMethod]       `yaml:"methods"`
	Never         Ordered[BotNever]        `yaml:"never"`
	GrantedDenied []string                 `yaml:"granted_denied"`
	Limits        BotLimits                `yaml:"limits"`
	Redaction     BotRedaction             `yaml:"redaction"`
	Updates       BotUpdates               `yaml:"updates"`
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

// BotLedger is what the panel remembers of the holder's messages and for how long.
type BotLedger struct {
	Own                BotLedgerOwn      `yaml:"own"`
	Incoming           BotLedgerIncoming `yaml:"incoming"`
	Forgotten          string            `yaml:"forgotten"`
	GrantedAfterRevoke string            `yaml:"granted_after_revoke"`
	MigrateToChatID    string            `yaml:"migrate_to_chat_id"`
}

// BotLedgerOwn are the installation's own messages: the last ones of each chat, and the others
// for Keep.
type BotLedgerOwn struct {
	Ru           string        `yaml:"ru"`
	ContactsLast int           `yaml:"contacts_last"`
	GrantedLast  int           `yaml:"granted_last"`
	Keep         time.Duration `yaml:"keep"`
}

// BotLedgerIncoming are the messages of private chats the holder got.
type BotLedgerIncoming struct {
	Ru   string        `yaml:"ru"`
	Keep time.Duration `yaml:"keep"`
}

// BotPlaceholders are the {{mikan:…}} placeholders, and where one may stand in a text.
type BotPlaceholders struct {
	Boundary string                  `yaml:"boundary"`
	Unknown  string                  `yaml:"unknown"`
	Items    Ordered[BotPlaceholder] `yaml:"items"`
}

// BotPlaceholder is one placeholder: Arg is what must follow its name, User lets it name a
// subscription, Anchor is the RE2 pattern of a page's anchor, Phase brings one that is not there
// from the first.
type BotPlaceholder struct {
	Arg    string `yaml:"arg"`
	User   bool   `yaml:"user"`
	Anchor string `yaml:"anchor"`
	Phase  int    `yaml:"phase"`
	Ru     string `yaml:"ru"`
}

// Form is how an author writes the placeholder called name.
func (p BotPlaceholder) Form(name string) string {
	form := "{{mikan:" + name
	if p.Arg != "" {
		form += ":<" + p.Arg + ">"
	}
	if p.User {
		form += "[:<user>]"
	}
	if p.Anchor != "" {
		form += "[#<якорь>]"
	}
	return form + "}}"
}

// BotLinks are the rules of links in the text of a message.
type BotLinks struct {
	Scheme       string   `yaml:"scheme"`
	Defused      string   `yaml:"defused"`
	DefusedKinds []string `yaml:"defused_kinds"`
	PanelDomains string   `yaml:"panel_domains"`
}

// BotFiles are the files the holder sends and downloads.
type BotFiles struct {
	Upload   BotUpload   `yaml:"upload"`
	Download BotDownload `yaml:"download"`
}

// BotUpload is a file as a part of multipart/form-data.
type BotUpload struct {
	MaxBytes      int64  `yaml:"max_bytes"`
	PhotoMaxBytes int64  `yaml:"photo_max_bytes"`
	AttachPrefix  string `yaml:"attach_prefix"`
	Ru            string `yaml:"ru"`
}

// BotDownload is where the holder takes a file by the path getFile gave it.
type BotDownload struct {
	Endpoint string        `yaml:"endpoint"`
	MaxBytes int64         `yaml:"max_bytes"`
	PathTTL  time.Duration `yaml:"path_ttl"`
	Ru       string        `yaml:"ru"`
}

// Kinds of BotRule: how the proxy checks a value.
const (
	BotKindFlag          = "flag"           // a boolean, passed as it is
	BotKindPlain         = "plain"          // a number or a string without links, within max_bytes, passed as it is
	BotKindSaid          = "said"           // a text the subscriber sends as his own, without a link the policy does not let in
	BotKindInteger       = "integer"        // within min and max
	BotKindString        = "string"         // within max, max_bytes, enum, pattern and deny_prefix
	BotKindText          = "text"           // a text with links and placeholders
	BotKindEntities      = "entities"       // the entities of a text
	BotKindObject        = "object"         // fields, and no other
	BotKindVariant       = "variant"        // an object whose field type chooses one of types
	BotKindMarkup        = "markup"         // an object that holds the name of one of types
	BotKindArray         = "array"          // items
	BotKindRows          = "rows"           // an array of arrays of items, up to max of them in all
	BotKindChat          = "chat"           // the chat the call is for
	BotKindThread        = "thread"         // the topic of a granted forum
	BotKindMessage       = "message"        // a message of the ledger
	BotKindLink          = "link"           // an address by the policy of links
	BotKindBotLink       = "bot_link"       // an address of the service bot alone
	BotKindPlaceholder   = "placeholder"    // a placeholder and nothing else
	BotKindMedia         = "media"          // a file in one of the ways of accepts
	BotKindFileID        = "file_id"        // a file of this bot, but for the panel's own
	BotKindRecipient     = "recipient"      // the account the message goes to
	BotKindCallbackQuery = "callback_query" // a press the panel gave the holder
)

// BotRule is how the proxy checks a parameter or a field of one: a rule of its own, or the Name
// of one in rules.
type BotRule struct {
	Name string `yaml:"-"`

	Kind              string            `yaml:"kind"`
	Type              string            `yaml:"type"`
	Ru                string            `yaml:"ru"`
	Min               int               `yaml:"min"`
	Max               int               `yaml:"max"`
	MaxBytes          int               `yaml:"max_bytes"`
	Enum              []string          `yaml:"enum"`
	Pattern           string            `yaml:"pattern"`
	DenyPrefix        string            `yaml:"deny_prefix"`
	Links             bool              `yaml:"links"`
	Placeholders      []string          `yaml:"placeholders"`
	PlaceholdersWhole []string          `yaml:"placeholders_whole"`
	Accepts           []string          `yaml:"accepts"`
	Ledger            Ordered[[]string] `yaml:"ledger"`
	Items             string            `yaml:"items"`
	Fields            Ordered[BotRule]  `yaml:"fields"`
	Denied            Ordered[string]   `yaml:"denied"`
	Types             Ordered[BotType]  `yaml:"types"`
	Granted           []string          `yaml:"granted"`
}

// BotType is one form of an object that has several.
type BotType struct {
	Fields Ordered[BotRule] `yaml:"fields"`
}

// UnmarshalYAML takes the name of a rule or a rule written in place.
func (r *BotRule) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		if n.Value == "" {
			return fmt.Errorf("line %d: an empty rule", n.Line)
		}
		r.Name = n.Value
		return nil
	}
	if err := checkBotRuleAttributes(n); err != nil {
		return err
	}
	type plain BotRule
	var p plain
	if err := decodeStrict(n, &p); err != nil {
		return err
	}
	*r = BotRule(p)
	return nil
}

// checkBotRuleAttributes refuses an attribute written without a value. Once decoded it is the same
// as one that is not there, and a granted that is not there leaves everything open.
func checkBotRuleAttributes(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		name, value := n.Content[i], n.Content[i+1]
		empty := len(value.Content) == 0
		if value.Kind == yaml.ScalarNode {
			empty = value.Value == "" || value.Tag == "!!null"
		}
		if empty && value.Kind != yaml.AliasNode {
			return fmt.Errorf("line %d: %s has no value", name.Line, name.Value)
		}
	}
	return nil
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

// ParamsOf are the parameters of m with those of its groups, each by the name of its rule. A
// group that is not there and a parameter given twice are errors.
func (f BotMethodsFile) ParamsOf(m BotMethod) (map[string]string, error) {
	out := map[string]string{}
	add := func(params Ordered[string]) error {
		for _, name := range params.Keys {
			if _, twice := out[name]; twice {
				return fmt.Errorf("the parameter %s is given twice", name)
			}
			out[name] = params.Items[name]
		}
		return nil
	}
	for _, name := range m.Groups {
		group, ok := f.ParamGroups.Get(name)
		if !ok {
			return nil, fmt.Errorf("no param group %q", name)
		}
		if err := add(group); err != nil {
			return nil, err
		}
	}
	if err := add(m.Params); err != nil {
		return nil, err
	}
	return out, nil
}

// BotNever is a group of Bot API methods closed to the holder.
type BotNever struct {
	Methods []string `yaml:"methods"`
	Reason  string   `yaml:"reason"`
}

// BotLimits are the holder's limits.
type BotLimits struct {
	CallsPerInteraction int    `yaml:"calls_per_interaction"`
	OverInteraction     string `yaml:"over_interaction"`
	InstallationRPS     int    `yaml:"installation_rps"`
	MessagesPerDay      string `yaml:"messages_per_day"`
	Outbox              string `yaml:"outbox"`
	TextMax             int    `yaml:"text_max"`
	CaptionMax          int    `yaml:"caption_max"`
	CopyTextMax         int    `yaml:"copy_text_max"`
}

// BotRedaction is what the panel takes out of Telegram's answers and updates before the holder
// gets them.
type BotRedaction struct {
	Echo         BotEcho         `yaml:"echo"`
	PanelMedia   BotPanelMedia   `yaml:"panel_media"`
	ReplyContext BotReplyContext `yaml:"reply_context"`
}

// BotEcho are the values replaced by their placeholders, and where they are known to come.
type BotEcho struct {
	Ru     string   `yaml:"ru"`
	Values []string `yaml:"values"`
	Paths  []string `yaml:"paths"`
}

// BotPanelMedia are the marks taken off a picture the panel drew.
type BotPanelMedia struct {
	Ru     string   `yaml:"ru"`
	Strip  []string `yaml:"strip"`
	Marker string   `yaml:"marker"`
}

// BotReplyContext are the fields that quote another message and stay only for one of the ledger.
type BotReplyContext struct {
	Ru           string   `yaml:"ru"`
	Fields       []string `yaml:"fields"`
	KeepIfLedger []string `yaml:"keep_if_ledger"`
}

// BotUpdates are the updates of getUpdates.
type BotUpdates struct {
	ChatTypes          []string      `yaml:"chat_types"`
	InterceptedByPanel []string      `yaml:"intercepted_by_panel"`
	MikanField         BotMikanField `yaml:"mikan_field"`
}

// BotMikanField is the field mikan the panel adds to an update. LinkResults are what mikan.link
// says came of a link code or an address of a subscription.
type BotMikanField struct {
	Ru          string          `yaml:"ru"`
	Fields      Ordered[string] `yaml:"fields"`
	LinkResults Ordered[string] `yaml:"link_results"`
}
