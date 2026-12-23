package app

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/tgate"
)

// trustLab is a panel with addons v3 on, whose scanner judges by the releases of the test.
type trustLab struct {
	*harness
	scanner           *addonTrust
	catalog, registry v3trusttest.Release
	suspended         []addonSuspension
	rotated           []addonRotation
}

func newTrustLab(t *testing.T, with ...func(*Options)) *trustLab {
	t.Helper()
	l := &trustLab{harness: newHarness(t, append(with, func(o *Options) { o.AddonsV3 = true })...)}
	l.setNow(l.now.Truncate(time.Second)) // the database keeps seconds
	l.scanner = &addonTrust{st: l.st, grants: l.p.AddonGrants, log: l.p.log, now: l.clock,
		atHand: func(context.Context) ([]*v3trust.Index, error) {
			return []*v3trust.Index{l.catalog.Index(t, l.now), l.registry.Index(t, l.now)}, nil
		},
		tellSuspended: func(_ context.Context, n addonSuspension) { l.suspended = append(l.suspended, n) },
		tellRotated:   func(_ context.Context, n addonRotation) { l.rotated = append(l.rotated, n) }}
	l.publish()
	return l
}

// publish has the catalog and the registry publish the releases of the fixtures.
func (l *trustLab) publish() {
	l.catalog, l.registry = v3trusttest.Catalog(l.now), v3trusttest.Registry(l.now)
}

// addonOf is the addon ref of r, for a test to change.
func addonOf(r *v3trusttest.Release, ref string) *v3trusttest.Addon {
	return &r.Addons[slices.IndexFunc(r.Addons, func(a v3trusttest.Addon) bool { return a.Ref == ref })]
}

func (l *trustLab) exec(query string, args ...any) {
	l.t.Helper()
	if _, err := l.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		l.t.Fatalf("%s: %v", query, err)
	}
}

func (l *trustLab) text(query string, args ...any) string {
	l.t.Helper()
	var s sql.NullString
	if err := l.st.DB.QueryRowContext(context.Background(), query, args...).Scan(&s); err != nil {
		l.t.Fatalf("%s: %v", query, err)
	}
	return s.String
}

