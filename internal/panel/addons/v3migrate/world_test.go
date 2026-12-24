package v3migrate

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/store/testdb"
	"mikan/internal/panel/webhooks"
)

// statesDir has what panels from before v3 left in their databases.
const statesDir = "../../../../testdata/addons-v3/migrate/states/"

// stateWorld is a panel updated from a release before v3, with what one of statesDir had in its database:
// want.json and the webhooks are the panel's own, and the host is the test.
type stateWorld struct {
	*runnerWorld
	// made are the credentials of the state by their names in it.
	made map[string]string
}

// keepers are the tables the panel itself keeps a credential in, in the open, by the end of its name in a
// state. Any other is nowhere at all once the addons went over.
var keepers = map[string][]string{"bot_token": {"settings"}, "sub_path": {"settings"}, "pay_token": {"settings"}, "sub_token": {"users"},
	"_secret": {"webhook_endpoints"}, "publisher": {"addon_sources", "addon_community"}}

func keepersOf(name string) []string {
	for end, tables := range keepers {
		if strings.HasSuffix(name, end) {
			return tables
		}
	}
	return nil
}

// makeUp is a credential for the name a state gives it, in the shape the panel or the provider makes one.
// Two providers have keys in the shape of the panel's own.
func makeUp(name string) string {
	switch {
	case name == "bot_token":
		return "7000000001:AA" + secure.Token(33)
	case name == "cryptobot_key":
		return cryptoPayToken
	case name == "rollypay_signing":
		return rollyPaySecret
	case name == "publisher":
		key, _ := keyV2("acme")
		return key
	case strings.HasSuffix(name, "_secret"):
		return "whsec_" + secure.Token(40)
	case slices.Contains([]string{"api_key", "script_key", "crm_key"}, name):
		return "mk_" + secure.Token(40)
	}
	return secure.Token(24)
}

var credentialIn = regexp.MustCompile(`\{\{(\w+)\}\}`)

// fill puts the states of files into the database. The credentials they name are made up, but for those of
// made, and noted there.
func (w *settingsWorld) fill(made map[string]string, files ...string) {
	w.t.Helper()
	for _, file := range files {
		b, err := os.ReadFile(statesDir + file)
		if err != nil {
			w.t.Fatal(err)
		}
		w.exec(credentialIn.ReplaceAllStringFunc(string(b), func(in string) string {
			name := strings.Trim(in, "{}")
			if made[name] == "" {
				made[name] = makeUp(name)
			}
			return made[name]
		}))
	}
}

// newStateWorld has the database be of schema with the states of files in it, and updates it as mikan
// database migrate does.
func newStateWorld(t *testing.T, schema int64, files ...string) *stateWorld {
	t.Helper()
	ctx, dir := t.Context(), t.TempDir()
	st, err := storetest.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := store.Rewind(ctx, st.DB, schema); err != nil {
		t.Fatal(err)
	}
	s, made := settingsWorldOn(t, st), map[string]string{}
	s.fill(made, files...)
	dsn, err := testdb.DSN(ctx, st.DB)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := store.Migrate(ctx, dsn, dir); err != nil || res.Before != schema || res.After <= schema {
		t.Fatalf("the update of the schema: %+v, %v", res, err)
	}
	w := stateWorldOn(moveWorldOn(s), made)
	w.begin()
	return w
}

// stateWorldOn turns the webhooks off as the panel does. want.json is the test's until begin.
func stateWorldOn(m *moveWorld, made map[string]string) *stateWorld {
	w := &stateWorld{runnerWorld: runnerWorldOn(m), made: made}
	w.r.d.Webhooks = webhooks.New(webhooks.Deps{Store: w.st, Log: w.mover.d.Log, Now: settingsNow}).DisableTargets
	return w
}

