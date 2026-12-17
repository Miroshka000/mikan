package credscan

import (
	"encoding/json"
	"net/netip"
	"net/url"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// A credential in an address that sits in another one is percent-encoded: a string is read
// again with its %XX decoded, so that "%3Dmk_…" is the key after "=" it is, and an escape of an
// escape is read too. What decodes to nothing of the kind passes.
func TestScanDecodesPercentEncoding(t *testing.T) {
	apiKey := apiKeyPrefix + secure.Token(apiKeyLen)
	access := v3auth.AccessPrefix + addonSecret()
	webhook := webhookSecretPrefix + secure.Token(webhookSecretLen)
	for _, c := range []struct {
		name, value string
		kind        Kind
	}{
		{"api key after %3D", "cfg=secret%3D" + apiKey, KindAPIKey},
		{"an address in a query", "https://hooks.example.com/forward?target=" + url.QueryEscape("https://panel.example.com/api/v1/users?key="+apiKey), KindAPIKey},
		{"access token after %2F", "x%2F" + access, KindAddonToken},
		{"escapes in lower case", "a%3d" + webhook + "%26b%3d1", KindWebhookSecret},
		{"a bot token's colon encoded", "token=7123456789%3AAAH" + secure.Token(32), KindBotToken},
		{"api key right before an escape", apiKey + "%41", KindAPIKey},
		{"a letter of the key encoded", apiKeyPrefix + "%41" + secure.Token(apiKeyLen-1), KindAPIKey},
		{"a letter of the key encoded twice", "%256D" + apiKeyPrefix[1:] + secure.Token(apiKeyLen), KindAPIKey},
	} {
		wantKind(t, c.name, Scan(c.value, PanelSecrets{}), c.kind, "")
	}
	for _, v := range []string{
		"https%3A%2F%2Fexample.com%2Fcatalog%3Fpage%3D2", "100%", "50% off", "%zz", "%", "a%2",
		"%E2%9C%93 готово", "100%25", "%2525%2541",
	} {
		if f := Scan(v, PanelSecrets{}); f != nil {
			t.Errorf("Scan(%q) = %+v, want nothing", v, f)
		}
	}
}

// The subscription page's link that adds a subscription to an app carries its address
// percent-encoded (subpage {url_enc}), and a link that shares it on carries it encoded twice.
// An object's key may hold one too: it is reported at its object, so that the path never
// carries the token.
func TestScanFindsEncodedSubscriptionLinks(t *testing.T) {
	const subPath = "AbCdEf123456"
	token := secure.Token(24)
	s := secrets(t, setting(settings.KeySubPath, subPath), db.CredscanSecretsRow{Source: fromUsers, Secret: token})
	deep := "clash://install-config?url=" + url.QueryEscape("https://panel.example.com:8443/"+subPath+"/"+token) + "&name=VPN"
	wantKind(t, "an app's link", Scan(deep, s), KindSubscriptionLink, token)
	wantKind(t, "an app's link shared on", Scan("https://t.me/share/url?url="+url.QueryEscape(deep), s), KindSubscriptionLink, token)
	if f := Scan(deep, PanelSecrets{}); f != nil {
		t.Fatalf("an app's link without the panel's secrets: %+v", f)
	}
	key := url.QueryEscape("https://old.example.com/sub/" + token)
	f := Scan(map[string]any{"cfg": map[string]any{key: "on"}}, s)
	wantKind(t, "an encoded link as a key", f, KindSubscriptionToken, token)
	if f.Path != "cfg" {
		t.Fatalf("path %q, want cfg", f.Path)
	}
}

// namedBytes is bytes of a type of their own.
type namedBytes []byte

// stamp writes its own JSON, as time.Time does.
type stamp struct{ text string }

func (s stamp) MarshalJSON() ([]byte, error) { return json.Marshal(s.text) }

// Bytes are read as text wherever a Go value holds them: as JSON they would be base64, which an
// addon decodes as easily as it reads text. A value that writes its own JSON is read as that
// JSON, as an addon would get it.
func TestScanReadsGoValues(t *testing.T) {
	apiKey := apiKeyPrefix + secure.Token(apiKeyLen)
	text := "key: " + apiKey
	var array [64]byte
	copy(array[:], text)
	for _, c := range []struct {
		name  string
		value any
		path  string
	}{
		{"bytes in a typed map", map[string][]byte{"b": []byte(text)}, "b"},
		{"bytes in a typed slice", [][]byte{[]byte("x"), []byte(apiKey)}, "[1]"},
		{"bytes of a named type", namedBytes(text), ""},
		{"an array of bytes", array, ""},
		{"a pointer to a string", &text, ""},
		{"raw values by name", map[string]json.RawMessage{"k": json.RawMessage(`"` + apiKey + `"`)}, "k"},
		{"a map keyed by numbers", map[int]string{7: apiKey}, "7"},
		{"a map keyed by what writes itself as text", map[netip.Addr]string{netip.MustParseAddr("192.0.2.1"): apiKey}, "192.0.2.1"},
		{"a value that writes its own JSON", map[string]any{"at": stamp{text}}, "at"},
	} {
		f := Scan(c.value, PanelSecrets{})
		wantKind(t, c.name, f, KindAPIKey, apiKey)
		if f.Path != c.path {
			t.Errorf("%s: path %q, want %q", c.name, f.Path, c.path)
		}
	}
	if f := Scan(map[string]any{"at": time.Now(), "n": []int{1, 2}, "p": (*string)(nil), "m": map[string]bool{"on": true}}, PanelSecrets{}); f != nil {
		t.Fatalf("ordinary Go values: %+v", f)
	}
}

// A struct is refused whatever it holds: which of its fields reach an addon, and how, is its
// owner's to say. A row of an addon's data is scanned by its value.
func TestScanRefusesStructs(t *testing.T) {
	apiKey := apiKeyPrefix + secure.Token(apiKeyLen)
	row := db.AddonKv{AddonID: "subs-bot", Key: "panel_key", Value: []byte(apiKey)}
	for name, v := range map[string]any{
		"a row": row, "a pointer to a row": &row, "rows": []db.AddonKv{row}, "an empty struct": struct{}{},
		"a channel": make(chan int), "a function": func() {},
	} {
		if f := Scan(v, PanelSecrets{}); f == nil || f.Kind != KindTooLarge {
			t.Errorf("%s: finding %+v, want %s", name, f, KindTooLarge)
		}
	}
	wantKind(t, "the row's value", Scan(row.Value, PanelSecrets{}), KindAPIKey, apiKey)
}
