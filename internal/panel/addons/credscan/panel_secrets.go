package credscan

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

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

// settingKeys are the settings LoadSecrets reads.
var settingKeys = []string{keyBotToken, keyBackupPassword, settings.KeySubPath}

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
	words          map[string]Kind // words of the values that are a subscription's token or a webhook's secret
	apiKeys        map[string]bool // hex sha256 of the panel's API keys among the values' words
	nodePins       map[string]bool // pins of the nodes' certificates whose join keys the values hold
}

// String keeps the secrets out of print and log lines.
func (PanelSecrets) String() string { return "credscan.PanelSecrets{…}" }

// GoString keeps them out of %#v.
func (s PanelSecrets) GoString() string { return s.String() }

// LoadSecrets reads the panel's secrets Scan compares values with, in one query: the settings'
// whole, the tables' only where the values hold them. Give it the values Scan will be given: a
// secret of the tables that only another value holds is not read.
func LoadSecrets(ctx context.Context, q *db.Queries, values ...any) (PanelSecrets, error) {
	c := candidatesOf(values)
	rows, err := q.CredscanSecrets(ctx, db.CredscanSecretsParams{
		SettingKeys: settingKeys,
		Hashes:      slices.Collect(maps.Keys(c.hashes)),
		Words:       slices.Collect(maps.Keys(c.words)),
		Pins:        slices.Collect(maps.Keys(c.pins)),
	})
	if err != nil {
		return PanelSecrets{}, fmt.Errorf("credscan: read the panel's secrets: %w", err)
	}
	return secretsOf(rows)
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
		seen := lookups{}
		w := walk{check: func(str string) Kind { return seen.each(str, c.keep) }}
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

// setting keeps the secret of a setting, stored as settings.Set writes it: a JSON string. The
// spaces around it go: it is pasted without them as often as with.
func (s *PanelSecrets) setting(key, raw string) error {
	var v string
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		// Not wrapped: a syntax error of encoding/json quotes the character it stopped at.
		return fmt.Errorf("credscan: setting %s holds no string", key)
	}
	v = strings.TrimSpace(v)
	switch key {
	case keyBotToken:
		if _, secret, ok := strings.Cut(v, ":"); ok {
			v = secret
		}
		s.botSecret = atLeast(v, minSecret)
	case keyBackupPassword:
		s.backupPassword = atLeast(v, minSecret)
	case settings.KeySubPath:
		s.subPath = atLeast(v, minSubPath)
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

// kindOf is the credential str holds, "" for none: by its shape first, then by the secrets of
// the settings, then by those of the tables, whose words count against MaxLookups.
func (s PanelSecrets) kindOf(str string, seen lookups) Kind {
	if kind := shapeOf(str); kind != "" {
		return kind
	}
	if kind := s.settingSecretOf(str); kind != "" {
		return kind
	}
	return seen.each(str, s.storedSecretOf)
}

// settingSecretOf is the secret of the settings str holds, "" for none.
func (s PanelSecrets) settingSecretOf(str string) Kind {
	switch {
	case s.botSecret != "" && strings.Contains(str, s.botSecret):
		return KindBotToken
	case s.backupPassword != "" && strings.Contains(str, s.backupPassword):
		return KindBackupPassword
	case s.subPath != "" && subLink(str, s.subPath):
		return KindSubscriptionLink
	}
	return ""
}

// storedSecretOf is the secret of the tables a word or a node key's pin is, "" for none.
func (s PanelSecrets) storedSecretOf(word, pin string) Kind {
	switch {
	case pin != "":
		if s.nodePins[pin] {
			return KindNodeKey
		}
	case s.words[word] != "":
		return s.words[word]
	case len(s.apiKeys) > 0 && strings.HasPrefix(word, apiKeyPrefix) && s.apiKeys[secure.SHA256Hex(word)]:
		return KindAPIKey
	}
	return ""
}

// subLink: str holds an address whose path begins with the subscriptions' path, followed by
// its end, "/", "?" or "#". The host may be any: the panel's domain, its address, the
// subscriptions' own domain and a former one all serve the same links.
func subLink(str, subPath string) bool {
	segment := "/" + subPath
	for from := 0; ; {
		i := strings.Index(str[from:], segment)
		if i < 0 {
			return false
		}
		at := from + i
		end := at + len(segment)
		if (end == len(str) || strings.IndexByte("/?#", str[end]) >= 0) && authorityBefore(str[:at]) {
			return true
		}
		from = at + 1
	}
}

// authorityBefore: before ends with the scheme and the host of a URL, so the path that follows
// begins there. Back from its end, the first character no host has must be the last of "://".
// The search stops there, at the latest at the slash of the segment before: over all the
// segments of a string it reads each character once.
func authorityBefore(before string) bool {
	i := strings.LastIndexAny(before, "/ \t\r\n\"'<>")
	return i >= 2 && i < len(before)-1 && before[i-2:i+1] == "://"
}
