package addonspec

// BridgeFile is bridge.yaml: the UI bridge and the Telegram WebApp methods in a Mini App.
type BridgeFile struct {
	Format         int            `yaml:"format"`
	Bridge         Bridge         `yaml:"bridge"`
	TelegramWebApp TelegramWebApp `yaml:"telegram_webapp"`
}

// Bridge is the UI bridge v3. Envelope is what every message carries, Error the error of an
// answer and Errors the refusals the bridge makes itself.
type Bridge struct {
	Version   int                    `yaml:"version"`
	Transport string                 `yaml:"transport"`
	Port      BridgePort             `yaml:"port"`
	Shells    Ordered[BridgeShell]   `yaml:"shells"`
	NotListed string                 `yaml:"not_listed"`
	Envelope  Ordered[BridgeField]   `yaml:"envelope"`
	Error     Ordered[BridgeField]   `yaml:"error"`
	Errors    Ordered[BridgeRefusal] `yaml:"errors"`
	Limits    BridgeLimits           `yaml:"limits"`
	Theme     BridgeTheme            `yaml:"theme"`
	Messages  Ordered[BridgeMessage] `yaml:"messages"`
	Never     []BridgeNever          `yaml:"never"`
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

// Directions of a message.
const (
	BridgeToFrame = "to_frame"
	BridgeToPanel = "to_panel"
)

// Types of a field. The panel reads the fields of a message of the first six and of an id; a
// theme, an object and a list come only in what it sends.
const (
	BridgeString  = "string"
	BridgeInteger = "integer"
	BridgeBoolean = "boolean"
	BridgeEnum    = "enum"
	BridgeJSON    = "json"
	BridgeBytes   = "bytes"
	BridgeID      = "id"
	BridgeColours = "theme"
	BridgeObject  = "object"
	BridgeList    = "list"
)

// BridgeField is a field of a message. Min and Max bound an integer's value and the length of
// anything else; Pattern is of a string. An enum has Values, or ValuesFrom names the map of its
// message whose keys they are (BridgeMessage.ValuesOf).
type BridgeField struct {
	Type       string   `yaml:"type"`
	Required   bool     `yaml:"required"`
	Min        *int     `yaml:"min"`
	Max        *int     `yaml:"max"`
	Pattern    string   `yaml:"pattern"`
	Values     []string `yaml:"values"`
	ValuesFrom string   `yaml:"values_from"`
	Default    any      `yaml:"default"`
	Note       Text     `yaml:"note"`
}

// BridgeMessage is one bridge message. Answer is what the panel's answer carries beside ok, nil
// for a message it does not answer. OneOf are fields of which a message has exactly one. Types
// are the extensions of files by their type, Screens the panel's screens a page may open, Hosts
// where a link of any add-on may lead.
type BridgeMessage struct {
	Direction      string                `yaml:"direction"`
	Phase          int                   `yaml:"phase"`
	Shells         []string              `yaml:"shells"`
	Gesture        bool                  `yaml:"gesture"`
	Fields         Ordered[BridgeField]  `yaml:"fields"`
	OneOf          []string              `yaml:"one_of"`
	Answer         *Ordered[BridgeField] `yaml:"answer"`
	Rules          []string              `yaml:"rules"`
	Targets        []string              `yaml:"targets"`
	Screens        Ordered[Text]         `yaml:"screens"`
	Types          Ordered[string]       `yaml:"types"`
	KindsFrom      string                `yaml:"kinds_from"`
	MethodsFrom    string                `yaml:"methods_from"`
	Hosts          []string              `yaml:"hosts"`
	DeliversAs     string                `yaml:"delivers_as"`
	ContextByPanel map[string][]string   `yaml:"context_by_panel"`
	Note           Text                  `yaml:"note"`
}

// ValuesOf are the values an enum of the message may have, nil for a field of another type and for
// a map the message has not.
func (m BridgeMessage) ValuesOf(f BridgeField) []string {
	switch f.ValuesFrom {
	case "screens":
		return m.Screens.Keys
	case "types":
		return m.Types.Keys
	}
	return f.Values
}

// BridgeRefusal is a refusal of the bridge itself: its status, as of HTTP, and whether the same
// message may pass later.
type BridgeRefusal struct {
	Status int  `yaml:"status"`
	Retry  bool `yaml:"retry"`
	Note   Text `yaml:"note"`
}

// BridgeLimits bound a page beyond the fields of its messages: the calls on their way, the
// dialogs open at once, the toasts within a window, and the messages of a second, over which the
// frame is closed.
type BridgeLimits struct {
	RPCInFlight       int `yaml:"rpc_in_flight"`
	Dialogs           int `yaml:"dialogs"`
	Toasts            int `yaml:"toasts"`
	ToastsWindowMS    int `yaml:"toasts_window_ms"`
	MessagesPerSecond int `yaml:"messages_per_second"`
}

// BridgeTheme is the theme a page gets: the schemes and the colours, each by what it is for.
type BridgeTheme struct {
	Schemes []string      `yaml:"schemes"`
	Tokens  Ordered[Text] `yaml:"tokens"`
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
