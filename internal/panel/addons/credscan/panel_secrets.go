package credscan

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"

	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The settings that hold a secret of the panel. Their owners, tgate and tgbackup, would bring
// the bot and the billing into this package: it keeps their names, and
// TestLoadSecretsFindsEachLiveSecret writes the secrets under the owners' constants.
const (
	keyBotToken = "tg_token" // tgate.KeyToken
	//nolint:gosec // G101 takes the name of the setting (tgbackup.KeyPassword) for a password.
	keyBackupPassword = "tg_backup_password"
)

// settingKeys are the settings LoadSecrets reads. The old panel's kind and secret check the
// links Marzban or PasarGuard signed, as the panel checks them (panelimport.LoadLegacy).
var settingKeys = []string{keyBotToken, keyBackupPassword, settings.KeySubPath, settings.KeyLegacySubKind, settings.KeyLegacySubSecret}

// Where a row of CredscanSecrets comes from, its source.
const (
	fromSettings = "settings"
	fromAPIKeys  = "api_keys"
	fromWebhooks = "webhook_endpoints"
	fromUsers    = "users"
	fromLegacy   = "legacy_sub_tokens"
	fromNodes    = "nodes"
)

const (
	// minSecret is the shortest secret of the settings looked for: a shorter one would be found
	// inside ordinary words. The backups' password is at least 20 (tgbackup.MinPassword).
	minSecret = 16
	// minSubPath is the shortest subscriptions' path taken for one, the installer's shortest
	// (cli.validPathSegment): any site's address could begin with a shorter one.
	minSubPath = 8
)

// PanelSecrets are the panel's live secrets a scan compares strings with. Those of the settings
// are whole; of the tables', only what the values LoadSecrets was given hold, so that the
// tokens of a big panel never come into memory. The zero value knows none: Scan finds the
// shapes alone.
type PanelSecrets struct {
	botSecret      string // the bot token's part after the colon: the id before it is public
	backupPassword string
	subPath        string
	legacy         panelimport.Verifier // checks the links an old panel signed
	words          map[string]Kind      // words of the values that are a subscription's token or a webhook's secret
	apiKeys        map[string]bool      // hex sha256 of the panel's API keys among the values' words
	nodePins       map[string]bool      // pins of the nodes' certificates whose join keys the values hold
	askedWords     map[string]struct{}  // the words LoadSecrets asked the tables about; nil: none were
	askedPins      map[string]struct{}  // the pins it asked about
	liveOnly       bool                 // no shapes are looked for (LiveOnly)
}

// String keeps the secrets out of print and log lines.
func (PanelSecrets) String() string { return "credscan.PanelSecrets{…}" }

// GoString keeps them out of %#v.
func (s PanelSecrets) GoString() string { return s.String() }

// Unguessable is s without the secrets an admin chooses, the backups' password and the
// subscriptions' path, to scan a value an addon sends itself: the body of a ui.rpc call.
// Compared with such a value, they would answer the addon's guesses, a body of ten thousand
// passwords halved call by call until the one refused is left. And an addon that knew one would
// send it encoded: the comparison would keep nothing from it. The other secrets are long and
// random, or signed: a refusal tells nothing of them.
func (s PanelSecrets) Unguessable() PanelSecrets {
	s.backupPassword, s.subPath = "", ""
	return s
}

// LiveOnly is s to compare with by value alone: a shape is refused only when it is a secret of
// the panel's. A payment provider's own key may have the shape of a bot's token or a webhook's
// secret, so the secrets of an installation that takes payments are scanned with it, at the move
// to v3 and in the form.
func (s PanelSecrets) LiveOnly() PanelSecrets {
	s.liveOnly = true
	return s
}

