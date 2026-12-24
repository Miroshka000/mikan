package api

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/tgate"
)

// The defences of spec §15 that hold only where parts of the panel meet, each tried at every one of them.
// Those of the whole panel are in internal/panel/app/addon_threats_cross_test.go; testdata/addon_threats.tsv
// tells which test holds which.

const brokenInTwo = "broken into two lines"

// writtenCredential are the ways a value may be written in a string of JSON, each a literal.
func writtenCredential(t *testing.T, value string) map[string]string {
	t.Helper()
	literal := func(s string) string {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	each := func(format string) string {
		var b strings.Builder
		for _, c := range []byte(value) {
			fmt.Fprintf(&b, format, c)
		}
		return b.String()
	}
	half := len(value) / 2
	return map[string]string{
		"as it is":                literal(value),
		"in a sentence":           literal("ключ: " + value + ", запиши"),
		"in an address":           literal("https://api.example.com/hook?key=" + value),
		"by JSON's own escapes":   `"` + each(`\u%04x`) + `"`,
		"percent-encoded":         literal(each("%%%02X")),
		"by the escapes of HTML":  literal(each("&#%d;")),
		"in a document of JSON":   literal(`{"key": ` + literal(value) + `}`),
		"in base64":               literal(base64.StdEncoding.EncodeToString([]byte(value))),
		"in base64 of an address": literal("https://api.example.com/?c=" + base64.RawURLEncoding.EncodeToString([]byte("k="+value))),
		"in hex":                  literal(hex.EncodeToString([]byte(value))),
		brokenInTwo:               literal(value[:half] + "\r\n" + value[half:]),
	}
}

// Whatever way a credential of the panel's could reach an addon by the admin's hand or by its page, it is
// refused on each of them alike, in every way it may be written (§10.5): a setting, a secret and a call of
// ui.rpc. Neither the answer nor the log nor the journal has it, and the addon hears of nothing.
func TestCredentialsReachNoAddonByAnyEntrance(t *testing.T) {
	t.Parallel()
	w := newOwnerWorld(t)
	m := pagesManifest(nil)
	m["settings"] = json.RawMessage(`{"type": "object", "properties": {"text": {"type": "string", "title": {"en": "Text"}}}}`)
	m["secrets"] = json.RawMessage(`{"token": {"title": {"en": "Token"}, "delivery": "value"}}`)
	w.localManifest(m)
	w.manifestBundle(bundleSum(pagesArchive(t)))
	w.addUser("anna")
	const subToken = "a subscription's token"
	bot := "123456789:" + strings.Repeat("Ab3_-", 7)
	w.saveSetting(tgate.KeyToken, bot)
	made := w.admin(http.MethodPost, "/api/v1/api-keys", w.credentials(`, "name": "k", "scope": "full"`))
	credentials := map[string]string{"the bot's token": bot, "an API key": decoded[struct{ Key string }](t, made).Key, subToken: w.text(`SELECT sub_token FROM users`)}
	items := w.pollInteractive(t.Context()) // an addon that takes no work gets no call looked through
	entrances := map[string]func(literal string) addonAnswer{
		"a setting": func(literal string) addonAnswer { return w.save(0, `{"text": `+literal+`}`, "") },
		"a secret":  func(literal string) addonAnswer { return w.save(0, `{}`, `, "secrets": {"token": `+literal+`}`) },
		"ui.rpc": func(literal string) addonAnswer {
			return w.asAdmin(http.MethodPost, v3CallPath, `{"method": "x", "params": {"text": `+literal+`}, "lang": "ru"}`)
		},
	}
	for name, value := range credentials {
		if value == "" {
			t.Fatalf("the panel has no %s", name)
		}
		for form, literal := range writtenCredential(t, value) {
			if form == brokenInTwo && name == subToken {
				continue // each two lines of any text would make a word to look up
			}
			for entrance, enter := range entrances {
				what := name + " " + form + " in " + entrance
				got := enter(literal)
				expect(t, what, got, http.StatusForbidden, "admin_credential_refused")
				if strings.Contains(got.body, value) || strings.Contains(got.body, strings.Trim(literal, `"`)) {
					t.Errorf("%s: the refusal repeats it: %s", what, got.body)
				}
			}
		}
		w.wantUntold(name, value)
	}
	if w.reviewer.offered != 0 || w.count(`SELECT (SELECT count(*) FROM addon_settings_v3) + (SELECT count(*) FROM addon_secrets)`) != 0 {
		t.Error("the addon has heard of a save, or something is kept")
	}
	select {
	case item := <-items:
		t.Errorf("the addon has a call: %s", item.Body)
	default:
	}
}

// wantUntold fails when value, as it is or encoded, is in the log or in the journal.
func (w *v3World) wantUntold(name, value string) {
	w.t.Helper()
	for _, form := range []string{value, base64.StdEncoding.EncodeToString([]byte(value)), hex.EncodeToString([]byte(value))} {
		if strings.Contains(w.log.String(), form) {
			w.t.Errorf("the log has %s", name)
		}
		if w.count(`SELECT count(*) FROM audit_log a WHERE strpos(a::TEXT, $1) > 0`, form) != 0 {
			w.t.Errorf("the journal has %s", name)
		}
	}
}

// installationNames are the names an operation may tell an installation by.
var installationNames = []string{"iid", "addon", "install", "installation", "addon_id", "holder", "holder_iid"}

// An addon tells the panel nowhere which installation it is or whose data it wants: its token does. So no
// operation open to addons takes the name of an installation, in the path, the query, a header or the body,
// and those that do are refused to an addon for its own name as for another's (§9.1, §15).
func TestInstallationIsTheTokensWordAlone(t *testing.T) {
	t.Parallel()
	w := newV3World(t)
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/' || iid, tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
	w.grant(widestGrant(spec.TierOfficial), nil)
	ops, named, before := operationsOf(w.panel), 0, w.handled.Load()
	for _, id := range slices.Sorted(maps.Keys(ops)) {
		mark := mustMark(t, id)
		if mark.Never == "" {
			for _, name := range namesTaken(w.panel, ops[id]) {
				if slices.Contains(installationNames, name) {
					t.Errorf("%s is open to addons and takes %q", id, name)
				}
			}
			continue
		}
		if !strings.Contains(mark.Path, "{iid}") {
			continue
		}
		named++
		for _, iid := range []string{v3IID, "another"} {
			expect(t, id+" of "+iid, w.addon(mark.Method, at(strings.Replace(mark.Path, "{iid}", iid, 1), 1), ""), http.StatusForbidden, "scope_never")
		}
	}
	if ran := w.handled.Load() - before; ran != 0 || named == 0 {
		t.Errorf("%d operations of an installation refused, %d handlers ran", named, ran)
	}
}

// namesTaken are the names of all op reads of a request: its parameters and the members of its body, at
// any depth.
func namesTaken(panel huma.API, op *huma.Operation) []string {
	var names []string
	for _, p := range op.Parameters {
		names = append(names, p.Name)
	}
	schemas, seen := panel.OpenAPI().Components.Schemas, map[string]bool{}
	var read func(s *huma.Schema)
	read = func(s *huma.Schema) {
		if s == nil || seen[s.Ref] {
			return
		}
		if s.Ref != "" {
			seen[s.Ref] = true
			s = schemas.SchemaFromRef(s.Ref)
		}
		for name, property := range s.Properties {
			names = append(names, name)
			read(property)
		}
		read(s.Items)
		if values, ok := s.AdditionalProperties.(*huma.Schema); ok {
			read(values)
		}
	}
	read(jsonBodySchema(op))
	return names
}

// However many sessions an installation opens, they share one allowance of a second, and the handshakes
// that open them are counted in it as well (§4.6): a new session brings no more calls, and the third pushes
// out the first.
func TestTenSessionsShareOneRate(t *testing.T) {
	t.Parallel()
	w := newV3World(t)
	w.localManifest(toolManifest())
	const sessions = 10
	tokens := []string{w.token}
	open := func() {
		t.Helper()
		got := w.still(http.MethodPost, sessionPath, sessionBody, "Authorization", v3auth.BootstrapScheme+v3Bootstrap(1))
		expect(t, fmt.Sprintf("session %d", len(tokens)+1), got, http.StatusOK, "")
		w.token = decoded[struct{ Token string }](t, got).Token
		tokens = append(tokens, w.token)
	}
	reads := func(token string) addonAnswer {
		w.token = token
		return w.still(http.MethodGet, ownSettings, "")
	}
	for len(tokens) < sessions-v3auth.SessionsPerMinute { // which is all a minute takes
		open()
	}
	w.clock.Add(int64(time.Minute / time.Second))
	counted := 0
	for len(tokens) < sessions { // all in one second, each in use at once
		open()
		expect(t, "a call of the new session", reads(w.token), http.StatusOK, "")
		counted += 2
	}
	live := tokens[sessions-v3auth.LiveAccessPerEpoch:]
	for ; counted < v3auth.CallRates().RPS; counted++ {
		expect(t, "within the rate", reads(live[counted%len(live)]), http.StatusOK, "")
	}
	for _, token := range live {
		expect(t, "past the rate", reads(token), http.StatusTooManyRequests, "rate_limited")
	}
	w.clock.Add(1)
	for i, token := range tokens {
		if i < sessions-len(live) {
			expect(t, fmt.Sprintf("session %d, pushed out", i+1), reads(token), http.StatusUnauthorized, "unauthorized")
		} else {
			expect(t, fmt.Sprintf("session %d", i+1), reads(token), http.StatusOK, "")
		}
	}
}
