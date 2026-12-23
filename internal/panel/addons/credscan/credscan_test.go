package credscan

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodetls"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/support"
)

// addonSecret is a body of the addon's tokens (v3auth): 43 characters of base64url, the dash
// and the underscore among them.
func addonSecret() string {
	return "a-_" + secure.Token(v3auth.TokenChars-3)
}

// botToken is shaped as Telegram's: the bot's id, a colon and 35 characters.
func botToken() string {
	return "7123456789:AAH" + secure.Token(32)
}

// nodeKey is a join key of a node (nodetls.Key) and the pin of its certificate.
func nodeKey(t testing.TB) (key, pin string) {
	t.Helper()
	cert, err := nodetls.Generate("api.lan", x509.ExtKeyUsageServerAuth, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if pin, err = nodetls.Fingerprint(cert.CertPEM); err != nil {
		t.Fatal(err)
	}
	key, err = nodetls.Key{Port: 2096, PanelPin: strings.Repeat("ab", 32), CertPEM: cert.CertPEM, KeyPEM: cert.KeyPEM}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return key, pin
}

// setting is a row of a setting as the table keeps it: JSON.
func setting(key, value string) db.CredscanSecretsRow {
	raw, _ := json.Marshal(value)
	return db.CredscanSecretsRow{Source: fromSettings, Name: key, Secret: string(raw)}
}

func secrets(t *testing.T, rows ...db.CredscanSecretsRow) PanelSecrets {
	t.Helper()
	s, err := secretsOf(rows)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func wantKind(t *testing.T, name string, f *Finding, kind Kind, secret string) {
	t.Helper()
	if f == nil || f.Kind != kind {
		t.Fatalf("%s: finding %+v, want %s", name, f, kind)
	}
	if secret != "" && strings.Contains(f.Path, secret) {
		t.Fatalf("%s: the path %q carries the credential", name, f.Path)
	}
}

// Each shape of §10.5 is found alone and inside the text, address or JSON it was pasted into,
// whoever's credential it is: no panel secret is known here.
func TestScanFindsEachShape(t *testing.T) {
	apiKey := apiKeyPrefix + secure.Token(apiKeyLen)
	webhook := webhookSecretPrefix + secure.Token(webhookSecretLen)
	bot, addonBot := botToken(), "5"+v3auth.BotTokenMarker+addonSecret()
	for _, c := range []struct {
		name, value string
		kind        Kind
	}{
		{"api key", apiKey, KindAPIKey},
		{"api key in a header", "Authorization: Bearer " + apiKey, KindAPIKey},
		{"api key in a query", "https://panel.example.com/api/v1/users?key=" + apiKey + "&page=2", KindAPIKey},
		{"api key before an underscore", apiKey + "_backup", KindAPIKey},
		{"support token", support.TokenPrefix + secure.Token(support.TokenLen), KindSupportToken},
		{"webhook secret", webhook, KindWebhookSecret},
		{"webhook secret in JSON text", `{"secret":"` + webhook + `"}`, KindWebhookSecret},
		{"bot token", bot, KindBotToken},
		{"bot token in a sentence", "токен бота: " + bot + ", не теряйте", KindBotToken},
		{"bot token after a colon", "token:" + bot, KindBotToken},
		{"bootstrap", v3auth.BootstrapPrefix + addonSecret(), KindAddonToken},
		{"access token", "Bearer " + v3auth.AccessPrefix + addonSecret(), KindAddonToken},
		{"bot token of the holder", addonBot, KindAddonToken},
		{"holder's secret alone", strings.TrimPrefix(v3auth.BotTokenMarker, ":") + addonSecret(), KindAddonToken},
	} {
		wantKind(t, c.name, Scan(c.value, PanelSecrets{}), c.kind, c.value)
	}
}

// What only resembles a credential, and the addresses and texts settings are made of, pass:
// with the panel's secrets known as well.
func TestScanLeavesOrdinaryValues(t *testing.T) {
	key, _ := nodeKey(t)
	s := secrets(t, setting(keyBotToken, botToken()), setting(keyBackupPassword, "correct horse battery staple"),
		setting(settings.KeySubPath, "AbCdEf123456"))
	for _, v := range []string{
		"", "hello", "Привет! Ваша подписка продлена до 1 марта.", "https://example.com/",
		"https://t.me/mikan_support_bot", "https://example.com/catalog/items?page=2&sort=price#top",
		"smtp.example.com", "admin@example.com", "550e8400-e29b-41d4-a716-446655440000",
		strings.Repeat("ab", 32),                     // a sha256 in hex
		apiKeyPrefix + secure.Token(apiKeyLen-1),     // too short
		apiKeyPrefix + secure.Token(apiKeyLen+1),     // a longer word is no key
		"x" + apiKeyPrefix + secure.Token(apiKeyLen), // nor one inside a word
		"ms_teams_webhook", webhookSecretPrefix + "test", "12:30", "chat 123456",
		"1234:" + secure.Token(35),      // too short an id for a bot's
		"123456789:" + secure.Token(41), // too long a secret
		"123456:short", "mat_x", "format_mab_",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl", // a JWT is no secret of the panel's
		"https://example.com/blog/AbCdEf123456/post",        // the panel's sub path deeper in a path
		"https://example.com/AbCdEf1234567/",                // a longer first segment
		"AbCdEf123456/" + secure.Token(24),                  // no address
		key,                                                 // a node's key the panel does not pin
		strings.Repeat("секрет ", 50),
	} {
		if f := Scan(v, s); f != nil {
			t.Errorf("Scan(%.60q) = %+v, want nothing", v, f)
		}
	}
	if f := Scan(map[string]any{"days": json.Number("30"), "on": true, "none": nil, "rate": 1.5}, s); f != nil {
		t.Fatalf("scalars: %+v", f)
	}
}

// The panel's own secrets are found by their value where no shape would find them: the bot
// token inside the address of a Bot API call, a webhook secret and an API key of other lengths,
// a subscription's token on another host, a node's key. Without the secrets nothing is found,
// so the value is what found them.
func TestScanFindsThePanelsSecrets(t *testing.T) {
	bot, password, subPath := botToken(), "correct horse battery staple "+secure.Token(6), "AbCdEf123456"
	apiKey, webhook := apiKeyPrefix+secure.Token(48), webhookSecretPrefix+secure.Token(30)
	subToken, legacy, digits := secure.Token(24), "Short0Uuid0Long0x", "123456789012345678901234"
	key, pin := nodeKey(t)
	s := secrets(t, setting(keyBotToken, bot), setting(keyBackupPassword, password), setting(settings.KeySubPath, subPath),
		db.CredscanSecretsRow{Source: fromAPIKeys, Secret: secure.SHA256Hex(apiKey)},
		db.CredscanSecretsRow{Source: fromWebhooks, Secret: webhook},
		db.CredscanSecretsRow{Source: fromUsers, Secret: subToken},
		db.CredscanSecretsRow{Source: fromUsers, Secret: digits},
		db.CredscanSecretsRow{Source: fromLegacy, Secret: legacy},
		db.CredscanSecretsRow{Source: fromNodes, Secret: pin})
	_, botSecret, _ := strings.Cut(bot, ":")
	for _, c := range []struct {
		name   string
		value  any
		kind   Kind
		secret string
	}{
		{"bot token in a Bot API address", "https://api.telegram.org/bot" + bot + "/getMe", KindBotToken, bot},
		{"bot token's secret alone", botSecret, KindBotToken, botSecret},
		{"backup password", "пароль копии: " + password, KindBackupPassword, password},
		{"subscription link", "https://sub.example.com/" + subPath + "/" + secure.Token(24), KindSubscriptionLink, subPath},
		{"subscription link by IP", "https://203.0.113.7:8443/" + subPath + "?format=clash", KindSubscriptionLink, subPath},
		{"mini app on the subscriptions' path", "https://sub.example.com/" + subPath + "/tg", KindSubscriptionLink, subPath},
		{"api key of another length", apiKey, KindAPIKey, apiKey},
		{"webhook secret of another length", "secret=" + webhook, KindWebhookSecret, webhook},
		{"subscription token", subToken, KindSubscriptionToken, subToken},
		{"subscription token on another host", "ссылка: https://old.example.com/sub/" + subToken + ".", KindSubscriptionToken, subToken},
		{"subscription token as a number", json.Number(digits), KindSubscriptionToken, digits},
		{"imported subscription's token", legacy, KindSubscriptionToken, legacy},
		{"node key", "ключ ноды: " + key, KindNodeKey, key},
	} {
		wantKind(t, c.name, Scan(c.value, s), c.kind, c.secret)
		if f := Scan(c.value, PanelSecrets{}); f != nil {
			t.Errorf("%s without the panel's secrets: %+v", c.name, f)
		}
	}
}

// A secret of the settings too short to be one is not looked for: it would be found inside
// ordinary words. So is a subscriptions' path shorter than the installer's shortest.
func TestShortSettingsAreNotSecrets(t *testing.T) {
	s := secrets(t, setting(keyBotToken, "1:abc"), setting(keyBackupPassword, "password"), setting(settings.KeySubPath, "sub"))
	for _, v := range []string{"abc", "my password", "https://example.com/sub/" + secure.Token(24)} {
		if f := Scan(v, s); f != nil {
			t.Errorf("Scan(%q) = %+v", v, f)
		}
	}
}

// The path names where the credential is, as request locations are written; a key that is one
// is reported at its object, so the path never carries it. Keys go in their order, so the first
// finding of a value is always the same one.
func TestScanReportsWhere(t *testing.T) {
	apiKey := apiKeyPrefix + secure.Token(apiKeyLen)
	for _, c := range []struct {
		name  string
		value any
		path  string
	}{
		{"the value itself", apiKey, ""},
		{"nested object", map[string]any{"name": "shop", "smtp": map[string]any{"host": "smtp.example.com", "password": apiKey}}, "smtp.password"},
		{"array", map[string]any{"items": []any{"a", map[string]any{"token": apiKey}}}, "items[1].token"},
		{"array at the top", []any{"a", []any{"b", apiKey}}, "[1][1]"},
		{"a key", map[string]any{"cfg": map[string]any{apiKey: "on"}}, "cfg"},
		{"keys in order", map[string]any{"b": apiKey, "a": map[string]any{"z": apiKey}}, "a.z"},
		{"raw JSON", json.RawMessage(`{"a": [1, {"b": "` + apiKey + `"}]}`), "a[1].b"},
		{"raw text that is no JSON", json.RawMessage(`key=` + apiKey), ""},
		{"JSON with more after it", json.RawMessage(`{"a": 1} "` + apiKey + `"`), ""},
		{"bytes of text", []byte("key: " + apiKey), ""},
		{"a typed map", map[string]string{"k": apiKey}, "k"},
	} {
		f := Scan(c.value, PanelSecrets{})
		wantKind(t, c.name, f, KindAPIKey, apiKey)
		if f.Path != c.path {
			t.Errorf("%s: path %q, want %q", c.name, f.Path, c.path)
		}
	}
}

// A path is cut short: the keys are the value's own and may be long.
func TestScanCutsLongPaths(t *testing.T) {
	v := any(apiKeyPrefix + secure.Token(apiKeyLen))
	for i := range 20 {
		v = map[string]any{strings.Repeat("ключ", 10) + strconv.Itoa(i): v}
	}
	f := Scan(v, PanelSecrets{})
	if f == nil || len(f.Path) > maxPath+len("…") || !strings.HasSuffix(f.Path, "…") || !strings.HasPrefix(f.Path, "ключ") {
		t.Fatalf("finding %+v", f)
	}
}

// Past a limit the scan stops and says so, where it stopped: what lies past it would otherwise
// pass unchecked. Up to the limit nothing is said.
func TestScanLimits(t *testing.T) {
	long := map[string]any{"text": strings.Repeat("a", MaxString+1)}
	if f := Scan(long, PanelSecrets{}); f == nil || f.Kind != KindTooLarge || f.Path != "text" {
		t.Fatalf("long string: %+v", f)
	}
	if f := Scan(map[string]any{strings.Repeat("k", MaxString+1): 1}, PanelSecrets{}); f == nil || f.Kind != KindTooLarge || f.Path != "" {
		t.Fatalf("long key: %+v", f)
	}
	if f := Scan(strings.Repeat("a", MaxString), PanelSecrets{}); f != nil {
		t.Fatalf("string at the limit: %+v", f)
	}
	nodes := make([]any, MaxNodes) // and the array itself
	if f := Scan(nodes, PanelSecrets{}); f == nil || f.Kind != KindTooLarge || f.Path != "["+strconv.Itoa(MaxNodes-1)+"]" {
		t.Fatalf("nodes: %+v", f)
	}
	if f := Scan(nodes[1:], PanelSecrets{}); f != nil {
		t.Fatalf("nodes at the limit: %+v", f)
	}
}

// The words a value holds are looked up up to MaxLookups distinct ones; a word met again is not
// counted twice, and a blob such as an image in base64 is not taken apart into words at all.
func TestScanLimitsLookups(t *testing.T) {
	words := make([]any, MaxLookups+1)
	for i := range words {
		words[i] = fmt.Sprintf("word%012d", i)
	}
	if f := Scan(words, PanelSecrets{}); f == nil || f.Kind != KindTooLarge || f.Path != "["+strconv.Itoa(MaxLookups)+"]" {
		t.Fatalf("words: %+v", f)
	}
	if f := Scan(words[:MaxLookups], PanelSecrets{}); f != nil {
		t.Fatalf("words at the limit: %+v", f)
	}
	same := make([]any, 2*MaxLookups)
	for i := range same {
		same[i] = "the-same-long-word-again"
	}
	if f := Scan(same, PanelSecrets{}); f != nil {
		t.Fatalf("a word met again: %+v", f)
	}
	blob := make([]byte, 300<<10)
	for i := range blob {
		blob[i] = byte(i * 7919 % 251)
	}
	image := "data:image/png;base64," + base64.StdEncoding.EncodeToString(blob)
	if f := Scan(map[string]any{"logo": image, "again": image + "="}, PanelSecrets{}); f != nil {
		t.Fatalf("an image: %+v", f)
	}
}

// A long text is taken apart into words all the same: an export of users pasted whole holds the
// subscriptions' tokens of its last lines too. Only a blob of base64 is not.
func TestScanTakesLongTextApart(t *testing.T) {
	live := secure.Token(24)
	s := secrets(t, db.CredscanSecretsRow{Source: fromUsers, Secret: live})
	var csv strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&csv, "user%d;https://old.example.com/s/%s\n", i, secure.Token(24))
	}
	csv.WriteString("last;https://old.example.com/s/" + live + "\n")
	wantKind(t, "a long export", Scan(map[string]any{"import": csv.String()}, s), KindSubscriptionToken, live)
	blob := "data:image/png;base64," + strings.Repeat("iVBORw0KGgo"+live+"+/", 100)
	if f := Scan(blob, s); f != nil {
		t.Fatalf("a token inside a blob: %+v", f)
	}
}