// LoadSecrets reads the panel's secrets Scan compares values with: the settings' whole, the
// tables' only where the values hold them, MaxLookups words at most a statement. Give it the
// values Scan will be given: Scan refuses as KindTooLarge a word or a node key LoadSecrets was
// not asked about, of another value or past MaxLookups of its own. For Redact give it the same
// []byte, and for RedactKey the same string. A sweep over many values loads them a batch at a
// time: the words of a batch are kept until it is scanned.
func LoadSecrets(ctx context.Context, q *db.Queries, values ...any) (PanelSecrets, error) {
	c := candidatesOf(values)
	rows, err := c.read(ctx, q)
	if err != nil {
		return PanelSecrets{}, fmt.Errorf("credscan: read the panel's secrets: %w", err)
	}
	s, err := secretsOf(rows)
	if err != nil {
		return PanelSecrets{}, err
	}
	s.askedWords, s.askedPins = c.words, c.pins
	return s, nil
}

// candidates are what of the values the database is asked about.
type candidates struct {
	words, hashes, pins map[string]struct{}
}

// candidatesOf walks each value as Scan will and keeps its words, the hashes of those that may
// be API keys, and its node keys' pins, up to MaxLookups of each value: Scan stops there too.
func candidatesOf(values []any) candidates {
	c := candidates{words: map[string]struct{}{}, hashes: map[string]struct{}{}, pins: map[string]struct{}{}}
	for _, v := range values {
		seen := newLookups()
		w := walk{check: func(r *reading) Kind { return firstKind(seen.hits(r.text, isBinary(r.text), c.keep)) }}
		// Where the walk stops at a limit, Scan stops and reports it: nothing past it is needed.
		_ = w.value(v)
	}
	return c
}

// keep files a word or a pin to ask about; it finds nothing itself.
func (c candidates) keep(word, pin string) Kind {
	if pin != "" {
		c.pins[pin] = struct{}{}
		return ""
	}
	c.words[word] = struct{}{}
	if strings.HasPrefix(word, apiKeyPrefix) {
		c.hashes[secure.SHA256Hex(word)] = struct{}{}
	}
	return ""
}

// read asks the database about the candidates in statements of MaxLookups of each at most, the
// settings with the first: the words of a sweep over many values would make one statement of
// millions.
func (c candidates) read(ctx context.Context, q *db.Queries) ([]db.CredscanSecretsRow, error) {
	words, hashes, pins := slices.Collect(maps.Keys(c.words)), slices.Collect(maps.Keys(c.hashes)), slices.Collect(maps.Keys(c.pins))
	keys := settingKeys
	var rows []db.CredscanSecretsRow
	for from := 0; from == 0 || from < max(len(words), len(hashes), len(pins)); from += MaxLookups {
		batch, err := q.CredscanSecrets(ctx, db.CredscanSecretsParams{
			SettingKeys: keys, Hashes: batchOf(hashes, from), Words: batchOf(words, from), Pins: batchOf(pins, from),
		})
		if err != nil {
			return nil, err
		}
		rows = append(rows, batch...)
		keys = nil
	}
	return rows, nil
}

// batchOf is the MaxLookups items of list from from on, fewer at its end.
func batchOf(list []string, from int) []string {
	from = min(from, len(list))
	return list[from:min(from+MaxLookups, len(list))]
}

// secretsOf makes the secrets of the rows CredscanSecrets read.
func secretsOf(rows []db.CredscanSecretsRow) (PanelSecrets, error) {
	s := PanelSecrets{words: map[string]Kind{}, apiKeys: map[string]bool{}, nodePins: map[string]bool{}}
	for _, r := range rows {
		switch r.Source {
		case fromSettings:
			if err := s.setting(r.Name, r.Secret); err != nil {
				return PanelSecrets{}, err
			}
		case fromAPIKeys:
			s.apiKeys[r.Secret] = true
		case fromWebhooks:
			s.words[r.Secret] = KindWebhookSecret
		case fromUsers, fromLegacy:
			s.words[r.Secret] = KindSubscriptionToken
		case fromNodes:
			s.nodePins[r.Secret] = true
		default:
			return PanelSecrets{}, fmt.Errorf("credscan: rows of %q are not known", r.Source)
		}
	}
	return s, nil
}

