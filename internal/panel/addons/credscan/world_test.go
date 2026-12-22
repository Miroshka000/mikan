package credscan

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

// world is a panel with one live credential of each kind it keeps. The API key and the webhook's
// secret are of lengths no shape knows: only their values find them. minted is an API key as the
// panel makes it.
type world struct {
	bot, password, subPath, apiKey, minted, webhook, subToken, imported, nodeKey string
	rows                                                                         []db.CredscanSecretsRow
}

func newWorld(t testing.TB) world {
	t.Helper()
	key, pin := nodeKey(t)
	w := world{
		bot: botToken(), password: `correct "horse" & батарея ` + secure.Token(6), subPath: "AbCdEf123456",
		apiKey: apiKeyPrefix + secure.Token(48), minted: apiKeyPrefix + secure.Token(apiKeyLen), webhook: webhookSecretPrefix + secure.Token(30),
		subToken: secure.Token(24), imported: "Short_Uuid-" + secure.Token(9), nodeKey: key,
	}
	w.rows = []db.CredscanSecretsRow{
		setting(keyBotToken, w.bot), setting(keyBackupPassword, w.password), setting(settings.KeySubPath, w.subPath),
		setting(settings.KeyLegacySubKind, string(panelimport.Marzban)), setting(settings.KeyLegacySubSecret, legacySecret),
		{Source: fromAPIKeys, Secret: secure.SHA256Hex(w.apiKey)},
		{Source: fromAPIKeys, Secret: secure.SHA256Hex(w.minted)},
		{Source: fromWebhooks, Secret: w.webhook},
		{Source: fromUsers, Secret: w.subToken},
		{Source: fromLegacy, Secret: w.imported},
		{Source: fromNodes, Secret: pin},
	}
	return w
}

// loaded are the panel's secrets as LoadSecrets reads them for values: of the tables only the
// rows the values ask about, so that a credential whose word was not asked about is not found.
func (w world) loaded(t testing.TB, values ...any) PanelSecrets {
	t.Helper()
	c := candidatesOf(values)
	asked := map[string]map[string]struct{}{
		fromAPIKeys: c.hashes, fromWebhooks: c.words, fromUsers: c.words, fromLegacy: c.words, fromNodes: c.pins,
	}
	var rows []db.CredscanSecretsRow
	for _, r := range w.rows {
		if _, ok := asked[r.Source][r.Secret]; ok || r.Source == fromSettings {
			rows = append(rows, r)
		}
	}
	s, err := secretsOf(rows)
	if err != nil {
		t.Fatal(err)
	}
	s.askedWords, s.askedPins = c.words, c.pins
	return s
}

// credential is one a value holds: written as an addon would keep it, and what Redact leaves of
// that in a text.
type credential struct {
	name, text string
	kind       Kind
	left       string
}

// credentials are one of each kind: those of a shape, which are nobody's, and the panel's own.
func (w world) credentials() []credential {
	deadKey := apiKeyPrefix + secure.Token(apiKeyLen)
	id, _, _ := strings.Cut(w.bot, ":")
	return []credential{
		{"an API key's shape", deadKey, KindAPIKey, Marker},
		{"a support token", support.TokenPrefix + secure.Token(support.TokenLen), KindSupportToken, Marker},
		{"a webhook secret's shape", webhookSecretPrefix + secure.Token(webhookSecretLen), KindWebhookSecret, Marker},
		{"a bot token's shape", botToken(), KindBotToken, Marker},
		{"a bootstrap token", v3auth.BootstrapPrefix + addonSecret(), KindAddonToken, Marker},
		{"an access token", v3auth.AccessPrefix + addonSecret(), KindAddonToken, Marker},
		{"the holder's bot token", "5" + v3auth.BotTokenMarker + addonSecret(), KindAddonToken, "5:" + Marker},
		{"the panel's bot token in an address", "https://api.telegram.org/bot" + w.bot + "/getMe", KindBotToken, "https://api.telegram.org/bot" + id + ":" + Marker + "/getMe"},
		{"the backups' password", w.password, KindBackupPassword, Marker},
		{"a subscription's address", "https://203.0.113.7:8443/" + w.subPath + "/" + w.subToken + "?format=clash", KindSubscriptionLink, Marker},
		{"a subscription's token", w.subToken, KindSubscriptionToken, Marker},
		{"an old address of the token", "https://old.example.com/sub/" + w.subToken + "/clash", KindSubscriptionToken, "https://old.example.com/sub/" + Marker + "/clash"},
		{"an imported subscription's token", w.imported, KindSubscriptionToken, Marker},
		{"a token the old panel signed", marzbanToken, KindSubscriptionToken, Marker},
		{"a JWT the old panel signed", marzbanJWT, KindSubscriptionToken, Marker},
		{"an API key of the panel's", w.apiKey, KindAPIKey, Marker},
		{"a webhook secret of the panel's", w.webhook, KindWebhookSecret, Marker},
		{"a node's join key", w.nodeKey, KindNodeKey, Marker},
	}
}

// redacted is what Redact leaves of value with s, and what it says it removed. What it promises of
// every value is checked here: no scan of what is left finds anything, JSON stays JSON, bytes
// that are no text keep their length, the value given is not written to, and there is nothing to
// do a second time.
func redacted(t testing.TB, value string, s PanelSecrets) (string, []Removed) {
	t.Helper()
	given := []byte(value)
	clean, removed := Redact(given, s)
	if string(given) != value {
		t.Fatalf("Redact wrote to the value it was given: %q, was %q", given, value)
	}
	for name, v := range map[string]any{"text": clean, "JSON": json.RawMessage(clean), "a string": string(clean)} {
		if f := Scan(v, s); f != nil {
			t.Fatalf("Scan of what is left, as %s: %+v\nvalue %q\nleft  %q", name, f, value, clean)
		}
	}
	if json.Valid(given) && !json.Valid(clean) {
		t.Fatalf("no JSON any more\nvalue %q\nleft  %q", value, clean)
	}
	if isBinary(value) && len(clean) != len(value) {
		t.Fatalf("%d bytes became %d\nvalue %q\nleft  %q", len(value), len(clean), value, clean)
	}
	if again, more := Redact(clean, s); more != nil || !bytes.Equal(again, clean) {
		t.Fatalf("a second pass removed %+v\nleft  %q\nagain %q", more, clean, again)
	}
	if removed == nil && string(clean) != value {
		t.Fatalf("changed with nothing removed\nvalue %q\nleft  %q", value, clean)
	}
	return string(clean), removed
}