// approve writes the version of ref, signed by key, down as the build of a slot of iid, which it
// installs from kind with the first one.
func (l *trustLab) approve(kind v3auth.SourceKind, iid, ref, version string, key ed25519.PrivateKey, slot v3auth.GrantSlot) {
	l.t.Helper()
	body := v3trusttest.Write(v3trusttest.Manifest(ref, version, key))
	sha, fp, digest := secure.SHA256Hex(string(body)), v3trusttest.Fingerprint(key), v3trusttest.Digest(ref, version)
	l.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at) VALUES ($1, $2, $3, $4, $5, $6, 1) ON CONFLICT DO NOTHING`,
		sha, body, make([]byte, 64), ref, version, fp)
	tier := map[v3auth.SourceKind]string{v3auth.SourceCatalog: "official", v3auth.SourceRegistry: "community"}[kind]
	l.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
		VALUES ($1, $2, $3, $4, 3, $5, $6, 'running', $7, $8, 1, 1) ON CONFLICT (iid) DO NOTHING`, iid, ref, fp, tier, version, digest, string(kind), sha)
	l.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, approved_at)
		VALUES ($1, $2, 1, 'active', $3, $4, repeat('c', 64), '{"users:read": {"objects": ["all"]}}', 1)`, iid, string(slot), digest, sha)
}

func (l *trustLab) scan() {
	l.t.Helper()
	if _, err := l.scanner.scan(context.Background()); err != nil {
		l.t.Fatal(err)
	}
}

// states are the installation and its slots, current first.
func (l *trustLab) states(iid string) string {
	l.t.Helper()
	return l.text(`SELECT concat_ws(' ', i.state, string_agg(concat_ws(':', g.slot, g.state, nullif(g.suspend_reason, '')), ' ' ORDER BY g.slot))
		FROM addon_installs i JOIN addon_grants_v3 g ON g.iid = i.iid WHERE i.iid = $1 GROUP BY i.iid`, iid)
}

// rows is everything a scan may write.
func (l *trustLab) rows() string {
	l.t.Helper()
	return l.text(`SELECT concat((SELECT json_agg(i ORDER BY i.iid) FROM addon_installs i), (SELECT json_agg(g ORDER BY g.iid, g.slot) FROM addon_grants_v3 g),
		(SELECT count(*) FROM audit_log))`)
}

// What each document says against a build reaches the grant and the admin once: the next scan by the
// same documents changes no row and tells nobody. A document out of date and one of another's addons
// say nothing.
func TestAddonTrustSuspendsWhatIsRevoked(t *testing.T) {
	l := newTrustLab(t)
	const healthy = "running current:active"
	for _, c := range []struct {
		name          string
		kind          v3auth.SourceKind
		ref, version  string
		signer        string
		change        func(l *trustLab)
		want          string
		note, minSafe string
	}{
		{name: "nothing", kind: v3auth.SourceRegistry, ref: v3trusttest.Notes, version: "2.0.0", signer: "beta", want: healthy},
		{name: "the version", kind: v3auth.SourceRegistry, ref: v3trusttest.Notes, version: "2.0.0-rc.2", signer: "beta", want: "revoked current:suspended:revoked", note: "lost data"},
		{name: "min_safe_version", kind: v3auth.SourceRegistry, ref: v3trusttest.Notes, version: "1.9.0", signer: "beta", want: "outdated current:suspended:outdated", minSafe: "2.0.0-rc.1"},
		{name: "gone from its root", kind: v3auth.SourceRegistry, ref: v3trusttest.Notes, version: "2.0.0", signer: "beta", want: "revoked current:suspended:revoked",
			change: func(l *trustLab) { l.registry.Addons = l.registry.Addons[:1] }},
		{name: "the ref by the catalog", kind: v3auth.SourceRegistry, ref: v3trusttest.Notes, version: "2.0.0", signer: "beta", want: "revoked current:suspended:revoked", note: "bad",
			change: func(l *trustLab) {
				l.catalog.RevokedRefs = append(l.catalog.RevokedRefs, v3trusttest.Revoked{What: v3trusttest.Notes, Reason: "bad"})
			}},
		{name: "the key", kind: v3auth.SourceRegistry, ref: v3trusttest.Notes, version: "2.0.0", signer: "beta", want: "revoked current:suspended:key_revoked", note: "leaked",
			change: func(l *trustLab) {
				l.registry.RevokedKeys = []v3trusttest.Revoked{{What: v3trusttest.Fingerprint(v3trusttest.Key("beta")), Reason: "leaked"}}
			}},
		{name: "a key of getmikan by the registry", kind: v3auth.SourceCatalog, ref: v3trusttest.Telegram, version: "3.0.2", signer: "getmikan 2", want: healthy,
			change: func(l *trustLab) {
				l.registry.RevokedKeys = []v3trusttest.Revoked{{What: v3trusttest.Fingerprint(v3trusttest.Key("getmikan 2")), Reason: "a leaked key of the registry says so"}}
			}},
		{name: "by an index out of date", kind: v3auth.SourceRegistry, ref: v3trusttest.Notes, version: "2.0.0-rc.2", signer: "beta", want: healthy,
			change: func(l *trustLab) { l.registry.Expires = l.now.AddDate(0, 0, -1) }},
	} {
		l.exec(`DELETE FROM addon_installs`)
		l.publish()
		if c.change != nil {
			c.change(l)
		}
		l.suspended = nil
		l.approve(c.kind, "addon", c.ref, c.version, v3trusttest.Key(c.signer), v3auth.SlotCurrent)
		l.scan()
		if got := l.states("addon"); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		told := 0
		if c.want != healthy {
			told = 1
		}
		if len(l.suspended) != told {
			t.Fatalf("%s: the admin is told %d times, want %d", c.name, len(l.suspended), told)
		}
		if told > 0 {
			if n := l.suspended[0]; !n.inForce || n.build.version != c.version || n.build.decision.Note != c.note || n.build.decision.MinSafeVersion != c.minSafe {
				t.Errorf("%s: told %+v", c.name, n)
			}
		}
		before := l.rows()
		l.advance(time.Minute)
		l.scan()
		if after := l.rows(); after != before || len(l.suspended) != told {
			t.Errorf("%s: a repeat told %d times and left\n%s\nof\n%s", c.name, len(l.suspended), after, before)
		}
		// What takes a word back lifts nothing: the admin does, by an update.
		l.publish()
		l.registry.Seq--
		l.scan()
		if got := l.states("addon"); got != c.want && c.name != "by an index out of date" {
			t.Errorf("%s: %s once the word is taken back", c.name, got)
		}
	}
}

// A verdict holds for the build it is about: an update revoked before it took over leaves the build
// that runs alone, and one to a safe version outlives the revocation of the version before it.
func TestAddonTrustJudgesEachBuild(t *testing.T) {
	l := newTrustLab(t)
	beta := v3trusttest.Key("beta")
	l.approve(v3auth.SourceRegistry, "bad-update", v3trusttest.Notes, "2.0.0", beta, v3auth.SlotCurrent)
	l.approve(v3auth.SourceRegistry, "bad-update", v3trusttest.Notes, "2.0.0-rc.2", beta, v3auth.SlotNext)
	l.scan()
	if got, want := l.states("bad-update"), "running current:active next:suspended:revoked"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	if len(l.suspended) != 1 || l.suspended[0].inForce || l.suspended[0].build.version != "2.0.0-rc.2" {
		t.Errorf("told %+v", l.suspended)
	}
	l.exec(`DELETE FROM addon_installs`)
	l.approve(v3auth.SourceRegistry, "good-update", v3trusttest.Notes, "1.9.0", beta, v3auth.SlotCurrent)
	l.approve(v3auth.SourceRegistry, "good-update", v3trusttest.Notes, "2.0.0", beta, v3auth.SlotNext)
	l.scan()
	if got, want := l.states("good-update"), "outdated current:suspended:outdated next:active"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

// The admin hears of the build a scan suspended, not of the one he heard of before: here of the update
// that was revoked, or fell below min_safe_version, after the version it was to replace.
func TestAddonTrustTellsOfTheUpdateRevokedLater(t *testing.T) {
	l := newTrustLab(t)
	beta := v3trusttest.Key("beta")
	for _, c := range []struct {
		name, current string
		change        func(notes *v3trusttest.Addon)
		reason        v3auth.SuspendReason
		note          string
	}{
		{"revoked", "2.0.0-rc.2", func(notes *v3trusttest.Addon) {
			notes.Revoked = append(notes.Revoked, v3trusttest.Revoked{What: "2.0.0", Reason: "breaks the bot"})
		}, v3auth.SuspendRevoked, "breaks the bot"},
		{"outdated", "1.9.0", func(notes *v3trusttest.Addon) { notes.MinSafe = "2.0.1" }, v3auth.SuspendOutdated, ""},
	} {
		l.exec(`DELETE FROM addon_installs`)
		l.publish()
		l.suspended = nil
		l.approve(v3auth.SourceRegistry, "notes", v3trusttest.Notes, c.current, beta, v3auth.SlotCurrent)
		l.scan()
		if len(l.suspended) != 1 || l.suspended[0].build.version != c.current || !l.suspended[0].inForce {
			t.Fatalf("%s: told of the version in force %+v", c.name, l.suspended)
		}
		l.approve(v3auth.SourceRegistry, "notes", v3trusttest.Notes, "2.0.0", beta, v3auth.SlotNext)
		c.change(addonOf(&l.registry, v3trusttest.Notes))
		l.suspended = nil
		l.scan()
		if len(l.suspended) != 1 {
			t.Fatalf("%s: told %+v", c.name, l.suspended)
		}
		if n := l.suspended[0]; n.build.version != "2.0.0" || n.inForce || n.build.decision.Reason != c.reason || n.build.decision.Note != c.note {
			t.Errorf("%s: told %+v", c.name, n)
		}
	}
}

// An installation follows its publisher over every rotation at once and keeps its grant; it stays where
// it is when a key on the way or the last one is revoked, or when the ref is installed under the new key beside it.
func TestAddonTrustFollowsThePublisher(t *testing.T) {
	first, last := v3trusttest.Fingerprint(v3trusttest.Key("acme")), v3trusttest.Fingerprint(v3trusttest.Key("acme 3"))
	l := newTrustLab(t)
	for _, c := range []struct {
		name   string
		change func()
		want   string
	}{
		{"two rotations", func() {}, last},
		{"a revoked key on the way", func() {
			l.registry.RevokedKeys = []v3trusttest.Revoked{{What: v3trusttest.Fingerprint(v3trusttest.Key("acme 2")), Reason: "leaked"}}
		}, first},
		{"a revoked key at the end", func() {
			l.registry.RevokedKeys = []v3trusttest.Revoked{{What: last, Reason: "stolen"}}
		}, first},
		{"both installed", func() {
			l.approve(v3auth.SourceRegistry, "other", v3trusttest.Referrals, "1.4.0", v3trusttest.Key("acme 3"), v3auth.SlotCurrent)
		}, first},
		{"an index out of date", func() { l.registry.Expires = l.now.AddDate(0, 0, -1) }, first},
	} {
		l.exec(`DELETE FROM addon_installs`)
		l.exec(`DELETE FROM audit_log`)
		l.publish()
		l.rotated = nil
		l.approve(v3auth.SourceRegistry, "referrals", v3trusttest.Referrals, "1.2.0", v3trusttest.Key("acme"), v3auth.SlotCurrent)
		c.change()
		l.scan()
		before := l.rows()
		l.advance(time.Minute)
		l.scan()
		if after := l.rows(); after != before {
			t.Errorf("%s: a repeat left\n%s\nof\n%s", c.name, after, before)
		}
		if got := l.text(`SELECT publisher_fp FROM addon_installs WHERE iid = 'referrals'`); got != c.want {
			t.Errorf("%s: it belongs to %s, want %s", c.name, got, c.want)
		}
		if got := l.states("referrals"); got != "running current:active" {
			t.Errorf("%s: %s", c.name, got)
		}
		moved := 0
		if c.want == last {
			moved = 1
			former := first + " " + v3trusttest.Fingerprint(v3trusttest.Key("acme 2"))
			if got := l.text(`SELECT array_to_string(former_fps, ' ') FROM addon_installs WHERE iid = 'referrals'`); got != former {
				t.Errorf("%s: it belonged to %q before, want %q", c.name, got, former)
			}
		}
		if n := l.text(`SELECT count(*) FROM audit_log WHERE action = 'addon.publisher_rotated'`); n != itoa(int64(moved)) || len(l.rotated) != moved {
			t.Errorf("%s: %s lines in the journal, told %+v", c.name, n, l.rotated)
		}
	}
}

// An index that could not be read has no root: nothing is suspended by it, and nobody follows a
// publisher while it may be what revokes a key.
func TestAddonTrustWithAnIndexThatWasNotRead(t *testing.T) {
	l := newTrustLab(t)
	first := v3trusttest.Fingerprint(v3trusttest.Key("acme"))
	l.approve(v3auth.SourceRegistry, "referrals", v3trusttest.Referrals, "1.2.0", v3trusttest.Key("acme"), v3auth.SlotCurrent)
	registry := l.registry.Index(t, l.now)
	for _, indexes := range [][]*v3trust.Index{{v3trust.Unread(v3trust.Catalog()), registry}, {l.catalog.Index(t, l.now), v3trust.Unread(v3trust.Registry())}} {
		l.scanner.atHand = func(context.Context) ([]*v3trust.Index, error) { return indexes, nil }
		l.scan()
		if fp, states := l.text(`SELECT publisher_fp FROM addon_installs`), l.states("referrals"); fp != first || states != "running current:active" {
			t.Errorf("it belongs to %s, %s", fp, states)
		}
	}
}

// A source that does not answer holds up nothing that is known without it: what is at hand is judged
// before any read, and what each other place brings as it comes.
func TestAddonTrustDoesNotWaitForASlowSource(t *testing.T) {
	l := newTrustLab(t)
	beta := v3trusttest.Key("beta")
	l.approve(v3auth.SourceRegistry, "at-hand", v3trusttest.Notes, "2.0.0-rc.2", beta, v3auth.SlotCurrent)
	l.approve(v3auth.SourceCatalog, "brought", v3trusttest.Telegram, "3.0.0", v3trusttest.Key("getmikan"), v3auth.SlotCurrent)
	registry, all := []*v3trust.Index{l.registry.Index(t, l.now)}, []*v3trust.Index{l.registry.Index(t, l.now), l.catalog.Index(t, l.now)}
	var brought atomic.Bool
	told, answer := make(chan string, 2), make(chan struct{})
	l.scanner.wake, l.scanner.came = make(chan struct{}, 1), make(chan struct{}, 1)
	l.scanner.tellSuspended = func(_ context.Context, n addonSuspension) { told <- n.iid }
	l.scanner.atHand = func(context.Context) ([]*v3trust.Index, error) {
		if brought.Load() {
			return all, nil
		}
		return registry, nil
	}
	l.scanner.read = func(ctx context.Context, came func(), _ ...string) error {
		<-answer
		brought.Store(true)
		came()
		<-ctx.Done() // the source never answers
		return nil
	}
	wait := func(want string) {
		t.Helper()
		select {
		case got := <-told:
			if got != want {
				t.Fatalf("%s is suspended, want %s", got, want)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s waits for the source", want)
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() { defer close(over); l.scanner.Run(ctx) }()
	defer func() { stop(); <-over }()
	l.scanner.Wake()
	wait("at-hand")
	close(answer)
	wait("brought")
}

// queueNotices has the panel send its notices to a Telegram that does not answer: they wait in the
// alerts' queue.
func (l *trustLab) queueNotices() {
	l.t.Helper()
	for k, v := range map[string]any{tgate.KeyToken: "123:abc", tgate.KeyEnabled: true, tgate.KeyInfraAdminChat: int64(777)} {
		if err := settings.Set(context.Background(), l.p.Settings, k, v); err != nil {
			l.t.Fatal(err)
		}
	}
}

func silentTelegram(o *Options) { o.TelegramAPI = "http://127.0.0.1:1" }

// queued are the keys of the notices in the queue that begin with prefix.
func (l *trustLab) queued(prefix string) []string {
	l.t.Helper()
	raw, err := l.st.Q.GetInfrastructureAlertState(context.Background(), "monitor")
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		l.t.Fatal(err)
	}
	var queue struct {
		Pending []struct{ Key string } `json:"pending"`
	}
	if err := json.Unmarshal([]byte(raw), &queue); err != nil {
		l.t.Fatal(err)
	}
	var keys []string
	for _, d := range queue.Pending {
		if strings.HasPrefix(d.Key, "notice/"+prefix) {
			keys = append(keys, d.Key)
		}
	}
	return keys
}

// The panel as it is wired: once the index has read that the version is revoked, the addon's token and
// its bootstrap open nothing any more, and one notice waits for the admin.
func TestRevokedAddonLosesItsAccess(t *testing.T) {
	at := newReleases(t)
	l := newTrustLab(t, silentTelegram, func(o *Options) {
		o.Dev = true
		o.AddonsV3Catalog = at.site("/catalog/", v3trusttest.Catalog(time.Now()))
		o.AddonsV3Registry = at.site("/registry/", v3trusttest.Registry(time.Now()))
	})
	l.queueNotices()
	at.publish("/catalog/", l.catalog)
	addonOf(&l.registry, v3trusttest.Notes).Revoked = []v3trusttest.Revoked{{What: "2.0.0", Reason: "steals <links>"}}
	at.publish("/registry/", l.registry)
	l.approve(v3auth.SourceRegistry, "notes", v3trusttest.Notes, "2.0.0", v3trusttest.Key("beta"), v3auth.SlotCurrent)
	l.p.AddonHost.Run("notes", v3store.HostRuntime{Epoch: 1, RunningDigest: v3trusttest.Digest(v3trusttest.Notes, "2.0.0"), Addr: netip.MustParseAddr("127.0.0.1")},
		secure.SHA256Hex(addonHostBootstrap(1)), "")
	call := func(method, path, body, authorization string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+addonHostAddr+"/api/v1"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:40000"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", authorization)
		w := httptest.NewRecorder()
		addonListener([]netip.AddrPort{netip.MustParseAddrPort(addonHostAddr)}, l.p.addonsAPI, slog.New(slog.DiscardHandler)).ServeHTTP(w, r)
		return w
	}
	handshake := func() *httptest.ResponseRecorder {
		return call(http.MethodPost, "/addon/session", `{"sdk":"go","addon_api":["3.0"]}`, v3auth.BootstrapScheme+addonHostBootstrap(1))
	}
	var session struct{ Token string }
	if w := handshake(); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatalf("the handshake: %d %s", w.Code, w.Body)
	}
	read := func() *httptest.ResponseRecorder {
		return call(http.MethodGet, "/users", "", "Bearer "+session.Token)
	}
	if w := read(); w.Code != http.StatusOK {
		t.Fatalf("before: %d %s", w.Code, w.Body)
	}

	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runAll(ctx, l.p.addonV3Workers...)
	}()
	for deadline := time.Now().Add(20 * time.Second); len(l.queued("addon-trust/")) == 0 && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	<-stopped
	if w := read(); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "unauthorized") {
		t.Errorf("its token: %d %s", w.Code, w.Body)
	}
	if w := handshake(); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "grant_suspended") || !strings.Contains(w.Body.String(), `"revoked"`) {
		t.Errorf("its bootstrap: %d %s", w.Code, w.Body)
	}
	l.scanner.tellSuspended = l.p.tellAdminOfAddonSuspension
	l.scan()
	if got := l.queued("addon-trust/"); len(got) != 1 || !strings.HasPrefix(got[0], "notice/addon-trust/notes/revoked/") {
		t.Errorf("the queue holds %q", got)
	}
}

// The notices say which addon, whose word it is and what is left to do. What a document says is text in
// them, one line of it, never markup.
func TestAddonTrustTexts(t *testing.T) {
	of := func(d v3trust.Decision, inForce bool) addonSuspension {
		return addonSuspension{iid: "notes", ref: "beta/notes", build: judgedBuild{version: "2.0.0", decision: d}, inForce: inForce}
	}
	revoked := v3trust.Decision{Reason: v3auth.SuspendRevoked, By: v3auth.SourceRegistry, Note: "steals\n<links>\u202e"}
	for _, c := range []struct {
		lang string
		n    addonSuspension
		want string
	}{
		{"ru", of(revoked, true), "⛔ <b>Аддон отозван</b>\nАддон: notes (beta/notes), версия 2.0.0\nТак решил реестр аддонов сообщества.\nПричина: steals &lt;links&gt;\n" +
			"Панель забрала у аддона доступ и останавливает его. Данные целы.\nВернуть его можно обновлением до версии, которая не отозвана, если она есть."},
		{"en", of(revoked, false), "⛔ <b>An addon is revoked</b>\nAddon: notes (beta/notes), version 2.0.0\nThe registry of community addons says so.\nReason: steals &lt;links&gt;\n" +
			"It is an approved update, and the panel gave it up. The installed version stays as it was."},
		{"ru", of(v3trust.Decision{Reason: v3auth.SuspendOutdated, By: v3auth.SourceCatalog, MinSafeVersion: "2.1.0"}, true), "⚠️ <b>Версия аддона небезопасна</b>\n" +
			"Аддон: notes (beta/notes), версия 2.0.0\nТак решил каталог mikan.\nРаботать могут версии не ниже 2.1.0.\n" +
			"Панель забрала у аддона доступ и останавливает его. Данные целы.\nЧтобы вернуть его, обновите аддон."},
		{"ru", addonSuspension{iid: "telegram", ref: "getmikan/telegram", inForce: true, build: judgedBuild{version: "3.0.2",
			decision: v3trust.Decision{Reason: v3auth.SuspendKeyRevoked, By: v3auth.SourceCatalog}}}, "⛔ <b>Отозван ключ издателя аддона</b>\n" +
			"Аддон: telegram (getmikan/telegram), версия 3.0.2\nТак решил каталог mikan.\n" +
			"Панель забрала у аддона доступ и останавливает его. Данные целы.\nВернёт его обновление под новым ключом mikan: он придёт с новой версией панели."},
	} {
		if got := addonSuspensionText(c.lang, c.n); got != c.want {
			t.Errorf("%s\nwant\n%s", got, c.want)
		}
	}
	for _, w := range []addonTrustWords{addonTrustRu, addonTrustEn} {
		for _, r := range []v3auth.SuspendReason{v3auth.SuspendRevoked, v3auth.SuspendKeyRevoked, v3auth.SuspendOutdated} {
			if w.titles[r] == "" || w.todo[r] == "" {
				t.Errorf("no words for %s", r)
			}
		}
	}
	if got, want := addonRotationText("en", addonRotation{"notes", "beta/notes", "SHA256:x"}), "🔑 <b>The publisher of an addon changed the key</b>\n"+
		"Addon: notes (beta/notes)\nThe key before signed the change, and the addon runs on.\nThe new key: <code>SHA256:x</code>"; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}
