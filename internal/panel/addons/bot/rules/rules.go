package rules

import (
	"regexp"
	"time"
)

// Chat is a kind of chat a call may be for.
type Chat string

const (
	Contacts Chat = "contacts" // the private chat of an account that wrote to the bot
	Granted  Chat = "granted"  // a chat the admin granted to the installation (bot:chats)
)

// Call is how a call goes out.
type Call string

const (
	CallLocal  Call = "local"  // the panel answers itself
	CallDirect Call = "direct" // to Telegram at once
	CallQueued Call = "queued" // through the outbox, at the pace Telegram takes
)

// Source is where the ledger has a message from.
type Source string

const (
	Own      Source = "own"      // the installation sent it
	Incoming Source = "incoming" // the panel gave it to the holder in getUpdates
)

// MediaSource is a way to name a file.
type MediaSource string

const (
	MediaFileID      MediaSource = "file_id"
	MediaURL         MediaSource = "url"
	MediaUpload      MediaSource = "upload"
	MediaPlaceholder MediaSource = "placeholder"
)

// Kind is how the proxy checks a value.
type Kind string

const (
	KindFlag          Kind = "flag"           // a boolean, passed as it is
	KindSaid          Kind = "said"           // a text the subscriber sends as his own by a press, without a link the policy does not let in
	KindPlain         Kind = "plain"          // a number or a string without links, within MaxBytes, passed as it is
	KindInteger       Kind = "integer"        // within Min and Max
	KindString        Kind = "string"         // within Max, MaxBytes, Enum, Pattern and DenyPrefix
	KindText          Kind = "text"           // a text of up to Max characters with links and Placeholders
	KindEntities      Kind = "entities"       // the entities of a text, each by Items
	KindObject        Kind = "object"         // Fields, and no other
	KindVariant       Kind = "variant"        // an object whose field type chooses one of Types
	KindMarkup        Kind = "markup"         // an object that holds the name of one of Types
	KindArray         Kind = "array"          // from Min to Max of Items
	KindRows          Kind = "rows"           // an array of arrays of Items, up to Max of them in all
	KindChat          Kind = "chat"           // the chat the call is for
	KindThread        Kind = "thread"         // the topic of a granted forum
	KindMessage       Kind = "message"        // a message of the ledger, by Ledger
	KindLink          Kind = "link"           // an address by the policy of links, or one of Whole
	KindBotLink       Kind = "bot_link"       // an address of the service bot alone
	KindPlaceholder   Kind = "placeholder"    // one of Whole and nothing else
	KindMedia         Kind = "media"          // a file in one of the ways of Accepts
	KindFileID        Kind = "file_id"        // a file of this bot, but for those the panel drew
	KindRecipient     Kind = "recipient"      // the account the message goes to
	KindCallbackQuery Kind = "callback_query" // a press the panel gave the holder
)

// Method is a method of the Bot API the holder may call. Message says that a call makes a message
// and may spend messages_per_day.
type Method struct {
	Chats   []Chat
	Call    Call
	Message bool
	Params  map[string]Param
}

// Param is how the proxy checks a parameter, or a field or an item of one. Which of the fields
// below matter is told by Kind; zero limits bound nothing.
type Param struct {
	Kind Kind
	// Min and Max bound an integer, the items of an array or the characters of a string or a text;
	// a text is counted once its placeholders are expanded. MaxBytes bounds a string in bytes.
	Min, Max, MaxBytes int
	Enum               []string
	Pattern            *regexp.Regexp
	DenyPrefix         string
	// Links: the addresses of the text go by the policy of links.
	Links bool
	// Placeholders may stand in the text as a word apart, Whole may be the whole value. Both are
	// keys of Placeholders.
	Placeholders, Whole []string
	Accepts             []MediaSource
	// Ledger is whose messages the value may name in each kind of chat; a kind that is not there
	// has none.
	Ledger map[Chat][]Source
	Items  *Param
	Fields map[string]Param
	// Denied are fields of the Bot API closed on purpose, each with the reason.
	Denied map[string]string
	// Types are the forms of the object, by the value of its field type (KindVariant) or by the
	// field that makes it one (KindMarkup). The field type itself is not among a form's Fields.
	Types map[string]Param
	// Granted are the Fields or the Types that stay in a granted chat; nil for all.
	Granted []string
}

// Placeholder is a {{mikan:<name>…}} of the panel's.
type Placeholder struct {
	// Arg names what must follow the name after a colon: {{mikan:import:<app>}}.
	Arg string
	// User: a subscription may be named last; without one it is the account's current one.
	User bool
	// Anchor is what an anchor of the page may be; nil when it takes none.
	Anchor *regexp.Regexp
	// Phase is the phase that brings it.
	Phase int
}

// LimitSet are the numbers of the holder's limits.
type LimitSet struct {
	// CallsPerInteraction are the calls an update or a notice gives, InstallationRPS bounds all
	// the calls of an installation in a second.
	CallsPerInteraction, InstallationRPS int
	// Text, Caption and CopyText are in characters, placeholders expanded.
	Text, Caption, CopyText int
	// UploadBytes and PhotoBytes bound a file sent, DownloadBytes one taken by the path getFile
	// gave, which works for FilePathTTL.
	UploadBytes, PhotoBytes, DownloadBytes int64
	FilePathTTL                            time.Duration
	// The ledger keeps the last OwnContacts of the installation's messages in a private chat and
	// OwnGranted in a granted one, the others for OwnKeep, and the incoming ones for IncomingKeep.
	OwnContacts, OwnGranted int
	OwnKeep, IncomingKeep   time.Duration
}