// begin is the panel starting over, with want.json written for a host.
func (w *stateWorld) begin() {
	w.runnerWorld = stateWorldOn(w.moveWorld, w.made).runnerWorld
	table, log := v3store.NewHostTable(), w.mover.d.Log
	host := v3host.NewHost(v3host.HostOptions{Dir: w.dir, Grants: v3store.NewInstalls(w.st.Q, table), Reader: v3host.NewReader(w.dir, table, log),
		Wake: func() error { return nil }, Held: true, Log: log, Now: settingsNow})
	ctx, stop := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() { defer close(over); host.Run(ctx) }()
	w.t.Cleanup(func() { stop(); <-over })
	w.r.d.Host = host
}

// became is what the move made of each addon: its id, the outcome with the warnings, the ref and the state of
// the installation, and for a way of paying whether it is on.
func (w *stateWorld) became() []string {
	return strings.Split(w.text(`SELECT COALESCE(string_agg(concat_ws(' ', m.iid, m.outcome, NULLIF(m.code, ''), CASE WHEN m.orphan THEN 'orphan' END,
			(SELECT string_agg(concat_ws(':', v->>'code', v->>'field'), ' ') FROM jsonb_array_elements(m.warnings) v),
			i.ref, i.state, CASE s.enabled WHEN true THEN 'on' WHEN false THEN 'off' END), E'\n' ORDER BY m.iid), '')
		FROM addon_migrations m LEFT JOIN addon_installs i ON i.iid = m.iid LEFT JOIN addon_settings_v3 s ON s.iid = m.iid`), "\n")
}

// wanted are the addons want.json has the host run.
func (w *stateWorld) wanted() []string {
	w.t.Helper()
	b, err := os.ReadFile(at(w.dir, v3host.WantFile))
	if err != nil {
		w.t.Fatal(err)
	}
	var want v3host.Want
	if err := json.Unmarshal(b, &want); err != nil {
		w.t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(want.Installs))
}

func (w *stateWorld) tables() []string {
	return strings.Fields(w.text(`SELECT string_agg(table_name, ' ') FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'`))
}

