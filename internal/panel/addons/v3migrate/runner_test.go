package v3migrate

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/webhooks"
)

// runnerWorld is a panel that moves its addons by the plans the test puts there as the host. did has what the
// Runner asked of the others, in order, and at is called with each before it is done.
type runnerWorld struct {
	*moveWorld
	r       *Runner
	now     time.Time
	gen     int64
	did     []string
	at      func(what string)
	told    []Told
	waiting int
	// before is what the Runner said last of the endpoints an earlier look had turned off.
	before []int64
}

func newRunnerWorld(t *testing.T) *runnerWorld {
	t.Helper()
	return runnerWorldOn(newMoveWorld(t))
}

func runnerWorldOn(m *moveWorld) *runnerWorld {
	w := &runnerWorld{moveWorld: m, now: settingsNow(), at: func(string) {}}
	w.mover.d.Now = func() time.Time { return w.now }
	w.start()
	return w
}

// start is the panel starting over.
func (w *runnerWorld) start() {
	w.r = NewRunner(RunnerDeps{Mover: w.mover, Dir: w.dir, Catalog: w.catalog.Origin(), Host: w,
		Take: func(v3index.GivenCatalog) error {
			w.does("catalog")
			return nil
		},
		Wake: func() error { w.does("wake " + string(w.mark().State)); return nil },
		Webhooks: func(ctx context.Context, targets []webhooks.Target, before []int64) (webhooks.Disabled, error) {
			w.does("webhooks")
			w.before = before
			var d webhooks.Disabled
			for i, t := range targets {
				d.Off = append(d.Off, webhooks.Named{ID: int64(i), Host: t.Addr.String() + " " + t.Net.String(), IID: t.IID})
			}
			d.Unresolved = []webhooks.Named{{ID: 9, Host: "shop.lan"}}
			return d, ctx.Err()
		},
		Own:         func(context.Context) []netip.Addr { w.does("own"); return nil },
		Tell:        func(_ context.Context, t Told) { w.does("tell"); w.told = append(w.told, t) },
		TellWaiting: func(context.Context) { w.waiting++ },
	})
	w.r.planEvery = 5 * time.Millisecond
}

func (w *runnerWorld) does(what string) {
	w.at(what)
	w.did = append(w.did, what)
}

func (w *runnerWorld) Release() { w.does("release") }

func (w *runnerWorld) WriteWant(ctx context.Context) (int64, error) {
	w.does("want")
	w.gen++
	return w.gen, ctx.Err()
}

// mark is the mark of the move as the host reads it, the zero one for none.
func (w *runnerWorld) mark() Status {
	w.t.Helper()
	s, err := readStatus(w.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		w.t.Error(err)
	}
	return s
}

// host puts p where the panel finds the plan.
func (w *runnerWorld) host(p Plan) {
	w.t.Helper()
	b, err := json.Marshal(p)
	if err != nil {
		w.t.Fatal(err)
	}
	w.hostFile(PlanFile, b)
}

func (w *runnerWorld) hostFile(file string, b []byte) {
	w.t.Helper()
	path := at(w.dir, file)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o750), os.WriteFile(path+".new", b, 0o600), os.Rename(path+".new", path)); err != nil {
		w.t.Fatal(err)
	}
}

// round is one round of the Runner; did begins anew with it.
func (w *runnerWorld) round(pressed bool) (over bool) {
	w.t.Helper()
	w.did = nil
	over, err := w.r.round(w.t.Context(), pressed)
	if err != nil {
		w.t.Fatal(err)
	}
	return over
}

func (w *runnerWorld) wantDid(what string, steps ...string) {
	w.t.Helper()
	want(w.t, what, strings.Join(w.did, ", "), strings.Join(steps, ", "))
}

func (w *runnerWorld) hasPlan() bool {
	_, err := os.Stat(at(w.dir, PlanFile))
	return err == nil
}

