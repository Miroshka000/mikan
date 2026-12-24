package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/dnstest"
	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
)

// The defences of spec §15 that take the whole panel to try: the addon listener, the proxy of the bot, the
// policy of egress and the questions of the bot at once. api/testdata/addon_threats.tsv tells which test
// holds which.

const (
	hookSecret = "whk-the-secret-of-the-partner"
	// atOnceMax is how long a suspended addon may still be let in anywhere (spec §15).
	atOnceMax = time.Second
)

// partner is a server the addon may reach, whose /slow answers no sooner than the test ends.
type partner struct {
	url     string
	roots   *x509.CertPool
	arrived chan struct{} // a request is at /slow
}

func newPartner(t *testing.T) *partner {
	t.Helper()
	p := &partner{roots: x509.NewCertPool(), arrived: make(chan struct{}, 1)}
	over := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			p.arrived <- struct{}{}
			<-over
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(sync.OnceFunc(func() { close(over) }))
	p.roots.AddCert(server.Certificate())
	dnstest.Resolve(t, map[string]string{providerHost: "127.0.0.1"})
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	p.url = "https://" + net.JoinHostPort(providerHost, port)
	return p
}

// manifest is of an addon that goes to the partner and checks its webhooks with a secret.
func (p *partner) manifest() []byte {
	_, port, _ := strings.Cut(strings.TrimPrefix(p.url, "https://"), ":")
	return fmt.Appendf(nil, `{"manifest": 3, "ref": "acme/helper", "version": "3.0.0", "name": {"en": "Helper"}, "description": {"en": "Helper"},
		"publisher": {"ns": "acme", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="}, "engines": {"addon-api": ">=3.0 <4"},
		"runtime": {"type": "container", "image": "ghcr.io/acme/helper", "digest": "sha256:%s"},
		"egress": [{"host": %q, "ports": [%s]}], "secrets": {"hook": {"title": {"en": "Hook"}, "delivery": "value"}}}`, strings.Repeat("ab", 32), providerHost, port)
}

// wayIn is a way an addon acts by: try gives what it is answered now.
type wayIn struct {
	name   string
	try    func() apiAnswer
	status int // once the addon is suspended
	code   string
}

// A suspension closes every way the addon has into the panel and out of it within a second, all of them
// at once: what it asks anew, what it waits for, its tunnels by the policy of egress, and the consent of
// a subscriber to what it asked for before (§4.9, §15).
func TestSuspensionClosesEveryWayAtOnce(t *testing.T) {
	outside, policyDir := newPartner(t), t.TempDir()
	w := newBotWorld(t, "en", communityBot, func(w *botWorld) {
		w.addons[communityBot].manifest = outside.manifest()
		w.options = func(o *Options) {
			o.AddonKeys, o.EgressPolicy, o.AddonsSubnet = addonKeys(t, "0a"), policyDir, netip.MustParsePrefix(botWorldBridge.Subnet)
			o.fetchAllowed, o.fetchRoots = netip.Addr.IsLoopback, outside.roots
		}
	})
	w.setBilling(json.RawMessage(`{"balance": {"enabled": true}}`))
	w.allow(communityBot, "accounts:link", asksOwners)
	w.admin(http.MethodPut, "/addon-installs/"+communityBot+"/settings", map[string]any{"rev": 0, "values": map[string]any{}, "secrets": map[string]any{"hook": hookSecret}}).
		want(t, "the secret", http.StatusOK, "")
	bot, anna, boris := w.holder(communityBot), w.person("anna"), w.person("boris")
	came := bot.hears(anna, "/start")

	ways := bot.waysIn(came, outside.url, policyDir)
	w.advance(time.Second)
	for _, way := range ways {
		if got := way.try(); got.Status != http.StatusOK {
			t.Fatalf("%s before the suspension: %d %s", way.name, got.Status, got.Body)
		}
	}
	questions := w.asksBoth(bot, came, bot.hears(boris, "give me hers"))
	w.advance(time.Second)
	waits := bot.waits(outside)

	from, suspended := time.Now(), make(chan apiAnswer, 1)
	go func() {
		suspended <- w.admin(http.MethodPost, "/addon-installs/"+communityBot+"/suspend", map[string]any{"reason": "emergency_stop"})
	}()
	for name, ended := range waits {
		select {
		case got := <-ended:
			if got.Status != http.StatusForbidden && got.Status != http.StatusUnauthorized {
				t.Errorf("%s ends with %d %s", name, got.Status, got.Body)
			}
		case <-time.After(botPatience):
			t.Errorf("%s goes on", name)
		}
	}
	for _, way := range ways {
		got := way.try()
		for ; got.Status != way.status && time.Since(from) < botPatience; got = way.try() {
			w.advance(time.Second) // past the rate of the one before
			time.Sleep(10 * time.Millisecond)
		}
		got.want(t, way.name, way.status, way.code)
	}
	if took := time.Since(from); took >= atOnceMax {
		t.Errorf("the last way is closed after %v", took)
	}
	for _, q := range questions {
		w.answers(q, "y")
	}
	if w.ownerOf(1) != anna.ID || w.one(`SELECT amount FROM balances WHERE tg_id = $1`, anna.ID) != 50000 || w.one(`SELECT count(*) FROM payments`) != 0 {
		t.Error("a yes to what a suspended addon asked for is carried out")
	}
	w.hostStops(communityBot) // which the admin waits for
	(<-suspended).want(t, "the suspension", http.StatusOK, "")
}

