package echo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// Known is a value the panel put into a call in the place of a placeholder.
type Known struct{ Value, Placeholder string }

// Secrets reads what of the words and files of a batch is the panel's secret: *db.Queries.
type Secrets interface {
	EchoSecrets(ctx context.Context, arg db.EchoSecretsParams) ([]db.EchoSecretsRow, error)
}

// Deps are what a Redactor asks. All are required.
type Deps struct {
	Secrets Secrets
	Ledger  Ledger
	// LinkCode: the panel signed word as a code that links a subscription, expired or not. A
	// word given to it is as long as a code is (linkCodeLen).
	LinkCode func(word string) bool
}

// Redactor cleans what goes to the holder of the bot. It is safe for concurrent use.
type Redactor struct{ d Deps }

// New makes a Redactor.
func New(d Deps) *Redactor { return &Redactor{d: d} }

// Answer is Telegram's answer to a call of the installation iid, as its addon may see it: known
// are the values the call carried. An answer with a picture the panel drew goes through
// Media.Remember first. The address of the Mini App and the path of the subscriptions are known
// without that, in updates as well.
func (r *Redactor) Answer(ctx context.Context, iid string, known []Known, body []byte) ([]byte, error) {
	out, err := r.clean(ctx, iid, known, [][]byte{body}, true)
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// Updates are updates of the bot as the addon of the installation iid may see them, in the same
// order. A message of the batch that another of it quotes has to be in the ledger already. One
// update that cannot be read is an error of the whole batch: the caller reads each before.
func (r *Redactor) Updates(ctx context.Context, iid string, raw [][]byte) ([][]byte, error) {
	return r.clean(ctx, iid, nil, raw, false)
}

// Description is a text about a call that did not come from Telegram as JSON, of a failed
// connection say. The database is not asked: whatever looks like a token is taken for one.
func (r *Redactor) Description(s string) string {
	f := finder{judge: shapes{code: r.d.LinkCode}}
	return newEdit(s, f.spans(s), false).Text()
}

// clean does the work in three goes: what goes whole, what to ask the database about, and what
// it says is cut out. The ledger and the database are asked once each, however long the batch.
func (r *Redactor) clean(ctx context.Context, iid string, known []Known, raw [][]byte, answer bool) ([][]byte, error) {
	docs := make([]*node, len(raw))
	for i, b := range raw {
		doc, err := parse(b)
		if err != nil {
			return nil, err
		}
		docs[i] = doc
	}
	if err := r.dropForeign(ctx, iid, docs); err != nil {
		return nil, err
	}
	w := &walk{}
	asked := &candidates{words: map[string]struct{}{}, files: map[string]struct{}{}, chats: map[int64]struct{}{}}
	for _, doc := range docs {
		asked.taken = 0
		w.ask(doc, asked)
	}
	secrets, err := r.secrets(ctx, asked)
	if err != nil {
		return nil, err
	}
	w.find.judge, w.media, w.lost = secrets, secrets.media, secrets.lost
	w.find.known = byLength(append(slices.Clone(known), Known{Value: secrets.botSecret, Placeholder: maskedSecret}))
	out := make([][]byte, len(raw))
	for i, b := range raw {
		doc := docs[i]
		w.document(doc, answer)
		if out[i] = b; doc.dirty() {
			out[i] = doc.append(nil)
		}
	}
	return out, nil
}

// keyBotToken is tgate.KeyToken, the setting with the token of the bot: tgate would bring the billing into
// this package, and TestTokenOfTheBotIsMasked holds the two names equal.
const keyBotToken = "tg_token"

// settingKeys are the settings the links of the panel are known by, and those of an old one
// (panelimport.LoadLegacy), and the token of the bot.
var settingKeys = []string{keyBotToken, settings.KeySubPath, settings.KeyLegacySubPath, settings.KeyLegacySubKind, settings.KeyLegacySubSecret}

// Where a row of EchoSecrets comes from, its source.
const (
	fromSettings = "settings"
	fromUsers    = "users"
	fromLegacy   = "legacy_sub_tokens"
	fromMedia    = "addon_panel_media"
	fromSent     = "addon_panel_media_sent"
)

// secrets asks the database which of the candidates are secrets.
func (r *Redactor) secrets(ctx context.Context, asked *candidates) (*confirmed, error) {
	rows, err := r.d.Secrets.EchoSecrets(ctx, db.EchoSecretsParams{
		SettingKeys: settingKeys, Words: slices.Collect(maps.Keys(asked.words)), Files: slices.Collect(maps.Keys(asked.files)),
		Chats: slices.Collect(maps.Keys(asked.chats)), AnyChat: asked.forwarded,
	})
	if err != nil {
		return nil, fmt.Errorf("echo: read the panel's secrets: %w", err)
	}
	c := &confirmed{code: r.d.LinkCode, asked: asked.words, tokens: map[string]bool{}, media: map[string]bool{}, lost: map[int64][]int64{}}
	for _, row := range rows {
		switch row.Source {
		case fromUsers, fromLegacy:
			c.tokens[row.Value] = true
		case fromMedia:
			c.media[row.Value] = true
		case fromSent:
			chat, errChat := strconv.ParseInt(row.Name, 10, 64)
			at, errAt := strconv.ParseInt(row.Value, 10, 64)
			if err := errors.Join(errChat, errAt); err != nil {
				return nil, fmt.Errorf("echo: read a picture on its way: %w", err)
			}
			c.lost[chat] = append(c.lost[chat], at)
		case fromSettings:
			if err := c.setting(row.Name, row.Value); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("echo: rows of %q are not known", row.Source)
		}
	}
	return c, nil
}

// botSecretOf is the part of the bot's token after the colon: the number before it is public. "" is a word
// too short to be one, which ordinary texts could hold.
func botSecretOf(token string) string {
	if _, secret, ok := strings.Cut(token, ":"); ok && len(secret) >= minToken {
		return secret
	}
	return ""
}

// setting keeps a setting, stored as settings.Set writes it: a JSON string.
func (c *confirmed) setting(key, raw string) error {
	var v string
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		// Not wrapped: a syntax error of encoding/json quotes the character it stopped at.
		return fmt.Errorf("echo: setting %s holds no string", key)
	}
	switch key {
	case keyBotToken:
		c.botSecret = botSecretOf(v)
	case settings.KeySubPath:
		c.subPath = v
	case settings.KeyLegacySubPath:
		c.oldPath = v
	case settings.KeyLegacySubKind:
		c.old.Kind = panelimport.Kind(v)
	case settings.KeyLegacySubSecret:
		c.old.Secret = v
	}
	return nil
}