// shop has the panel keep a bot of the admin's own, with a key of the API in its KV, and is its entry in a
// plan.
func (w *runnerWorld) shop() PlanStop {
	w.t.Helper()
	key := "mk_" + secure.Token(40)
	w.botOfV2("shop", "bot")
	w.exec(`INSERT INTO api_keys (admin_id, name, prefix, hash, scope, created_at, last_ip) VALUES (1, 'shop', $1, $2, 'full', 1, '')`, key[:10], secure.SHA256Hex(key))
	w.exec(`UPDATE addon_kv SET value = $1 WHERE addon_id = 'shop'`, []byte(`{"key":"`+key+`"}`))
	return PlanStop{IID: "shop", Protocol: 2, Source: "custom", Kind: "bot", Listen: "127.0.0.1:18081"}
}

// A plan is carried out from its start to its end: what goes over is in the database before want.json is
// written, the mark comes after it and before what goes on behind, and the admin hears of all of it once.
// Then the plan is gone, and a panel that starts again writes nothing.
func TestAPlanIsCarriedOut(t *testing.T) {
	w := newRunnerWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	proc := PlanStop{IID: "proc", Protocol: 2, Source: "external", Kind: "generic", Listen: "127.0.0.1:18082"}
	p := w.planOf('a', []string{"telegram"}, nil, w.shop(), proc)
	p.OldBridge = &PlanBridge{Subnet: "172.18.0.0/16"}
	w.host(p)
	if !w.r.Pending() {
		t.Error("the move is not pending before the panel has looked")
	}
	w.at = func(what string) {
		if pending := w.r.Pending(); pending != (what == "catalog" || what == "release") {
			t.Errorf("at %s the move is pending: %t", what, pending)
		}
		switch what {
		case "want":
			want(t, "the bot before want.json", w.outcome("telegram"), "moved")
			want(t, "the shop before want.json", w.outcome("shop"), "stopped")
			want(t, "the mark before want.json", string(w.mark().State), "")
		case "wake done":
			want(t, "the KV searched before the mark", w.text(`SELECT string_agg(iid, ' ') FROM addon_migrations WHERE kv_scanned_at IS NOT NULL`), "telegram")
		}
	}
	if !w.round(false) {
		t.Error("the move is not over")
	}
	w.wantDid("the steps", "catalog", "release", "want", "wake done", "own", "webhooks", "tell")
	mark := w.mark()
	if mark.PlanID != p.ID || mark.WantGen != 1 || mark.At != settingsNow().UnixMilli() || len(mark.Installs) != 3 ||
		mark.Installs["telegram"] != (StatusInstall{Outcome: OutcomeMoved}) || mark.Installs["shop"] != (StatusInstall{Outcome: OutcomeStopped}) {
		t.Errorf("the mark is %+v", mark)
	}
	if w.hasPlan() {
		t.Error("the plan is still there")
	}
	want(t, "the webhooks", w.text(`SELECT string_agg(concat_ws(' ', w->>'host', w->>'iid', w->>'unresolved'), ', ') FROM addon_migration_runs, jsonb_array_elements(webhooks) w`),
		"127.0.0.1:18081 invalid Prefix shop, invalid AddrPort 172.18.0.0/16, shop.lan true")
	if strings.Contains(w.text(`SELECT convert_from(value, 'UTF8') FROM addon_kv WHERE addon_id = 'shop'`), "mk_") {
		t.Error("the key of the API is still in the KV of the shop")
	}
	if len(w.told) != 1 || !slices.Equal(w.told[0].Moved, []string{"telegram"}) || !slices.Equal(w.told[0].Stopped, []string{"proc", "shop"}) || w.told[0].Keys != 1 {
		t.Errorf("the admin is told %+v", w.told)
	}

	before := w.snapshot()
	w.at = func(string) {}
	w.start()
	if !w.round(false) || w.r.Pending() {
		t.Error("the move is not over for a panel that starts again")
	}
	w.wantDid("the steps of a panel that starts again", "release")
	w.wantSame(before)
}

