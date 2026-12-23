package api

import (
	"context"
	stdhmac "crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/dnstest"
	"mikan/internal/egress"
	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/netfetch"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3settings"
)

const (
	fetchPath     = "/api/v1/addon/net/fetch"
	secretsPath   = "/api/v1/addon/secrets/"
	fetchHost     = "api.example.com" // httptest's certificate has *.example.com
	fetchOther    = "other.example.com"
	socketValue   = "wss_a-value-it-reads"
	fetchDayLimit = 8 << 20
)

// fetchWorld is the panel with an addon that goes to two hosts, both the server of the test: its secret
// token goes to the first alone, by reference, and socket it reads.
type fetchWorld struct {
	*v3World
	port  string
	limit int64 // of a day
}

func newFetchWorld(t *testing.T, host http.HandlerFunc) *fetchWorld {
	t.Helper()
	server := httptest.NewTLSServer(host)
	t.Cleanup(server.Close)
	dnstest.Resolve(t, map[string]string{fetchHost: "127.0.0.1", fetchOther: "127.0.0.1"})
	at, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	w := &fetchWorld{v3World: newOwnerWorld(t), port: at.Port(), limit: fetchDayLimit}
	w.fetchManifest(`{"token": {"title": {"en": "Token"}, "hosts": ["` + fetchHost + `"], "inject": {"header": "X-Key", "format": "Key {}"}},
		"unset": {"title": {"en": "Unset"}, "hosts": ["` + fetchHost + `"], "inject": {"header": "X-Key"}},
		"socket": {"title": {"en": "Socket"}, "delivery": "value"}}`)
	port, err := strconv.Atoi(w.port)
	if err != nil {
		t.Fatal(err)
	}
	policy := func(context.Context, string) *egress.Policy {
		rules := []egress.Rule{{Host: fetchHost, Ports: []int{port}}, {Host: fetchOther, Ports: []int{port}}}
		p, err := egress.NewPolicy(egress.Doc{Format: egress.PolicyFormat, Seq: 1,
			Installs: []egress.Installation{{IID: v3IID, Rules: rules, Budget: egress.Budget{Limit: w.limit}}}}, netip.Prefix{})
		if err != nil {
			t.Error(err)
		}
		return p
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	log := slog.New(slog.NewTextHandler(&w.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	w.gate.NetFetch = netfetch.NewRunner(netfetch.Options{Policy: policy, Journal: egresslog.NewStore(w.st, w.now), Log: log, Now: w.now,
		Local:  egress.NewLocal(egress.Options{Allowed: func(a netip.Addr) bool { return a.IsLoopback() }}),
		Names:  egress.NewNames(egress.NamesOptions{}),
		Client: netfetch.Client{Roots: roots}})
	w.gate.Secrets = v3secrets.NewUses(w.secrets, v3settings.New(w.st, w.grants, w.secrets, w.reviewer, w.now), w.inbox, w.now, nil)
	w.outside.fetches = w.gate.NetFetch
	expect(t, "the secrets", w.save(0, `{}`, `, "secrets": {"token": "`+secretValue+`", "socket": "`+socketValue+`"}`), http.StatusOK, "")
	return w
}

// fetchManifest gives the addon a version with secrets.
func (w *fetchWorld) fetchManifest(secrets string) {
	w.t.Helper()
	m := toolManifest()
	m["settings"] = json.RawMessage(`{"type": "object", "properties": {"days": {"type": "integer", "title": {"en": "Days"}}}}`)
	m["egress"] = json.RawMessage(`[{"host": "` + fetchHost + `", "ports": [` + w.port + `]}]`)
	m["secrets"] = json.RawMessage(secrets)
	w.localManifest(m)
}

// fetch is a request of the addon to a host of the server, with the members of more in the body.
func (w *fetchWorld) fetch(host, more string, headers ...string) addonAnswer {
	return w.addon(http.MethodPost, fetchPath, `{"method": "GET", "url": "https://`+host+`:`+w.port+`/v1"`+more+`}`, headers...)
}

// wantNoValue fails when the secret by reference is in an answer to the addon, in the log or in either
// journal, in any form an echo gives it.
func (w *fetchWorld) wantNoValue(answers ...addonAnswer) {
	w.t.Helper()
	for _, form := range []string{secretValue, base64.StdEncoding.EncodeToString([]byte(secretValue)), hex.EncodeToString([]byte(secretValue))} {
		for _, a := range answers {
			if strings.Contains(a.body, form) {
				w.t.Errorf("an answer has the value: %s", a.body)
			}
		}
		if strings.Contains(w.log.String(), form) {
			w.t.Error("the log has the value")
		}
		if n := w.count(`SELECT (SELECT count(*) FROM audit_log WHERE details LIKE '%' || $1 || '%') +
			(SELECT count(*) FROM addon_egress_log l WHERE l::TEXT LIKE '%' || $1 || '%')`, form); n != 0 {
			w.t.Error("a journal has the value")
		}
	}
}

// The host gets the secret where the manifest puts it, and the addon the host's answer without it,
// whatever the host says back. While the request is on its way the panel holds no connection to its
// database, so no transaction either, and afterwards the request has a row of the journal and has cost
// what it carried. An approved update without the secret changes nothing for the build that runs.
func TestFetchCarriesTheSecretAndHidesIt(t *testing.T) {
	var w *fetchWorld
	w = newFetchWorld(t, func(rw http.ResponseWriter, r *http.Request) {
		if n := w.st.DB.Stats().InUse; n != 0 {
			t.Errorf("%d connections to the database are held", n)
		}
		var open int
		if err := w.st.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state LIKE 'idle in transaction%'`).
			Scan(&open); err != nil || open != 0 {
			t.Errorf("%d transactions are open, the addons' own connections with them: %v", open, err)
		}
		key := r.Header.Get("X-Key")
		if key != "Key "+secretValue {
			t.Errorf("the host got %q", key)
		}
		rw.Header().Set("X-Echo", key)
		rw.WriteHeader(http.StatusTeapot)
		fmt.Fprintf(rw, `{"key": %q, "raw": %q, "hex": "%x"}`, key, base64.StdEncoding.EncodeToString([]byte(secretValue)), secretValue)
	})
	w.exec(`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/tool', '1.5.0', 1)`)
	w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at)
		VALUES ($1, 'next', 2, 'active', 'sha256:next', encode(sha256('{}'::bytea), 'hex'), repeat('c', 64), 1)`, v3IID)
	got := w.fetch(fetchHost, `, "secrets": ["token"]`)
	expect(t, "the request", got, http.StatusOK, "")
	if a := decoded[AddonFetchAnswer](t, got); a.Status != http.StatusTeapot || a.Body == nil || len(a.Headers["X-Echo"]) != 1 {
		t.Errorf("the answer %s", got.body)
	}
	w.wantNoValue(got)
	if n := w.count(`SELECT count(*) FROM addon_egress_log WHERE iid = $1 AND kind = 'fetch' AND host = $2 AND result = 'ok' AND conns = 1 AND with_secret = 1 AND up > 0 AND down > 0`,
		v3IID, fetchHost); n != 1 {
		t.Errorf("%d rows of the journal", n)
	}
	if used := w.count(`SELECT used FROM addon_budget_use WHERE scope = 'net/fetch'`); used <= 0 || used >= egress.FetchResponseMaxBytes {
		t.Errorf("the request cost %d", used)
	}
}

// What does not go out is refused by its code with what it is about, and nothing of a value.
func TestFetchRefusals(t *testing.T) {
	w := newFetchWorld(t, func(http.ResponseWriter, *http.Request) { t.Error("the host got a request") })
	const withToken = `, "secrets": ["token"]`
	for _, c := range []struct {
		name, host, more string
		status           int
		detail, value    string
	}{
		{"a secret not declared", fetchHost, `, "secrets": ["none"]`, http.StatusNotFound, "secret_unknown", "none"},
		{"a secret not entered", fetchHost, `, "secrets": ["unset"]`, http.StatusConflict, "secret_unset", "unset"},
		{"a host off the list", "gone.example.com", withToken, http.StatusForbidden, "egress_denied", "host"},
		{"a host the secret does not go to", fetchOther, withToken, http.StatusForbidden, "secret_host_denied", "token"},
		{"the header of the secret", fetchHost, withToken + `, "headers": {"X-Key": "mine"}`, http.StatusUnprocessableEntity, "inject_invalid", "/headers/X-Key"},
		{"too long a wait", fetchHost, `, "timeout_ms": 30001`, http.StatusUnprocessableEntity, "validation", ""},
	} {
		got := w.fetch(c.host, c.more)
		expect(t, c.name, got, c.status, c.detail)
		if got.value != c.value {
			t.Errorf("%s: value %q, want %q", c.name, got.value, c.value)
		}
		w.wantNoValue(got)
	}
	w.limit = egress.FetchResponseMaxBytes
	got := w.fetch(fetchHost, withToken)
	expect(t, "a used-up budget", got, http.StatusTooManyRequests, "budget_exhausted")
	now := w.now().UTC()
	if want := strconv.FormatInt(int64(now.Truncate(24*time.Hour).Add(24*time.Hour).Sub(now)/time.Second), 10); got.value != "egress_mib_per_day" || got.retryAfter != want {
		t.Errorf("a used-up budget: value %q, Retry-After %q, want %s", got.value, got.retryAfter, want)
	}
}

// The admin suspends the addon: its request on the way ends within a second, and the next one is not
// let in at all.
func TestSuspensionEndsAFetch(t *testing.T) {
	arrived, open := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(open) })
	w := newFetchWorld(t, func(http.ResponseWriter, *http.Request) { close(arrived); <-open })
	t.Cleanup(release)
	ended := make(chan addonAnswer, 1)
	go func() { ended <- w.fetch(fetchHost, "") }()
	<-arrived
	at := time.Now()
	expect(t, "the suspension", w.admin(http.MethodPost, addonInstallsPath+"/"+v3IID+"/suspend", "{}"), http.StatusOK, "")
	select {
	case got := <-ended:
		expect(t, "the request on its way", got, http.StatusForbidden, "grant_suspended")
		if took := time.Since(at); took > time.Second {
			t.Errorf("it took %s", took)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request goes on")
	}
	expect(t, "the next one", w.fetch(fetchHost, ""), http.StatusUnauthorized, "unauthorized")
}

// While the addon looks at a form that is not saved, its request that names the item goes with the
// secret of the form, and what it may read stays what is saved (Р30).
func TestFetchTriesASecretBeforeItIsSaved(t *testing.T) {
	const typed = "typed-and-not-saved"
	seen := make(chan string, 2)
	w := newFetchWorld(t, func(_ http.ResponseWriter, r *http.Request) { seen <- r.Header.Get("X-Key") })
	w.reviewer.during = func(p inbox.Proposal) {
		expect(t, "with the item", w.fetch(fetchHost, `, "secrets": ["token"]`, "Mikan-Item", p.ItemID), http.StatusOK, "")
		if got := w.addon(http.MethodGet, secretsPath+"socket", "", "Mikan-Item", p.ItemID); !strings.Contains(got.body, socketValue) {
			t.Errorf("the addon reads %s", got.body)
		}
	}
	w.reviewer.verdict = inbox.Verdict{}
	expect(t, "the save", w.save(1, `{}`, `, "secrets": {"token": "`+typed+`", "socket": "`+typed+`"}`), http.StatusUnprocessableEntity, "validation")
	expect(t, "after it", w.fetch(fetchHost, `, "secrets": ["token"]`), http.StatusOK, "")
	if first, then := <-seen, <-seen; first != "Key "+typed || then != "Key "+secretValue {
		t.Errorf("the host got %q, then %q", first, then)
	}
}

// The addon gets the value of a secret once its line is in the journal and not before: of two requests
// at a time the second does not outrun the line of the first, nor does the first one's going away take
// the line back. When the line cannot be written neither the value nor a signature is given.
func TestNoSecretBeforeItsLineOfTheJournal(t *testing.T) {
	w := newFetchWorld(t, func(http.ResponseWriter, *http.Request) {})
	lines := func() int64 { return w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.secret_read'`) }
	w.exec(`ALTER TABLE audit_log RENAME TO audit_log_away`)
	for _, got := range []addonAnswer{w.addon(http.MethodGet, secretsPath+"socket", ""),
		w.addon(http.MethodPost, secretsPath+"socket/hmac", `{"data": "text", "alg": "hmac-sha256"}`)} {
		if got.status != http.StatusInternalServerError || strings.Contains(got.body, socketValue) || strings.Contains(got.body, `"mac"`) {
			t.Errorf("without a journal: %d %s", got.status, got.body)
		}
	}
	w.exec(`ALTER TABLE audit_log_away RENAME TO audit_log`)

	hold, err := w.st.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback() }()
	if _, err := hold.ExecContext(t.Context(), `LOCK TABLE audit_log IN EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	read := func(ctx context.Context) <-chan addonAnswer {
		answer := make(chan addonAnswer, 1)
		h := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			w.via(v3Peer, true).ServeHTTP(rw, r.WithContext(ctx))
		})
		go func() {
			answer <- call(h, http.MethodGet, secretsPath+"socket", "", "Authorization", bearerAccess+w.token)
		}()
		return answer
	}
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	first := read(ctx)
	for deadline := time.Now().Add(5 * time.Second); w.count(`SELECT count(*) FROM pg_locks WHERE NOT granted AND relation = 'audit_log'::regclass AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the first request writes no line")
		}
		time.Sleep(10 * time.Millisecond)
	}
	second := read(t.Context())
	select {
	case got := <-second:
		t.Fatalf("an answer before the line: %d %s", got.status, got.body)
	case <-time.After(300 * time.Millisecond):
	}
	giveUp()
	if err := hold.Commit(); err != nil {
		t.Fatal(err)
	}
	<-first
	if got := <-second; got.status != http.StatusOK || !strings.Contains(got.body, socketValue) {
		t.Errorf("after the line: %d %s", got.status, got.body)
	}
	if n := lines(); n != 1 {
		t.Errorf("%d lines", n)
	}
}

