package credscan_test

import (
	"bytes"
	"context"
	"crypto/x509"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/nodetls"
	"mikan/internal/panel/addons/addonkv"
	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/panelimport"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/subpage"
	"mikan/internal/panel/tgate"
	"mikan/internal/panel/tgbackup"
	"mikan/internal/panel/webhooks"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func exec(t *testing.T, st *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := st.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// The old panel's secret and a link it signed, from panelimport's tests (tokens_test.go):
// Marzban's own code made the token with the secret.
const (
	marzbanSecret = "s3cr3t-key-from-jwt-table"
	marzbanToken  = "aXZhbl9wZXRyb3YsMTc1OTQwMDAwMAUGNuNGBJks"
)

// panelSecrets are one secret of each kind a panel keeps. The API key and the webhook secret
// are of lengths no shape knows: what finds them is the query.
type panelSecrets struct {
	bot, password, subPath, apiKey, webhook, subToken, legacy, signedName, nodeKey string
}

// seed keeps them where the panel does: the settings under their owners' names, the tables.
func seed(t *testing.T, st *store.Store) panelSecrets {
	t.Helper()
	nodeKey, pin := newNodeKey(t)
	p := panelSecrets{
		bot: "7123456789:AAH" + secure.Token(32), password: "correct horse battery staple " + secure.Token(6),
		subPath: secure.Token(12), apiKey: "mk_" + secure.Token(48), webhook: "whsec_" + secure.Token(30),
		subToken: secure.Token(24), legacy: "Short0Uuid0Long0" + secure.Token(4), signedName: "subscriber-" + secure.Token(8),
		nodeKey: nodeKey,
	}
	set := settings.New(st.Q)
	for key, value := range map[string]string{
		tgate.KeyToken: p.bot, tgbackup.KeyPassword: p.password, settings.KeySubPath: p.subPath,
		settings.KeyLegacySubKind: string(panelimport.Marzban), settings.KeyLegacySubSecret: marzbanSecret,
	} {
		if err := settings.Set(context.Background(), set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'root', 'x', 1)`)
	exec(t, st, `INSERT INTO api_keys (admin_id, name, prefix, hash, scope, created_at) VALUES (1, 'crm', $1, $2, 'full', 1)`,
		p.apiKey[:10], secure.SHA256Hex(p.apiKey))
	exec(t, st, `INSERT INTO webhook_endpoints (name, url, secret, created_at, secret_at) VALUES ('crm', 'https://crm.example.com/hook', $1, 1, 1)`, p.webhook)
	exec(t, st, `INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (41, 'u', $1, 1, 1, 1)`, p.subToken)
	exec(t, st, `INSERT INTO legacy_sub_tokens (token, user_id, source) VALUES ($1, 41, 'remnawave'), ('name:' || $2, 41, 'marzban')`, p.legacy, p.signedName)
	exec(t, st, `INSERT INTO nodes (name, address, cert_sha256, created_at, updated_at) VALUES ('nl', '203.0.113.7:2096', $1, 1, 1)`, pin)
	return p
}

// Each secret of the panel is read where the panel keeps it and found in a value, by the
// one query and the settings' names of their owners; the same shapes that are none of the
// panel's are not.
func TestLoadSecretsFindsEachLiveSecret(t *testing.T) {
	st := openStore(t)
	p := seed(t, st)
	other, _ := newNodeKey(t) // no node of the panel's has its certificate
	for _, c := range []struct {
		name  string
		value any
		kind  credscan.Kind
	}{
		{"bot token in a Bot API address", "https://api.telegram.org/bot" + p.bot + "/getMe", credscan.KindBotToken},
		{"backup password", map[string]any{"note": "пароль копии: " + p.password}, credscan.KindBackupPassword},
		{"subscription link", "https://203.0.113.7:8443/" + p.subPath + "/" + secure.Token(24), credscan.KindSubscriptionLink},
		{"api key", map[string]any{"panel": map[string]any{"key": p.apiKey}}, credscan.KindAPIKey},
		{"webhook secret", []any{"x", "secret=" + p.webhook}, credscan.KindWebhookSecret},
		{"subscription token", "ссылка: https://old.example.com/sub/" + p.subToken, credscan.KindSubscriptionToken},
		{"imported subscription's token", p.legacy, credscan.KindSubscriptionToken},
		{"a link the old panel signed", "https://old.example.com/sub/" + marzbanToken + "/clash", credscan.KindSubscriptionToken},
		{"node key", map[string]any{"join": p.nodeKey}, credscan.KindNodeKey},
		{"a bot's address of another bot", "https://api.telegram.org/bot7123456789:AAH" + secure.Token(32) + "/getMe", ""},
		{"an API key of no one", "mk_" + secure.Token(48), ""},
		{"a webhook secret of no one", "whsec_" + secure.Token(30), ""},
		{"a token of no one", secure.Token(24), ""},
		// The key a signed imported link is filed under ("name:…") is no token of a link.
		{"the name in a signed imported link", p.signedName, ""},
		{"a link signed with another secret", "https://old.example.com/sub/aXZhbl9wZXRyb3YsMTc1OTQwMDAwMAAAAAAAAAAA", ""},
		{"a node key of another panel", other, ""},
		{"a path of another site", "https://example.com/" + secure.Token(12) + "/x", ""},
	} {
		s, err := credscan.LoadSecrets(context.Background(), st.Q, c.value)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		f := credscan.Scan(c.value, s)
		if c.kind == "" && f != nil || c.kind != "" && (f == nil || f.Kind != c.kind) {
			t.Errorf("%s: finding %+v, want %q", c.name, f, c.kind)
		}
	}
}

// newNodeKey is the join key of a node of its own certificate (nodetls.Key) and the
// certificate's pin.
func newNodeKey(t *testing.T) (key, pin string) {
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

// What LoadSecrets reads for the bytes of a value and for the name of its key is all that Redact and
// RedactKey ask of it: each secret goes out of both, a name stays one of an addon's store
// (addonkv.ValidKey), and secrets loaded for what is left find nothing in it.
func TestRedactTakesOutEachLiveSecret(t *testing.T) {
	st := openStore(t)
	p := seed(t, st)
	ctx := context.Background()
	for name, secret := range map[string]string{
		"bot token": p.bot, "backup password": p.password, "subscription link": "https://203.0.113.7:8443/" + p.subPath + "/" + p.subToken,
		"api key": p.apiKey, "webhook secret": p.webhook, "subscription token": p.subToken, "imported token": p.legacy,
		"signed link": "https://old.example.com/sub/" + marzbanToken, "node key": p.nodeKey,
	} {
		key := "cache:" + secret + ":v1"
		value := fmt.Appendf(nil, `{"note":"до\n%s после","n":12345678901234567890,"id":"550e8400-e29b-41d4-a716-446655440000"}`, secret)
		s, err := credscan.LoadSecrets(ctx, st.Q, value, key)
		if err != nil {
			t.Fatal(err)
		}
		clean, removed := credscan.Redact(value, s)
		if len(removed) != 1 || removed[0].Kind == credscan.KindTooLarge || bytes.Contains(clean, []byte(secret)) || !bytes.Contains(clean, []byte("после\",\"n\":12345678901234567890,\"id\":\"550e")) {
			t.Errorf("%s: left %s, removed %+v", name, clean, removed)
		}
		if f := loadAndScan(t, st, clean); f != nil {
			t.Errorf("%s: %+v in what is left", name, f)
		}
		if !addonkv.ValidKey(key) {
			continue // no name of a key could hold it
		}
		left, removed := credscan.RedactKey(key, s)
		// An address goes to its end, and no character a key may have ends one.
		restStays := strings.HasSuffix(left, ":v1") || len(removed) == 1 && removed[0].Kind == credscan.KindSubscriptionLink
		if len(removed) != 1 || removed[0].Kind == credscan.KindTooLarge || !addonkv.ValidKey(left) || !strings.HasPrefix(left, "cache:") || !restStays {
			t.Errorf("%s: key %q, removed %+v", name, left, removed)
		}
		if f := loadAndScan(t, st, left); f != nil {
			t.Errorf("%s: %+v in the key left", name, f)
		}
	}
}

// One load reads every secret of every value in one statement, however many words they hold:
// no query per word, per table or per value.
func TestLoadSecretsIsOneQuery(t *testing.T) {
	st := openStore(t)
	p := seed(t, st)
	var mu sync.Mutex
	var statements []string
	traced, err := storetest.WithFault(context.Background(), st, func(query string) error {
		mu.Lock()
		defer mu.Unlock()
		statements = append(statements, query)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { traced.Close() })
	values := []any{
		map[string]any{"a": p.subToken, "b": []any{p.webhook, p.nodeKey, p.apiKey}, "c": p.bot},
		"words of a text: " + strings.Repeat(secure.Token(20)+" ", 50),
	}
	s, err := credscan.LoadSecrets(context.Background(), traced.Q, values...)
	if err != nil {
		t.Fatal(err)
	}
	if len(statements) != 1 || !strings.HasPrefix(statements[0], "-- name: CredscanSecrets ") {
		t.Fatalf("statements: %d, %.60q", len(statements), statements)
	}
	if f := credscan.Scan(values[0], s); f == nil || f.Kind != credscan.KindSubscriptionToken || f.Path != "a" {
		t.Fatalf("finding %+v", f)
	}
}

// Secrets loaded for several values are found in each of them: a sweep over many values (the
// data of addons at the move to v3) loads once for a batch of them.
func TestLoadSecretsOfSeveralValues(t *testing.T) {
	st := openStore(t)
	p := seed(t, st)
	values := []any{map[string]any{"token": p.subToken}, []any{p.legacy}, "plain text"}
	s, err := credscan.LoadSecrets(context.Background(), st.Q, values...)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []credscan.Kind{credscan.KindSubscriptionToken, credscan.KindSubscriptionToken, ""} {
		f := credscan.Scan(values[i], s)
		if want == "" && f != nil || want != "" && (f == nil || f.Kind != want) {
			t.Errorf("value %d: %+v, want %q", i, f, want)
		}
	}
}

// Load reads as far as Scan checks: the last word within MaxLookups is read and found, and the
// scan of a value past them stops there rather than passing what the load did not read.
func TestLoadSecretsReadsAsFarAsScanChecks(t *testing.T) {
	st := openStore(t)
	p := seed(t, st)
	words := make([]any, credscan.MaxLookups)
	for i := range words {
		words[i] = fmt.Sprintf("word%012d", i)
	}
	words[len(words)-1] = p.subToken
	s, err := credscan.LoadSecrets(context.Background(), st.Q, words)
	if err != nil {
		t.Fatal(err)
	}
	if f := credscan.Scan(words, s); f == nil || f.Kind != credscan.KindSubscriptionToken {
		t.Fatalf("last word within the limit: %+v", f)
	}
	past := append([]any{"word-past-the-limit"}, words...)
	if s, err = credscan.LoadSecrets(context.Background(), st.Q, past); err != nil {
		t.Fatal(err)
	}
	if f := credscan.Scan(past, s); f == nil || f.Kind != credscan.KindTooLarge || f.Path != "["+strconv.Itoa(credscan.MaxLookups)+"]" {
		t.Fatalf("past the limit: %+v", f)
	}
}

// The subscription page's links that add a subscription to an app carry its address
// percent-encoded ({url_enc}): with the live subscriptions' path and token, each built-in
// app's link is found as the address itself is, and an old address of the token too.
func TestLoadSecretsFindsEncodedSubscriptionLinks(t *testing.T) {
	st := openStore(t)
	p := seed(t, st)
	presets := subpage.Presets()
	var links []string
	for _, app := range slices.Concat(presets.IOS, presets.Android, presets.Windows, presets.MacOS, presets.Linux) {
		if strings.Contains(app.Link, subpage.LinkURLEnc) && !slices.Contains(links, app.Link) {
			links = append(links, app.Link)
		}
	}
	if len(links) == 0 {
		t.Fatal("no built-in app's link takes the address percent-encoded")
	}
	address := "https://panel.example.com:8443/" + p.subPath + "/" + p.subToken
	for _, link := range links {
		deep := strings.NewReplacer(subpage.LinkURLEnc, url.QueryEscape(address), subpage.LinkName, url.QueryEscape("Мой VPN")).Replace(link)
		if f := loadAndScan(t, st, deep); f == nil || f.Kind != credscan.KindSubscriptionLink {
			t.Errorf("%s: finding %+v", link, f)
		}
	}
	old := "clash://install-config?url=" + url.QueryEscape("https://old.example.com/sub/"+p.subToken)
	if f := loadAndScan(t, st, old); f == nil || f.Kind != credscan.KindSubscriptionToken {
		t.Errorf("an old address: finding %+v", f)
	}
}

// loadAndScan loads the panel's secrets for v and scans it with them.
func loadAndScan(t *testing.T, st *store.Store, v any) *credscan.Finding {
	t.Helper()
	s, err := credscan.LoadSecrets(context.Background(), st.Q, v)
	if err != nil {
		t.Fatal(err)
	}
	return credscan.Scan(v, s)
}

// Secrets loaded for a whole value know nothing of a word the load stopped short of: a part
// scanned on its own is refused as too large, as the whole is, rather than passed. So is a
// value they were never loaded for; one within the load passes.
func TestScanRefusesWhatTheLoadDidNotRead(t *testing.T) {
	st := openStore(t)
	p := seed(t, st)
	notes := make([]any, credscan.MaxLookups)
	for i := range notes {
		notes[i] = fmt.Sprintf("word%012d", i)
	}
	form := map[string]any{"a_notes": notes, "b_link": "https://old.example.com/sub/" + p.subToken}
	s, err := credscan.LoadSecrets(context.Background(), st.Q, form)
	if err != nil {
		t.Fatal(err)
	}
	if f := credscan.Scan(form, s); f == nil || f.Kind != credscan.KindTooLarge || f.Path != "b_link" {
		t.Fatalf("the whole: %+v", f)
	}
	for name, v := range map[string]any{"the part past the load": form["b_link"], "another value": "ссылка: " + secure.Token(24)} {
		if f := credscan.Scan(v, s); f == nil || f.Kind != credscan.KindTooLarge {
			t.Errorf("%s: finding %+v, want %s", name, f, credscan.KindTooLarge)
		}
	}
	if f := credscan.Scan(form["a_notes"], s); f != nil {
		t.Fatalf("the part the load read: %+v", f)
	}
}

// A sweep over many values asks about their words in statements of MaxLookups words, never in
// one of them all, and finds a secret whichever statement read it.
func TestLoadSecretsAsksInBatches(t *testing.T) {
	st := openStore(t)
	p := seed(t, st)
	var mu sync.Mutex
	statements := 0
	traced, err := storetest.WithFault(context.Background(), st, func(string) error {
		mu.Lock()
		defer mu.Unlock()
		statements++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { traced.Close() })
	const perValue = 8000
	values := make([]any, 3)
	for v := range values {
		words := make([]any, perValue)
		for i := range words {
			words[i] = fmt.Sprintf("value%d-word%08d", v, i)
		}
		values[v] = words
	}
	values[2].([]any)[perValue-1] = p.subToken
	s, err := credscan.LoadSecrets(context.Background(), traced.Q, values...)
	if err != nil {
		t.Fatal(err)
	}
	if want := (len(values)*perValue + credscan.MaxLookups - 1) / credscan.MaxLookups; statements != want {
		t.Fatalf("%d statements, want %d", statements, want)
	}
	if f := credscan.Scan(values[2], s); f == nil || f.Kind != credscan.KindSubscriptionToken {
		t.Fatalf("finding %+v", f)
	}
}

// A setting that holds no string is the panel's broken state, not a value to pass: the error
// names the setting and not what it holds.
func TestLoadSecretsRefusesASettingThatIsNoString(t *testing.T) {
	st := openStore(t)
	exec(t, st, `INSERT INTO settings (key, value) VALUES ($1, '{"t": "s3cr3t-value"}')`, tgate.KeyToken)
	_, err := credscan.LoadSecrets(context.Background(), st.Q, "x")
	if err == nil || !strings.Contains(err.Error(), tgate.KeyToken) || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("err = %v", err)
	}
}

// users and legacy_sub_tokens grow with the panel, api_keys is looked up by hash: the query's
// arms over them are answered by their unique indexes, not by reading the tables.
func TestCredscanSecretsSearchesByIndex(t *testing.T) {
	st := openStore(t)
	raw, err := os.ReadFile("../../store/queries/addons_v3_credscan.sql")
	if err != nil {
		t.Fatal(err)
	}
	query := strings.TrimSpace(string(raw))
	for i, arg := range []string{"setting_keys", "hashes", "words", "pins"} {
		query = strings.ReplaceAll(query, "sqlc.arg("+arg+")", "$"+strconv.Itoa(i+1))
	}
	ctx := context.Background()
	conn, err := st.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range []string{"SET enable_seqscan = off", "PREPARE credscan AS " + strings.TrimSuffix(query, ";")} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%.40s: %v", q, err)
		}
	}
	rows, err := conn.QueryContext(ctx, `EXPLAIN EXECUTE credscan('{tg_token}', '{a}', '{b,c}', '{d}')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(plan, "\n")
	for _, index := range []string{"users_sub_token_key", "legacy_sub_tokens_pkey", "api_keys_hash_key", "settings_pkey"} {
		if !strings.Contains(text, index) {
			t.Errorf("no search by %s:\n%s", index, text)
		}
	}
}

// The shapes know the secrets the panel mints: a webhook's secret is one, wherever its
// length is kept.
func TestScanKnowsAMintedWebhookSecret(t *testing.T) {
	if f := credscan.Scan(webhooks.NewSecret(), credscan.PanelSecrets{}); f == nil || f.Kind != credscan.KindWebhookSecret {
		t.Fatalf("finding %+v", f)
	}
}