// Without a trace of v1 and v2 a plan is carried out all the same, as the host waits for the mark, and a panel
// without a plan either writes nothing.
func TestAServerWithNothingToMove(t *testing.T) {
	w := newRunnerWorld(t)
	if !w.round(false) || w.r.Pending() {
		t.Error("there is something to move")
	}
	w.wantDid("without a plan", "release")
	want(t, "the mark", string(w.mark().State), "")
	p := w.planOf('a', nil, nil)
	p.Docs = nil
	w.host(p)
	w.round(false)
	w.wantDid("with an empty plan", "want", "wake done", "own")
	if mark := w.mark(); mark.PlanID != p.ID || len(mark.Installs) != 0 {
		t.Errorf("the mark is %+v", mark)
	}
	if len(w.told) != 0 {
		t.Errorf("the admin is told of nothing: %+v", w.told)
	}
}

// Traces without a plan ask the host for one, and the plan is carried out as it comes, without a restart.
func TestAPlanIsWaitedFor(t *testing.T) {
	w := newRunnerWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	asked, done := make(chan struct{}, 1), make(chan struct{})
	w.at = func(what string) {
		switch what {
		case "wake need_plan":
			asked <- struct{}{}
		case "tell":
			close(done)
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	over := make(chan struct{})
	go func() { defer close(over); w.r.Run(ctx) }()
	wait := func(c <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(30 * time.Second):
			t.Fatal("the panel does not " + what)
		}
	}
	wait(asked, "ask for a plan")
	if !w.r.Pending() {
		t.Error("the move is not pending while it waits for a plan")
	}
	w.host(w.planOf('a', []string{"telegram"}, nil))
	wait(done, "carry the plan out")
	stop()
	wait(over, "stop")
	want(t, "the bot", w.outcome("telegram"), "moved")
	want(t, "the mark", string(w.mark().State), "done")
}

// A plan that is of no use changes nothing: the panel says why and waits for another, with nothing of v2 in the
// database too. The admin hears of it when asking again was in vain.
func TestAPlanOfNoUse(t *testing.T) {
	stranger := func(w *runnerWorld) {
		w.catalog.Key = v3trusttest.Key("stranger")
		w.host(w.planOf('a', nil, []string{"telegram"}))
		w.catalog.Key = v3trusttest.Key("catalog")
	}
	for name, c := range map[string]struct {
		put      func(w *runnerWorld)
		id, code string
	}{
		"no plan at all":            {put: func(w *runnerWorld) { w.hostFile(PlanFile, []byte(`{"format": 1}`)) }, code: CodeDocumentInvalid},
		"the catalog of a stranger": {put: stranger, id: strings.Repeat("a", 32), code: "manifest_signature"},
		"a document is not there": {id: strings.Repeat("a", 32), code: CodeDocumentInvalid, put: func(w *runnerWorld) {
			p := w.planOf('a', nil, []string{"telegram"})
			w.host(p)
			if err := os.Remove(at(w.dir, DocumentDir+"/"+p.Install[0].DocSHA256)); err != nil {
				w.t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRunnerWorld(t)
			c.put(w)
			before := w.snapshot()
			for range 3 {
				if w.round(false) {
					t.Error("the move is over")
				}
				w.wantDid("the steps", "wake need_plan")
			}
			if mark := w.mark(); mark.PlanID != c.id || mark.Code != c.code {
				t.Errorf("the mark is %+v, want %s of %q", mark, c.code, c.id)
			}
			w.wantSame(before)
			if !w.r.Pending() || w.waiting != 1 {
				t.Errorf("pending %t, the admin was told %d times", w.r.Pending(), w.waiting)
			}
			w.host(w.planOf('b', nil, []string{"telegram"}))
			if !w.round(false) {
				t.Error("the next plan is not carried out")
			}
			want(t, "the bot", w.stood("telegram"), "3 getmikan/telegram official catalog installing 3.0.0 auto_install")
		})
	}
}

// A database of before the move is not moved by the plan that was carried out, though one that something failed of
// is still there, and had been asked to be replaced: the panel asks for a new one.
func TestARestoredDatabaseWaitsForANewPlan(t *testing.T) {
	for name, c := range map[string]struct{ failing, asked bool }{"all went over": {}, "one failed": {failing: true}, "one failed, and a day has passed": {true, true}} {
		t.Run(name, func(t *testing.T) {
			failing := c.failing
			w := newRunnerWorld(t)
			w.botOfV2("telegram", rightsOfBot...)
			w.saved("tribute", `{"enabled": true, "values": {"api_key": "tribute-key"}}`)
			if failing {
				w.manifests["tribute"] = v3trusttest.Doc{"secrets": v3trusttest.Doc{}}
			}
			w.host(w.planOf('a', []string{"telegram", "tribute"}, nil))
			w.round(false)
			if w.hasPlan() != failing {
				t.Fatalf("the plan is there: %t", !failing)
			}
			if c.asked {
				w.now = w.now.Add(planAge)
				w.round(false)
				want(t, "the mark", string(w.mark().State), string(StateNeedPlan))
			}
			for _, table := range []string{"addon_migrations", "addon_migration_runs", "addon_installs"} {
				w.exec(`DELETE FROM ` + table)
			}
			w.start()
			for i := range 2 {
				if w.round(false) || !w.r.Pending() {
					t.Error("the move is over")
				}
				w.wantDid("the steps", "wake need_plan")
				if c.asked && i == 0 {
					want(t, "why it asks", w.mark().Code, CodeSecretNotDeclared)
				}
			}
			want(t, "the bot", w.stood("telegram"), "none")
		})
	}
}

// What failed for a cause of this server is tried again by the same plan and marked anew once it goes over.
// What the plan is wrong in stays until there is another plan, which the panel asks for when the admin says so
// or a day has passed. The others are not touched.
func TestWhatFailedIsTriedAgain(t *testing.T) {
	ctx, w := t.Context(), newRunnerWorld(t)
	w.botOfV2("telegram", rightsOfBot...)
	w.saved("yookassa", `{"enabled": true, "values": {"shop_id": "500100", "secret_key": "test_shop-key"}}`)
	w.saved("tribute", `{"enabled": true, "values": {"api_key": "tribute-key"}}`)
	w.manifests["tribute"] = v3trusttest.Doc{"secrets": v3trusttest.Doc{}}
	settings := w.mover.d.Settings
	w.mover.d.Settings = NewAdapterSettings(v3secrets.NewService(nil, v3store.NewSecrets(w.st.Q, settingsNow)), settingsNow)
	p := w.planOf('a', []string{"telegram", "tribute", "yookassa"}, nil)
	w.host(p)
	if w.round(false) || w.r.Pending() {
		t.Error("over, or holding back what the admin installs")
	}
	w.wantDid("the first time", "catalog", "release", "want", "wake done", "own", "tell")
	undeclared, noKey := StatusInstall{OutcomeFailed, CodeSecretNotDeclared}, StatusInstall{OutcomeFailed, CodeSecretsUnavailable}
	if in := w.mark().Installs; in["tribute"] != undeclared || in["yookassa"] != noKey || in["telegram"].Outcome != OutcomeMoved {
		t.Errorf("the mark has %+v", in)
	}
	w.round(false)
	w.wantDid("again without a key", "catalog")

	w.mover.d.Settings = settings
	w.round(false)
	w.wantDid("with the key", "catalog", "want", "wake done")
	if in := w.mark().Installs; in["yookassa"].Outcome != OutcomeMoved || in["tribute"] != undeclared || w.mark().WantGen != 2 {
		t.Errorf("the mark is %+v", w.mark())
	}
	before := w.snapshot()
	w.round(false)
	w.wantDid("nothing the plan could mend")
	w.wantSame(before)

	if err := w.r.Retry(ctx, "telegram"); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("the retry of one that did not fail: %v", err)
	}
	if err := w.r.Retry(ctx, "tribute"); err != nil || !w.r.wait(ctx, never) {
		t.Errorf("the retry: %v", err)
	}
	w.round(true)
	w.wantDid("when the admin asks", "wake need_plan")
	if mark := w.mark(); mark.PlanID != p.ID || mark.Code != CodeSecretNotDeclared {
		t.Errorf("the mark is %+v", mark)
	}
	w.now = w.now.Add(planAge)
	w.round(false)
	w.wantDid("after a day", "wake need_plan")
	w.wantSame(before)
	want(t, "tries", w.text(`SELECT string_agg(iid || ' ' || attempts, ', ' ORDER BY iid) FROM addon_migrations`), "telegram 1, tribute 3, yookassa 3")

	delete(w.manifests, "tribute")
	i := slices.IndexFunc(w.catalog.Addons, func(a v3trusttest.Addon) bool { return a.IID == "tribute" })
	w.catalog.Addons[i].Versions = append(w.catalog.Addons[i].Versions, v3trusttest.Version{Version: "3.0.1"})
	w.host(w.planOf('b', []string{"tribute"}, nil))
	if !w.round(false) {
		t.Error("the move is not over")
	}
	want(t, "the adapter", w.stood("tribute"), "3 getmikan/tribute official catalog installing 3.0.1 migrated")
	if in := w.mark().Installs; len(in) != 3 || in["tribute"].Outcome != OutcomeMoved || in["telegram"].Outcome != OutcomeMoved {
		t.Errorf("the mark has %+v", in)
	}
	if len(w.told) != 2 || len(w.told[0].Failed) != 2 || !slices.Equal(w.told[1].Moved, []string{"tribute"}) {
		t.Errorf("the admin is told %+v", w.told)
	}
}

// Another plan names what the first one did, as the network of the old addons outlives them where something else
// is in it: the webhooks the panel has turned off once are the admin's from then on.
func TestAnotherPlanLeavesTheWebhooksToTheAdmin(t *testing.T) {
	w := newRunnerWorld(t)
	w.saved("tribute", `{"enabled": true, "values": {"api_key": "tribute-key"}}`)
	w.manifests["tribute"] = v3trusttest.Doc{"secrets": v3trusttest.Doc{}}
	for _, id := range []byte("ab") {
		p := w.planOf(id, []string{"tribute"}, nil, PlanStop{IID: "shop", Protocol: 2, Source: "custom", Kind: "bot", Listen: "127.0.0.1:18081"})
		p.OldBridge = &PlanBridge{Subnet: "172.18.0.0/16"}
		w.host(p)
		if w.round(false) || !slices.Contains(w.did, "webhooks") {
			t.Fatalf("the plan %c: %q", id, w.did)
		}
	}
	if !slices.Equal(w.before, []int64{0, 1}) {
		t.Errorf("turned off before: %v", w.before)
	}
}

// A mark that does not say how the addons stand is made good: the panel was cut off between the second try and
// the mark, or it asked for a plan nothing needs any more.
func TestAMarkIsMadeGood(t *testing.T) {
	for name, c := range map[string]struct{ after func(w *runnerWorld, p Plan) }{
		"cut off after a retry": {after: func(w *runnerWorld, p Plan) {
			delete(w.manifests, "tribute")
			w.exec(`UPDATE addon_migrations SET outcome = 'moved', code = ''`)
		}},
		"the admin removed what failed": {after: func(w *runnerWorld, p Plan) {
			w.round(true)
			w.exec(`UPDATE addon_migrations SET outcome = 'removed', code = ''`)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRunnerWorld(t)
			w.saved("tribute", `{"enabled": true, "values": {"api_key": "tribute-key"}}`)
			w.manifests["tribute"] = v3trusttest.Doc{"secrets": v3trusttest.Doc{}}
			p := w.planOf('a', []string{"tribute"}, nil)
			w.host(p)
			w.round(false)
			c.after(w, p)
			w.start()
			if !w.round(false) || w.hasPlan() {
				t.Error("the move is not over")
			}
			w.wantDid("the steps", "release", "want", "wake done")
			if in := w.mark().Installs["tribute"]; in.Outcome == OutcomeFailed || in.Outcome == "" {
				t.Errorf("the mark has %+v", in)
			}
		})
	}
}

// A panel that stops at any point of the move does so at once, and the next one ends as one that was not
// stopped.
func TestACutOffMoveGoesOn(t *testing.T) {
	seed := func(w *runnerWorld) {
		w.botOfV2("telegram", rightsOfBot...)
		p := w.planOf('a', []string{"telegram"}, nil, w.shop())
		w.host(p)
	}
	ended := func(w *runnerWorld) string {
		return w.text(`SELECT concat_ws(' ', (SELECT string_agg(concat_ws(' ', iid, outcome, attempts, kv_scanned_at > 0), ', ' ORDER BY iid) FROM addon_migrations),
			(SELECT string_agg(concat_ws(' ', adopted_at > 0, finished_at > 0, jsonb_array_length(webhooks)), ', ') FROM addon_migration_runs),
			(SELECT sum(count) FROM addon_found_credentials), (SELECT count(*) FROM audit_log))`)
	}
	whole := newRunnerWorld(t)
	seed(whole)
	whole.round(false)
	for _, step := range []string{"catalog", "release", "want", "wake done", "own", "webhooks"} {
		t.Run(step, func(t *testing.T) {
			w := newRunnerWorld(t)
			seed(w)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			stopped := make(chan time.Time, 1)
			w.at = func(what string) {
				if what == step {
					stop()
					stopped <- time.Now()
				}
			}
			w.r.Run(ctx)
			if took := time.Since(<-stopped); took > time.Second {
				t.Errorf("the panel stops %s after it is told to", took)
			}
			if len(w.told) != 0 {
				t.Errorf("the admin is told %+v", w.told)
			}
			w.at = func(string) {}
			w.start()
			if !w.round(false) || w.hasPlan() {
				t.Error("the move is not over")
			}
			want(t, "what came of it", ended(w), ended(whole))
			if mark := w.mark(); mark.State != StateDone || len(mark.Installs) != 2 || len(w.told) != 1 {
				t.Errorf("the mark is %+v, and the admin is told %+v", mark, w.told)
			}
		})
	}
}

// A run that could not end for the database takes up what is left and tells of it once.
func TestARunIsTriedAgainAfterAnOutage(t *testing.T) {
	w := newRunnerWorld(t)
	w.host(w.planOf('a', nil, nil, w.shop()))
	w.exec(`CREATE FUNCTION cut_off() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'cut off'; END $$`)
	w.exec(`CREATE TRIGGER cut_off BEFORE UPDATE ON addon_kv FOR EACH ROW EXECUTE FUNCTION cut_off()`)
	if over, err := w.r.round(t.Context(), false); over || err == nil {
		t.Fatalf("over %t, %v", over, err)
	}
	want(t, "the mark", string(w.mark().State), "done")
	w.exec(`DROP TRIGGER cut_off ON addon_kv`)
	if !w.round(false) {
		t.Error("the move is not over")
	}
	w.wantDid("the steps", "catalog", "own", "webhooks", "tell")
	if len(w.told) != 1 || w.told[0].Keys != 1 {
		t.Errorf("the admin is told %+v", w.told)
	}
}

// Only a plan whose documents hold is given on, and with all that proves the addons of it.
func TestTheCatalogOfThePlanIsGiven(t *testing.T) {
	w := newMoveWorld(t)
	c := w.verify(w.planOf('a', []string{"telegram", "yookassa"}, nil))
	g, err := given(w.dir, c)
	if err != nil {
		t.Fatal(err)
	}
	if root, err := v3trust.VerifyRoot(w.catalog.Origin(), g.Root, g.RootSig, v3trust.Seen{}, settingsNow()); err != nil || root.Seq != c.Bring[0].Index.Root.Seq {
		t.Errorf("the root: %v", err)
	}
	for _, item := range c.Bring {
		for _, sum := range []string{item.DocSHA256, item.ManifestSHA256} {
			if !slices.ContainsFunc(g.Documents, func(b []byte) bool { return secure.SHA256Hex(string(b)) == sum }) {
				t.Errorf("%s has no document %s", item.IID, sum)
			}
		}
	}
}