// An update that makes a secret one of OAuth 2, which waits for its phase, asked the admin nothing about
// it: the value he entered for the version before goes nowhere, and the form has no such field.
func TestASecretOfALaterPhaseIsNotThere(t *testing.T) {
	w := newFetchWorld(t, func(http.ResponseWriter, *http.Request) { t.Error("the host got a request") })
	secret := `"hosts": ["` + fetchHost + `"], "inject": {"header": "X-Key"}, "delivery": "value"`
	w.fetchManifest(`{"token": {"title": {"en": "Token"}, ` + secret + `, "oauth2": {"authorize_url": "https://acme.dev/a", "token_url": "https://acme.dev/t"}},
		"plain": {"title": {"en": "Plain"}, ` + secret + `}}`)
	w.run(2)
	w.token = w.session(v3Peer, v3Bootstrap(2))
	for name, got := range map[string]addonAnswer{
		"the value":   w.addon(http.MethodGet, secretsPath+"token", ""),
		"a signature": w.addon(http.MethodPost, secretsPath+"token/hmac", `{"data": "", "alg": "hmac-sha256"}`),
		"a check":     w.addon(http.MethodPost, secretsPath+"token/verify", `{"data": "text", "alg": "hmac-sha256", "mac": "00"}`),
		"a request":   w.fetch(fetchHost, `, "secrets": ["token"]`),
	} {
		expect(t, name, got, http.StatusNotFound, "secret_unknown")
		w.wantNoValue(got)
	}
	form := decoded[AddonSettingsView](t, w.admin(http.MethodGet, v3SettingsPath, ""))
	if _, ok := form.Secrets["token"]; ok || len(form.Secrets) != 1 {
		t.Errorf("the form has %+v", form.Secrets)
	}
	if got := w.addon(http.MethodGet, "/api/v1/addon/settings", ""); strings.Contains(got.body, `"token"`) || !strings.Contains(got.body, `"plain"`) {
		t.Errorf("the addon reads %d %s", got.status, got.body)
	}
	if got := w.save(1, `{}`, `, "secrets": {"token": "another-long-value"}`); got.status != http.StatusUnprocessableEntity {
		t.Errorf("the admin enters it: %d %s", got.status, got.body)
	}
}