// setting keeps a setting, stored as settings.Set writes it: a JSON string. The secrets compared
// lose the spaces around them, as they are pasted without them as often as with; the old
// panel's are kept as the links are checked with them.
func (s *PanelSecrets) setting(key, raw string) error {
	var v string
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		// Not wrapped: a syntax error of encoding/json quotes the character it stopped at.
		return fmt.Errorf("credscan: setting %s holds no string", key)
	}
	switch key {
	case keyBotToken:
		v = strings.TrimSpace(v)
		if _, secret, ok := strings.Cut(v, ":"); ok {
			v = secret
		}
		s.botSecret = atLeast(v, minSecret)
	case keyBackupPassword:
		s.backupPassword = atLeast(strings.TrimSpace(v), minSecret)
	case settings.KeySubPath:
		s.subPath = atLeast(strings.TrimSpace(v), minSubPath)
	case settings.KeyLegacySubKind:
		s.legacy.Kind = panelimport.Kind(v)
	case settings.KeyLegacySubSecret:
		s.legacy.Secret = v
	}
	return nil
}

// atLeast is v when it has n bytes or more, "" otherwise.
func atLeast(v string, n int) string {
	if len(v) < n {
		return ""
	}
	return v
}

// hits yields the credentials r holds: by their shape first, then by the secrets of the
// settings, then by those of the tables, whose words count against MaxLookups.
func (s PanelSecrets) hits(r *reading, seen lookups) iter.Seq[hit] {
	return func(yield func(hit) bool) {
		binary := isBinary(r.text)
		if !s.liveOnly && !r.isDecoded() {
			for h := range shapesIn(r.text, binary) {
				if !yield(h) {
					return
				}
			}
		}
		for h := range s.settingSecrets(r.text, binary) {
			if !yield(h) {
				return
			}
		}
		for h := range seen.hits(r.text, binary, s.storedSecretOf) {
			if !yield(h) {
				return
			}
		}
	}
}

// settingSecrets yields the secrets of the settings text holds.
func (s PanelSecrets) settingSecrets(text string, binary bool) iter.Seq[hit] {
	return func(yield func(hit) bool) {
		for _, secret := range []struct {
			kind Kind
			in   iter.Seq[span]
		}{
			{KindBotToken, secretIn(text, s.botSecret)},
			{KindBackupPassword, secretIn(text, s.backupPassword)},
			{KindSubscriptionLink, subLinks(text, s.subPath, binary)},
			{KindSubscriptionToken, s.signedLinks(text)},
		} {
			for at := range secret.in {
				if !yield(hit{secret.kind, at}) {
					return
				}
			}
		}
	}
}

// secretIn yields where text holds secret, nowhere when the panel has none.
func secretIn(text, secret string) iter.Seq[span] {
	if secret == "" {
		return func(func(span) bool) {}
	}
	return occurrences(text, secret)
}

// storedSecretOf is the secret of the tables a word or a node key's pin is, "" for none. One
// LoadSecrets did not ask about is KindTooLarge: the load stopped short of it, or was for other
// values, and a row of it may be there unread.
func (s PanelSecrets) storedSecretOf(word, pin string) Kind {
	if pin != "" {
		switch {
		case unread(s.askedPins, pin):
			return KindTooLarge
		case s.nodePins[pin]:
			return KindNodeKey
		}
		return ""
	}
	switch {
	case unread(s.askedWords, word):
		return KindTooLarge
	case s.words[word] != "":
		return s.words[word]
	case len(s.apiKeys) > 0 && strings.HasPrefix(word, apiKeyPrefix) && s.apiKeys[secure.SHA256Hex(word)]:
		return KindAPIKey
	}
	return ""
}

// unread: LoadSecrets did not ask the tables about key. The zero value was never loaded and
// compares nothing with the tables: nothing is unread to it.
func unread(asked map[string]struct{}, key string) bool {
	if asked == nil {
		return false
	}
	_, ok := asked[key]
	return !ok
}
