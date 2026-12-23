package credscan

// Kind is what a credential found in a value is.
type Kind string

const (
	// KindAPIKey: an API key's shape (mk_…), or one of the panel's keys by its hash.
	KindAPIKey Kind = "api_key"
	// KindSupportToken: a support access token's shape (ms_…).
	KindSupportToken Kind = "support_token"
	// KindWebhookSecret: a webhook secret's shape (whsec_…), or a secret of the panel's webhooks.
	KindWebhookSecret Kind = "webhook_secret"
	// KindBotToken: a Telegram bot token's shape, or the panel's own bot's token.
	KindBotToken Kind = "bot_token"
	// KindAddonToken: an addon's own token (mab_…, mat_…, mbt_…).
	KindAddonToken Kind = "addon_token"
	// KindSubscriptionLink: an address under the subscriptions' secret path.
	KindSubscriptionLink Kind = "subscription_link"
	// KindSubscriptionToken: the token of one of the panel's subscriptions.
	KindSubscriptionToken Kind = "subscription_token"
	// KindNodeKey: the join key of one of the panel's nodes.
	KindNodeKey Kind = "node_key"
	// KindBackupPassword: the password of the panel's backups to Telegram.
	KindBackupPassword Kind = "backup_password"
	// KindTooLarge: the value was not checked to its end. It is past a limit of the scan, holds
	// a word or a node key LoadSecrets was not given, or is a Go value Scan does not read (a
	// struct). Refuse it as too large; Redact has replaced it whole.
	KindTooLarge Kind = "too_large"
)

// Finding is a credential found in a value: what it is and where, never the value itself. Kind
// and Path name no secret of the panel's, only what of the value holds one: a refusal may carry
// them. A value an addon sends itself (a ui.rpc call's body) is scanned with
// PanelSecrets.Unguessable: compared with the secrets an admin chooses, the refusals would answer
// the addon's guesses of them.
type Finding struct {
	Kind Kind
	// Path is where in the value, written as request locations are: "smtp.password",
	// "items[2].token"; "" is the value itself. A key of an object that is a credential is
	// reported at its object, and a key too long to be compared whole is written as "…", so
	// that a path never carries one.
	Path string
}

// Limits of one scan.
const (
	// MaxString is the longest string scanned: the body of a request to the panel (§12.1), so
	// that no string a request can hold is refused for its length alone.
	MaxString = 1 << 20
	// MaxNodes bounds the values of one scan: objects, arrays and scalars.
	MaxNodes = 100_000
	// MaxLookups bounds the distinct words and node keys of one value that LoadSecrets asks the
	// database about, and the words of each statement it asks in.
	MaxLookups = 10_000
)

// Scan finds the first credential v holds, in a fixed order; nil when there is none. s are the
// panel's secrets LoadSecrets read for v; with PanelSecrets{} only the shapes are found.
//
// v is a value as encoding/json decodes one into any (map[string]any, []any, string, float64 or
// json.Number, bool, nil), a json.RawMessage, a string or []byte of text, or a map, slice, array
// or pointer of Go values (map[string][]byte, []string). Bytes are text wherever they are. A
// value that writes its own JSON (json.Marshaler, encoding.TextMarshaler) is scanned as that
// JSON. A struct is refused as KindTooLarge: give Scan what of it an addon gets, its JSON or a
// map.
func Scan(v any, s PanelSecrets) *Finding {
	seen := newLookups(false)
	w := walk{check: func(r *reading) []hit { return s.hits(r, seen) }}
	return w.value(v)
}