// The addon reads and signs with the secret its manifest lets it have, with one line of the journal an
// epoch, and checks a signature by any other without getting it: after ten noes an hour it gets no
// answer at all.
func TestAddonUsesItsSecrets(t *testing.T) {
	w := newFetchWorld(t, func(http.ResponseWriter, *http.Request) {})
	sign := func(key, data string) string {
		mac := stdhmac.New(sha256.New, []byte(key))
		mac.Write([]byte(data))
		return hex.EncodeToString(mac.Sum(nil))
	}
	reads := func() int64 {
		return w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.secret_read' AND target_id = $1 AND details LIKE '%"socket"%' AND details LIKE '%addon:' || $1 || '%'`, v3IID)
	}
	for range 2 {
		if got := w.addon(http.MethodGet, secretsPath+"socket", ""); got.status != http.StatusOK || !strings.Contains(got.body, `"value":"`+socketValue+`"`) {
			t.Errorf("the value: %d %s", got.status, got.body)
		}
	}
	if got := w.addon(http.MethodPost, secretsPath+"socket/hmac", `{"data": "text", "alg": "hmac-sha256"}`); !strings.Contains(got.body, sign(socketValue, "text")) {
		t.Errorf("the signature: %d %s", got.status, got.body)
	}
	if n := reads(); n != 1 {
		t.Errorf("%d lines in the first epoch", n)
	}
	w.run(2)
	w.token = w.session(v3Peer, v3Bootstrap(2))
	w.addon(http.MethodGet, secretsPath+"socket", "")
	if n := reads(); n != 2 || strings.Contains(w.log.String(), socketValue) {
		t.Errorf("%d lines in the second epoch", n)
	}

	refused := []addonAnswer{w.addon(http.MethodGet, secretsPath+"token", ""), w.addon(http.MethodPost, secretsPath+"token/hmac", `{"data": "", "alg": "hmac-sha256"}`),
		w.addon(http.MethodPost, secretsPath+"token/verify", `{"data": "`+secretValue[:4]+`", "alg": "equal"}`)}
	for i, got := range refused {
		expect(t, "a secret by reference "+strconv.Itoa(i), got, http.StatusForbidden, "secret_ref_only")
	}
	w.wantNoValue(refused...)
	verify := func(body string) addonAnswer { return w.addon(http.MethodPost, secretsPath+"token/verify", body) }
	signed := `{"data_base64": "` + base64.StdEncoding.EncodeToString([]byte("text")) + `", "alg": "hmac-sha256", "mac": "` + sign(secretValue, "text") + `"}`
	if got := verify(signed); !strings.Contains(got.body, `"valid":true`) {
		t.Errorf("a signature by the secret: %d %s", got.status, got.body)
	}
	expect(t, "no data", verify(`{"alg": "hmac-sha256", "mac": "00"}`), http.StatusUnprocessableEntity, "validation")
	for range egress.VerifyFailuresMax {
		if got := verify(`{"data": "text", "alg": "hmac-sha256", "mac": "00"}`); !strings.Contains(got.body, `"valid":false`) {
			t.Fatalf("a wrong signature: %d %s", got.status, got.body)
		}
	}
	got := verify(signed)
	expect(t, "past the limit", got, http.StatusTooManyRequests, "rate_limited")
	if got.value != egress.VerifyLimit || got.retryAfter == "" {
		t.Errorf("past the limit: %q, Retry-After %q", got.value, got.retryAfter)
	}
}