// hostStops is the host's mark that it has stopped iid at every request so far.
func (w *botWorld) hostStops(iid string) {
	w.t.Helper()
	mark, err := json.Marshal(v3host.Stop{ID: "m", By: v3host.StoppedByPanel, At: w.clock().Unix(), NFT: true, Container: true, ReqAt: w.clock().Add(time.Hour).UnixMilli()})
	w.must(err)
	marks, err := json.Marshal(v3host.Stops{Format: v3host.FileFormat, Stops: map[string]json.RawMessage{iid: mark}})
	w.must(err)
	w.hostWrites(v3host.StopsFile, marks)
}

// asksBoth has the addon ask Anna for all a subscriber can be asked: to pay from her balance, and to give
// her subscription to Boris.
func (w *botWorld) asksBoth(bot *holderBot, anna, boris heldUpdate) []panelQuestion {
	w.t.Helper()
	her := w.person("anna")
	w.exec(`INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, 50000, 1)`, her.ID)
	bot.about(anna, http.MethodPost, "/invoices", map[string]any{"kind": "renew", "offer": "t_2_30", "user": 1, "method": "balance"}).
		want(w.t, "the invoice", http.StatusAccepted, "")
	pays := w.asked(her)
	bot.calls(boris.Mikan.Interaction, http.MethodPost, userPath(1)+"/transfer", map[string]any{"to": boris.Mikan.Account}).
		want(w.t, "the transfer", http.StatusAccepted, "")
	gives := w.asked(her)
	for deadline := time.Now().Add(botPatience); gives.Message == pays.Message; gives = w.asked(her) {
		if time.Now().After(deadline) {
			w.t.Fatal("she is not asked for her subscription")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return []panelQuestion{pays, gives}
}

// waysIn are all the ways of h: came is an update it has, partnerURL a host it may reach, and policyDir
// where the egress proxy reads whom it lets out.
func (h *holderBot) waysIn(came heldUpdate, partnerURL, policyDir string) []wayIn {
	api := func(name, method, path string, body any) wayIn {
		return wayIn{name, func() apiAnswer { return h.calls("", method, path, body) }, http.StatusUnauthorized, "unauthorized"}
	}
	mac := hmac.New(sha256.New, []byte(hookSecret))
	mac.Write([]byte("text"))
	return []wayIn{
		api("the API", http.MethodGet, "/addon/settings", nil),
		{"an account", func() apiAnswer { return h.about(came, http.MethodGet, "", nil) }, http.StatusUnauthorized, "unauthorized"},
		api("net/fetch", http.MethodPost, "/addon/net/fetch", map[string]any{"method": http.MethodGet, "url": partnerURL + "/"}),
		api("a check of a signature", http.MethodPost, "/addon/secrets/hook/verify", map[string]any{"data": "text", "alg": "hmac-sha256", "mac": hex.EncodeToString(mac.Sum(nil))}),
		api("the value of a secret", http.MethodGet, "/addon/secrets/hook", nil),
		{"the Bot API", func() apiAnswer {
			answer := h.bot("sendMessage", sayText(came.Message.Chat.ID, "x"))
			code, _, _ := strings.Cut(answer.Description, ":")
			return apiAnswer{answer.Status, fmt.Appendf(nil, `{"detail": %q}`, code)}
		}, http.StatusForbidden, "grant_suspended"},
		{"a handshake", h.shakes, http.StatusForbidden, "grant_suspended"},
		{"the egress proxy", func() apiAnswer { return h.letOut(policyDir) }, http.StatusForbidden, "egress_denied"},
	}
}

// shakes is a new session, which nobody goes on with.
func (h *holderBot) shakes() apiAnswer {
	h.t.Helper()
	status, raw := h.post("/api/v1/addon/session", v3auth.BootstrapScheme+h.bootstrap, map[string]any{"sdk": "go", "addon_api": []string{"3.0"}})
	return apiAnswer{status, raw}
}

// letOut is what the egress proxy answers a CONNECT of h by the policy it finds (egress/proxy's
// TestPolicyEndsTunnels has the tunnels end by it).
func (h *holderBot) letOut(policyDir string) apiAnswer {
	h.t.Helper()
	policy, err := egress.Load(filepath.Join(policyDir, egress.PolicyFile), netip.MustParsePrefix(botWorldBridge.Subnet))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		h.t.Fatal(err)
	}
	if policy.Has(h.iid) {
		return apiAnswer{Status: http.StatusOK}
	}
	return apiAnswer{http.StatusForbidden, []byte(`{"detail": "egress_denied"}`)}
}

// waits are the calls of h that wait at the moment of the suspension: for updates, for its inbox and for a
// partner that is slow.
func (h *holderBot) waits(outside *partner) map[string]<-chan apiAnswer {
	h.t.Helper()
	session := h.session()
	begin := func(path, authorization string, body map[string]any) <-chan apiAnswer {
		ended := make(chan apiAnswer, 1)
		go func() {
			status, raw := h.post(path, authorization, body)
			ended <- apiAnswer{status, raw}
		}()
		return ended
	}
	waits := map[string]<-chan apiAnswer{
		"getUpdates": begin("/bot"+h.botToken+"/getUpdates", "", map[string]any{"offset": h.offset, "timeout": botPatience.Seconds()}),
		"the inbox":  begin("/api/v1/addon/inbox/poll", session, map[string]any{"lanes": []string{"interactive"}, "max": 1, "wait_ms": botPatience.Milliseconds()}),
		"a fetch":    begin("/api/v1/addon/net/fetch", session, map[string]any{"method": http.MethodGet, "url": outside.url + "/slow"}),
	}
	select {
	case <-outside.arrived:
	case <-time.After(botPatience):
		h.t.Fatal("the request does not reach the partner")
	}
	time.Sleep(200 * time.Millisecond) // the other two are on their way
	for name, ended := range waits {
		select {
		case got := <-ended:
			h.t.Fatalf("%s does not wait: %d %s", name, got.Status, got.Body)
		default:
		}
	}
	return waits
}

// No token of an addon is for good (§5.2, §15): the session ends by itself, the interaction with its
// window, and what the host gave with the epoch, by which the session goes as well.
func TestNoTokenOfAnAddonIsForGood(t *testing.T) {
	w := newBotWorld(t, "en", communityBot)
	bot := w.holder(communityBot)
	came := bot.hears(w.person("anna"), "/start")
	account := func(what string, status int, code string) {
		t.Helper()
		bot.about(came, http.MethodGet, "", nil).want(t, what, status, code)
	}
	account("the session", http.StatusOK, "")
	opened := w.clock()
	at := func(age time.Duration) { w.setNow(opened.Add(age)) }
	at(v3auth.AccessTTL - time.Second)
	account("the session in its last second", http.StatusOK, "")
	at(v3auth.AccessTTL)
	account("past it", http.StatusUnauthorized, "token_expired")
	bot.access = ""
	account("the interaction in a new one", http.StatusOK, "")
	at(31 * time.Minute)
	bot.access = ""
	account("the interaction past its half an hour", http.StatusForbidden, "interaction_expired")
	if n := w.one(`SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name IN ('addon_tokens', 'addon_interactions')
		AND column_name = 'expires_at' AND is_nullable = 'NO'`); n != 2 {
		t.Error("the database takes a token without an end")
	}

	old := *bot.botAddonProcess
	before := &holderBot{botAddonProcess: &old, w: w}
	for epoch, want := range []struct {
		status int
		code   string // of the handshake
	}{{http.StatusConflict, "epoch_stale"}, {http.StatusUnauthorized, "bootstrap_invalid"}} {
		bot.startOver()
		w.hostSays()
		begun := bot.bot("getMe", map[string]any{})
		for deadline := time.Now().Add(botPatience); !begun.OK; begun = bot.bot("getMe", map[string]any{}) {
			if time.Now().After(deadline) {
				t.Fatalf("epoch %d does not begin: %+v", bot.epoch, begun)
			}
			time.Sleep(20 * time.Millisecond)
			w.advance(time.Second) // past the rate of the one before
		}
		w.advance(time.Second)
		what := fmt.Sprintf("%d epochs later, ", epoch+1)
		before.shakes().want(t, what+"the bootstrap", want.status, want.code)
		if answer := before.bot("getMe", map[string]any{}); answer.OK || answer.Status != http.StatusConflict && answer.Status != http.StatusUnauthorized {
			t.Errorf("%sthe bot token: %+v", what, answer)
		}
		if got := before.calls("", http.MethodGet, "/addon/kv", nil); got.Status != http.StatusConflict && got.Status != http.StatusUnauthorized {
			t.Errorf("%sthe session: %d %s", what, got.Status, got.Body)
		}
	}
	bot.shakes().want(t, "the bootstrap of now", http.StatusOK, "")
}