// places are all the rows a dump of the database has, by table, and all else the move writes: the files for the
// host, the log, the summary for the admin and what he is told.
func (w *stateWorld) places() map[string]string {
	w.t.Helper()
	out := map[string]string{"the log": w.log.String()}
	for _, table := range w.tables() {
		out[table] = w.text(`SELECT COALESCE(string_agg(to_jsonb(t)::TEXT, E'\n'), '') FROM ` + table + ` t`)
	}
	err := filepath.WalkDir(w.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		out["the file "+d.Name()] = string(b)
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	summary, err := NewDesk(w.mover, w.r).Summary(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	for what, v := range map[string]any{"the summary": summary, "what the admin is told": w.told} {
		b, err := json.Marshal(v)
		if err != nil {
			w.t.Fatal(err)
		}
		out[what] = string(b)
	}
	return out
}

// leaks are the credentials of the state found where the panel does not keep them itself, by name and place.
func (w *stateWorld) leaks() []string {
	w.t.Helper()
	var out []string
	for place, text := range w.places() {
		for name, value := range w.made {
			if slices.Contains(keepersOf(name), place) {
				continue
			}
			// PostgreSQL writes bytes as hex.
			if strings.Contains(text, value) || strings.Contains(text, hex.EncodeToString([]byte(value))) {
				out = append(out, name+" in "+place)
			}
		}
	}
	slices.Sort(out)
	return out
}

// kvLook is what there is in every KV.
type kvLook struct {
	rows int
	// credentials is how many of the names and the values hold a credential of the panel, and clean are the
	// sums of the rows without one.
	credentials int
	clean       []string
}

func (w *stateWorld) inKV() (seen kvLook) {
	w.t.Helper()
	ctx := w.t.Context()
	rows, err := w.st.DB.QueryContext(ctx, `SELECT addon_id, key, value, version FROM addon_kv`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var iid, key string
		var value []byte
		var version int64
		if err := rows.Scan(&iid, &key, &value, &version); err != nil {
			w.t.Fatal(err)
		}
		secrets, err := credscan.LoadSecrets(ctx, w.st.Q, key, value)
		if err != nil {
			w.t.Fatal(err)
		}
		found := 0
		for _, v := range []any{key, value} {
			if credscan.Scan(v, secrets) != nil {
				found++
			}
		}
		seen.rows, seen.credentials = seen.rows+1, seen.credentials+found
		if found == 0 {
			seen.clean = append(seen.clean, secure.SHA256Hex(fmt.Sprintf("%q %q %q %d", iid, key, value, version)))
		}
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return seen
}

func (w *stateWorld) credentialsInKV() int { return w.inKV().credentials }

// estate is what the addons of before v3 have that is theirs after the move as well.
type estate struct {
	kv kvLook
	// keys are what the adapters kept as secrets of their providers, by the adapter and the name.
	keys map[string]map[string]string
}

func (w *stateWorld) had() estate {
	w.t.Helper()
	e := estate{kv: w.inKV(), keys: map[string]map[string]string{}}
	for _, o := range officials {
		was, ok := readSettingsV1(w.kept(o.ID))
		if len(o.Secrets) == 0 || !ok {
			continue
		}
		e.keys[o.ID] = map[string]string{}
		for _, name := range o.Secrets {
			if key, _ := was.Values[name].(string); key != "" {
				e.keys[o.ID][name] = key
			}
		}
	}
	return e
}

// wantCarried: each KV has its rows still, as they were but for the credentials of the panel, and an adapter
// that went over has the keys of its provider, sealed, while any other has them where they were. It tells of
// neither what they are.
func (w *stateWorld) wantCarried(was estate) {
	w.t.Helper()
	now := w.inKV()
	lost := 0
	for _, row := range was.kv.clean {
		if !slices.Contains(now.clean, row) {
			lost++
		}
	}
	if lost > 0 || now.rows != was.kv.rows {
		w.t.Errorf("%d rows without a credential are not in the KVs as they were, there are %d rows of %d", lost, now.rows, was.kv.rows)
	}
	for iid, keys := range was.keys {
		if w.text(`SELECT (count(*) > 0)::TEXT FROM addon_installs WHERE protocol = 3 AND iid = $1`, iid) != "true" {
			if left, ok := readSettingsV1(w.kept(iid)); !ok || len(left.Values) < len(keys) {
				w.t.Errorf("%s did not go over, and its settings are gone", iid)
			}
			continue
		}
		names := slices.Sorted(maps.Keys(keys))
		sealed, err := w.secrets.Values(w.t.Context(), iid, names, v3paytest.Secrets(w.t, iid))
		if err != nil {
			w.t.Errorf("the keys of %s: %v", iid, err)
			continue
		}
		for i, name := range names {
			if sealed[i] != keys[name] {
				w.t.Errorf("%s of %s is another", name, iid)
			}
		}
	}
}

func (w *stateWorld) known(iid string) bool {
	w.t.Helper()
	known, err := w.st.Q.IsAddonPaymentKnown(w.t.Context(), iid)
	if err != nil {
		w.t.Fatal(err)
	}
	return known
}

// The addons of whole servers from before v3 go over by the plan of the host, each to what it is to be, and
// nothing the move does not own changes. No credential the addons had in the open is left anywhere, whatever a
// dump, the files, the log and the summary have; a provider's webhook is not turned away meanwhile; and the
// panel that starts again after it writes nothing.
func TestTheWorldsOfBeforeV3(t *testing.T) {
	const bridge = "172.18.0.0/16"
	adapters := []string{"cardlink", "cryptobot", "platega", "rollypay", "tribute", "yookassa"}
	all := []string{"cardlink", "cryptobot", "platega", "rollypay", "telegram", "tribute", "yookassa"}
	moved := func(iid string, more ...string) string {
		return strings.Join(append([]string{iid, "moved getmikan/" + iid + " installing"}, more...), " ")
	}
	shop := []string{moved("cardlink", "off"), moved("cryptobot", "on"), moved("platega", "on"), moved("rollypay", "off"), moved("telegram"), moved("tribute", "on"), moved("yookassa", "on")}
	stop := func(iid, source, listen string) PlanStop {
		return PlanStop{IID: iid, Protocol: 2, Source: source, Kind: "generic", Listen: listen}
	}
	for name, c := range map[string]struct {
		schema int64
		files  []string
		// restored: only the database is of before v3, and the host runs what went over already.
		restored bool
		adopt    []string
		stop     []PlanStop

		became, wanted []string
		found          int      // credentials in the KVs before the move
		off            string   // the webhooks turned off
		paid, unpaid   []string // whose provider is told to come again before the move and after it, and only before
		cursor         string   // of the bot
	}{
		"a shop": {schema: 98, files: []string{"shop.sql"}, adopt: all, became: shop, wanted: all,
			found: 1, paid: adapters, cursor: "1 3 3"},
		"a shop with a bot of the registry": {schema: 98, files: []string{"shop.sql", "registry.sql"}, adopt: all,
			stop:   []PlanStop{stop("subs", "", "127.0.0.1:18081")},
			became: slices.Insert(slices.Clone(shop), 4, "subs stopped looks-mm/subs stopped"), wanted: all, found: 8, off: "bridge , port subs", paid: adapters, cursor: "1 3 3"},
		"addons of nobody's": {schema: 98, files: []string{"own.sql"},
			stop: []PlanStop{stop("signed", "", ""), stop("plain", "", ""), stop("mine", "custom", "127.0.0.1:18082"), stop("proc", "external", "127.0.0.1:18090")},
			became: []string{"cardlink leftover", "gone stopped orphan local/gone stopped", "mine stopped local/mine stopped", "plain stopped legacy/plain stopped",
				"proc stopped local/proc stopped", "signed stopped acme-labs/signed stopped"},
			found: 3, unpaid: []string{"cardlink"}},
		"the first ways of paying": {schema: 15, files: []string{"first.sql"}, adopt: []string{"cryptobot", "yookassa"},
			became: []string{"cryptobot moved settings_unreadable getmikan/cryptobot installing", moved("yookassa", "on")},
			wanted: []string{"cryptobot", "yookassa"}, paid: []string{"cryptobot", "yookassa"}},
		"the database alone restored": {schema: 98, files: []string{"shop.sql"}, restored: true, adopt: []string{"telegram", "yookassa"},
			became: []string{"cardlink leftover", "cryptobot leftover", "platega leftover", "rollypay leftover", moved("telegram"), "tribute leftover", moved("yookassa", "on")},
			wanted: []string{"telegram", "yookassa"}, found: 1, paid: []string{"yookassa"}, unpaid: []string{"cryptobot"}, cursor: "1 3 3"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newStateWorld(t, c.schema, c.files...)
			theirs := `SELECT concat_ws(E'\n', (SELECT string_agg(p::TEXT, E'\n' ORDER BY p.id) FROM payments p), (SELECT string_agg(u::TEXT, E'\n' ORDER BY u.id) FROM users u),
				(SELECT string_agg(a::TEXT, E'\n' ORDER BY a.update_id) FROM addon_updates a), (SELECT string_agg(e::TEXT, E'\n' ORDER BY e.id) FROM addon_events e),
				(SELECT string_agg(s::TEXT, E'\n' ORDER BY s.key) FROM settings s WHERE NOT starts_with(s.key, 'addon.')))`
			before := w.text(theirs)
			had := w.had()
			if had.kv.credentials != c.found {
				t.Errorf("%d credentials in the KVs before the move, want %d", had.kv.credentials, c.found)
			}
			if len(w.leaks()) == 0 {
				t.Error("no credential is found where the addons of before had them")
			}
			if w.round(false) || w.mark().State != StateNeedPlan {
				t.Errorf("without a plan the mark is %+v", w.mark())
			}
			for _, iid := range slices.Concat(c.paid, c.unpaid) {
				if !w.known(iid) {
					t.Errorf("the provider of %s is told there is no such address before the move", iid)
				}
			}

			p := w.planOf('a', c.adopt, nil, c.stop...)
			p.OldBridge = &PlanBridge{Subnet: bridge}
			if c.restored {
				p.Basis = BasisRestore
				for i := range p.Adopt {
					p.Adopt[i].From = nil
				}
			}
			w.host(p)
			if !w.round(false) || w.r.Pending() || w.hasPlan() {
				t.Errorf("the move is not over: pending %t, a plan %t", w.r.Pending(), w.hasPlan())
			}
			if got := w.became(); !slices.Equal(got, c.became) {
				t.Errorf("the addons became\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.became, "\n"))
			}
			if mark := w.mark(); mark.State != StateDone || mark.PlanID != p.ID {
				t.Errorf("the mark is %+v", mark)
			}
			if got := w.wanted(); !slices.Equal(got, c.wanted) {
				t.Errorf("want.json has %q, want %q", got, c.wanted)
			}
			for _, iid := range c.paid {
				if !w.known(iid) {
					t.Errorf("the provider of %s is told there is no such address after the move", iid)
				}
			}
			for _, iid := range c.unpaid {
				if w.known(iid) {
					t.Errorf("the provider of %s, which is gone, is told to come again", iid)
				}
			}
			want(t, "the webhooks that are off for it", w.text(`SELECT COALESCE(string_agg(name || ' ' || disabled_iid, ', ' ORDER BY id), '') FROM webhook_endpoints WHERE disabled_reason <> ''`), c.off)
			if c.cursor != "" {
				want(t, "the place of the bot in the feed", w.cursor("telegram"), c.cursor)
			}
			if after := w.text(theirs); after != before {
				t.Errorf("what is not the addons' changed from\n%s\nto\n%s", before, after)
			}
			w.wantNoLeak(c.unpaid)
			w.wantCarried(had)

			settled := w.snapshot()
			w.begin()
			if !w.round(false) {
				t.Error("the move is not over for a panel that starts again")
			}
			w.wantSame(settled)
		})
	}
}

// wantNoLeak: the adapters of gone alone have their keys in the open still, in the settings they left.
func (w *stateWorld) wantNoLeak(gone []string) {
	w.t.Helper()
	left := strings.Split(w.text(`SELECT COALESCE(string_agg(substr(s.key, 7), ' '), '') FROM settings s JOIN addon_migrations m ON s.key = 'addon.' || m.iid WHERE m.outcome = 'leftover'`), " ")
	for _, iid := range gone {
		if !slices.Contains(left, iid) {
			w.t.Errorf("%s left no settings", iid)
		}
	}
	for _, leak := range w.leaks() {
		iid, _, _ := strings.Cut(leak, "_")
		if !strings.HasSuffix(leak, " in settings") || !slices.Contains(left, iid) {
			w.t.Error(leak)
		}
	}
	if n := w.credentialsInKV(); n != 0 {
		w.t.Errorf("%d credentials are left in the KVs", n)
	}
}

// An official adapter that has no version of v3 at the update stops, and its key waits in the settings. When
// the version comes, the admin installs it over the stopped one, and nothing of the key is left in the open.
func TestAnAdapterWhoseVersionComesLater(t *testing.T) {
	w := newStateWorld(t, 98, "shop.sql")
	had := w.had()
	p := w.planOf('a', []string{"cryptobot", "platega", "rollypay", "telegram", "tribute", "yookassa"}, nil,
		PlanStop{IID: "cardlink", Protocol: 1, Version: "1.0.0", Kind: "payment", Image: "ghcr.io/getmikan/adapter-cardlink"})
	w.host(p)
	if !w.round(false) {
		t.Fatal("the move is not over")
	}
	want(t, "at the update", w.became()[0], "cardlink stopped getmikan/cardlink stopped")
	if got := w.leaks(); !slices.Equal(got, []string{"cardlink_key in settings"}) || !w.known("cardlink") {
		t.Errorf("in the open: %q, its provider is told to come again: %t", got, w.known("cardlink"))
	}
	if err := w.approveKept("cardlink", v3install.KeptData{Transfer: "cardlink"}); err != nil {
		t.Fatal(err)
	}
	want(t, "with its version", w.became()[0], "cardlink replaced getmikan/cardlink installing off")
	w.wantNoLeak(nil)
	w.wantCarried(had)
}