// A key too long to be read whole into words is written into a path as "…": a blob in it was
// not compared with the panel's secrets, and a path must not carry one.
func TestScanLeavesLongKeysOutOfPaths(t *testing.T) {
	live := secure.Token(24)
	s := secrets(t, db.CredscanSecretsRow{Source: fromUsers, Secret: live})
	key := "/" + live + "/" + strings.Repeat("A", maxBlob)
	f := Scan(map[string]any{"cfg": map[string]any{key: map[string]any{"x": apiKeyPrefix + secure.Token(apiKeyLen)}}}, s)
	wantKind(t, "under a long key", f, KindAPIKey, live)
	if f.Path != "cfg.….x" {
		t.Fatalf("path %q", f.Path)
	}
}

// The subscriptions' path is looked for in time linear in the string: a request of a megabyte of
// "/<sub path>/" and no address does not keep the panel busy (whoever has a link knows the path).
func TestScanFindsSubLinksInLinearTime(t *testing.T) {
	const subPath = "AbCdEf123456"
	s := secrets(t, setting(settings.KeySubPath, subPath))
	segment := "/" + subPath + "/"
	str := strings.Repeat(segment, MaxString/len(segment))
	done := make(chan *Finding, 1)
	go func() { done <- Scan(str, s) }()
	select {
	case f := <-done:
		if f != nil {
			t.Fatalf("finding %+v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a megabyte of the subscriptions' path takes longer than 5 s")
	}
}

// Unguessable compares nothing an admin chose: a value an addon sent with the backups' password
// or the subscriptions' path in it passes, so that a refusal answers none of the addon's
// guesses. What is long and random is found as before, and s itself keeps every secret.
func TestUnguessableLeavesOutTheAdminsChoices(t *testing.T) {
	bot, password, subPath, token := botToken(), "correct horse battery staple", "AbCdEf123456", secure.Token(24)
	s := secrets(t, setting(keyBotToken, bot), setting(keyBackupPassword, password), setting(settings.KeySubPath, subPath),
		db.CredscanSecretsRow{Source: fromUsers, Secret: token},
		setting(settings.KeyLegacySubKind, string(panelimport.Marzban)), setting(settings.KeyLegacySubSecret, legacySecret))
	u := s.Unguessable()
	for _, v := range []string{"guesses: " + password, "https://203.0.113.7/" + subPath + "/"} {
		if f := Scan(v, u); f != nil {
			t.Errorf("Scan(%q) = %+v, want nothing", v, f)
		}
		if f := Scan(v, s); f == nil {
			t.Errorf("Scan(%q) with every secret found nothing", v)
		}
	}
	_, botSecret, _ := strings.Cut(bot, ":")
	wantKind(t, "the bot's token", Scan(botSecret, u), KindBotToken, botSecret)
	wantKind(t, "a subscription's token", Scan("https://203.0.113.7/"+subPath+"/"+token, u), KindSubscriptionToken, token)
	wantKind(t, "a link an old panel signed", Scan(marzbanToken, u), KindSubscriptionToken, marzbanToken)
}

// The secrets of the settings are compared without the spaces around them: a password saved
// with them is pasted without as often.
func TestScanTrimsTheSettingsSecrets(t *testing.T) {
	bot := botToken()
	s := secrets(t, setting(keyBotToken, bot+"\n"), setting(keyBackupPassword, "  correct horse battery staple  "))
	_, botSecret, _ := strings.Cut(bot, ":")
	wantKind(t, "password", Scan("correct horse battery staple", s), KindBackupPassword, "")
	wantKind(t, "bot token", Scan("https://api.telegram.org/bot"+bot+"/getMe", s), KindBotToken, botSecret)
}

// The secrets never show in print or in a log line.
func TestPanelSecretsDoNotPrint(t *testing.T) {
	bot, password := botToken(), "correct horse battery staple"
	s := secrets(t, setting(keyBotToken, bot), setting(keyBackupPassword, password))
	_, botSecret, _ := strings.Cut(bot, ":")
	out := fmt.Sprintf("%v %+v %#v %s", s, s, s, s)
	if strings.Contains(out, botSecret) || strings.Contains(out, password) {
		t.Fatalf("printed: %s", out)
	}
}

// A row of no known source, or a setting that holds no string, is an error that does not quote
// the value.
func TestSecretsOfRefusesWhatItDoesNotKnow(t *testing.T) {
	if _, err := secretsOf([]db.CredscanSecretsRow{{Source: "admins", Secret: "x"}}); err == nil {
		t.Fatal("a row of an unknown source was taken")
	}
	_, err := secretsOf([]db.CredscanSecretsRow{{Source: fromSettings, Name: keyBotToken, Secret: `{"t": "s3cr3t-value"}`}})
	if err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("err = %v", err)
	}
}
