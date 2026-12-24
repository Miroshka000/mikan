package v3migrate

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

// outage is the database failing under the move: at its first statement of the name at, and from then on when
// the panel is gone with it.
type outage struct {
	at      string
	gone    bool
	failing bool
	// met are the statements the move has made, each once, in order. nil: nothing is noted or fails.
	met []string
}

var errOutage = errors.New("the database is gone")

func (o *outage) fault(query string) error {
	if o.met == nil {
		return nil
	}
	name := statementName(query)
	first := !slices.Contains(o.met, name)
	if first {
		o.met = append(o.met, name)
	}
	if first && name == o.at || o.failing && o.gone {
		o.failing = true
		return errOutage
	}
	return nil
}

// statementName is what sqlc calls query, or its first words.
func statementName(query string) string {
	if name, ok := strings.CutPrefix(query, "-- name: "); ok {
		return strings.Fields(name)[0]
	}
	return strings.Join(strings.Fields(query)[:1], " ")
}

// readsOnly are the statements that write nothing: cut off at one, the database is as it is before the next.
var readsOnly = regexp.MustCompile(`^(Get|List|Count|Had|Taken|Lock|Credscan|AddonHolderBesides)`)

// newOutageWorld is a shop of before v3 with a bot of the registry and the plan for it, over a database that
// fails as o says, and that database without failures. made is of fill.
func newOutageWorld(t *testing.T, o *outage, made map[string]string) (*stateWorld, *store.Store) {
	t.Helper()
	whole, err := storetest.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { whole.Close() })
	st, err := storetest.WithFault(t.Context(), whole, o.fault)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := settingsWorldOn(t, st)
	s.fill(made, "shop.sql", "registry.sql")
	w := stateWorldOn(moveWorldOn(s), made)
	p := w.planOf('a', []string{"telegram", "tribute", "yookassa"}, []string{"cardlink"}, PlanStop{IID: "subs", Protocol: 2, Kind: "bot", Listen: "127.0.0.1:18081"})
	p.Holder, p.OldBridge = HolderOfficial, &PlanBridge{Subnet: "172.18.0.0/16"}
	w.host(p)
	return w, whole
}

// after is all the move writes, by table, but for what is random or tells of the tries: the ids, the sealed
// bytes, the names given to the keys of a KV, the number of tries and the lines of a failure.
func (w *stateWorld) after() map[string]string {
	w.t.Helper()
	out := map[string]string{}
	for _, table := range w.tables() {
		if table == "sub_conn_version" { // it is a time, and the tables of the state move it
			continue
		}
		where := ""
		if table == "audit_log" {
			where = ` WHERE action <> 'addon.adoption_failed'`
		}
		out[table] = w.text(fmt.Sprintf(`SELECT COALESCE(string_agg(line, E'\n' ORDER BY line), '') FROM (
			SELECT regexp_replace((to_jsonb(t) - '{handle_key,nonce,ciphertext,attempts}'::TEXT[] - CASE WHEN '%[1]s' IN ('audit_log', 'addon_found_credentials') THEN 'id' ELSE '' END)::TEXT,
				'(removed-panel-credential-)[A-Za-z0-9]+', '\1', 'g') AS line FROM %[1]s t%[2]s) l`, table, where))
	}
	return out
}

// Wherever the database fails under the move, at whichever of its statements and whether the panel goes on or
// goes down with it, the move ends as one nothing befell, and nothing of the addons is lost or there twice.
func TestTheMoveEndsWhereverItIsCutOff(t *testing.T) {
	none, made := &outage{}, map[string]string{}
	whole, _ := newOutageWorld(t, none, made)
	none.met = []string{}
	if !whole.round(false) {
		t.Fatal("the move is not over")
	}
	statements := none.met
	none.met = nil
	wanted, mark := whole.after(), whole.mark()
	if len(statements) < 30 {
		t.Fatalf("the statements of the move are %q", statements)
	}
	for _, at := range slices.DeleteFunc(statements, readsOnly.MatchString) {
		for how, gone := range map[string]bool{"once": false, "for good": true} {
			t.Run(at+" "+how, func(t *testing.T) {
				t.Parallel()
				o := &outage{at: at, gone: gone}
				w, st := newOutageWorld(t, o, maps.Clone(made))
				o.met = []string{}
				_, err := w.r.round(t.Context(), false)
				if !o.failing {
					t.Fatal("the statement was not made")
				}
				o.met = nil
				if gone {
					if err == nil {
						t.Error("a panel without a database says the round is done")
					}
					next := moveWorldOn(settingsWorldOn(t, st))
					next.dir = w.dir
					w = stateWorldOn(next, w.made)
				}
				for rounds := 0; !w.round(false); rounds++ {
					if rounds == 3 {
						t.Fatalf("the move does not end:\n%s", strings.Join(w.became(), "\n"))
					}
				}
				got := w.after()
				for _, table := range slices.Sorted(maps.Keys(wanted)) {
					if got[table] != wanted[table] {
						t.Errorf("%s is\n%s\nwithout the outage it is\n%s", table, got[table], wanted[table])
					}
				}
				if got := w.mark(); got.State != StateDone || !maps.Equal(got.Installs, mark.Installs) || w.hasPlan() {
					t.Errorf("the mark is %+v, a plan is there: %t", got, w.hasPlan())
				}
				w.wantNoLeak(nil)
			})
		}
	}
}
