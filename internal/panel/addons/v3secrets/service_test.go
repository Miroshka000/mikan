package v3secrets

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// world is a database with the installations subs and shop, which run, and the admin 1.
type world struct {
	t   *testing.T
	st  *store.Store
	now time.Time
	// declared are the secrets as the manifest of every installation has them: nil, none goes anywhere.
	declared map[string]manifest.Secret
}

func newWorld(t *testing.T) *world {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, st: st, now: time.Unix(1_800_000_000, 0)}
	w.exec(`INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	w.exec(`INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
		VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/any', '1.0.0', 1)`)
	w.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT iid, 'local/' || iid, 'local', 3, '1.0.0', 'sha256:b', sha256, 'local', 'running', 1, 1
		FROM addon_manifests, unnest(ARRAY['subs', 'shop']) AS iid`)
	return w
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

func (w *world) count(query string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.st.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
	return n
}

// service is the panel's service of secrets with the master key of digits, without one for "".
func (w *world) service(digits string) *Service {
	w.t.Helper()
	var keys *Keyring
	if digits != "" {
		keys = testKeyring(w.t, digits)
	}
	return NewService(keys, v3store.NewSecrets(w.st.Q, func() time.Time { return w.now }))
}

// put enters values for iid by the admin 1 in a transaction of its own.
func (w *world) put(s *Service, iid string, values map[string]string) error {
	return w.st.Tx(context.Background(), func(q *db.Queries) error { return s.Put(context.Background(), q, iid, values, w.declared, 1) })
}

func (w *world) mustPut(s *Service, iid string, values map[string]string) {
	w.t.Helper()
	if err := w.put(s, iid, values); err != nil {
		w.t.Fatalf("put %q of %s: %v", slices.Sorted(maps.Keys(values)), iid, err)
	}
}

// wantState fails the test unless name of iid is in state, entered at the time of the world.
func (w *world) wantState(s *Service, iid, name string, state State) {
	w.t.Helper()
	got, err := s.State(context.Background(), iid, map[string]manifest.Secret{name: w.declared[name]})
	want := Status{State: state}
	if state != StateUnset {
		want.SetAt = w.now
	}
	if err != nil || len(got) != 1 || got[name].State != want.State || !got[name].SetAt.Equal(want.SetAt) {
		w.t.Errorf("%s of %s: %+v, %v; want %+v", name, iid, got, err, want)
	}
}

// wantUnset fails the test unless the value of name of iid is refused as one in state, because
// of cause.
func (w *world) wantUnset(s *Service, iid, name string, state State, cause error) {
	w.t.Helper()
	values, err := s.Values(context.Background(), iid, []string{name}, w.declared)
	var unset *UnsetError
	if !errors.As(err, &unset) || unset.Name != name || unset.State != state || values != nil {
		w.t.Errorf("value of %s of %s: %q, %v; want it %s", name, iid, values, err, state)
		return
	}
	if cause != nil && !errors.Is(err, cause) || cause == nil && errors.Unwrap(err) != nil {
		w.t.Errorf("value of %s of %s: %v; want the cause %v", name, iid, err, cause)
	}
}

// What the admin entered comes back by name, in the order asked, for its installation alone; its
// state tells that it is there, never what it is. A value entered again takes the place of the
// one before, and one cleared is as if never entered.
func TestServiceGivesWhatWasEntered(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s := w.service("0a")
	w.mustPut(s, "subs", map[string]string{"api_key": "первый", "hook": "second"})
	w.mustPut(s, "shop", map[string]string{"api_key": "the shop's"})
	if got, err := s.Values(ctx, "subs", []string{"hook", "api_key"}, nil); err != nil || !slices.Equal(got, []string{"second", "первый"}) {
		t.Errorf("values %q, %v", got, err)
	}
	if got, err := s.Values(ctx, "shop", []string{"api_key"}, nil); err != nil || !slices.Equal(got, []string{"the shop's"}) {
		t.Errorf("values of the shop %q, %v", got, err)
	}
	if got, err := s.Values(ctx, "subs", nil, nil); err != nil || len(got) != 0 {
		t.Errorf("no values asked: %q, %v", got, err)
	}
	w.wantState(s, "subs", "api_key", StateSet)
	w.wantState(s, "subs", "other", StateUnset)
	w.wantUnset(s, "subs", "other", StateUnset, nil)

	w.now = w.now.Add(time.Hour)
	w.mustPut(s, "subs", map[string]string{"api_key": "entered again"})
	if got, err := s.Values(ctx, "subs", []string{"api_key"}, nil); err != nil || got[0] != "entered again" {
		t.Errorf("after the second save %q, %v", got, err)
	}
	w.wantState(s, "subs", "api_key", StateSet)
	if err := w.st.Tx(ctx, func(q *db.Queries) error { return s.Clear(ctx, q, "subs", []string{"api_key"}, 1) }); err != nil {
		t.Fatal(err)
	}
	w.wantState(s, "subs", "api_key", StateUnset)
	w.wantState(s, "shop", "hook", StateUnset)
}

// A value is for what the manifest did with the secret as the admin entered it: one that sends it to
// another host or gives it to the addon has none, and one that does less has it (§9.3).
func TestValueIsForItsTermsAlone(t *testing.T) {
	w := newWorld(t)
	s := w.service("0a")
	in := &manifest.Inject{Header: "X-Key"}
	at := func(hosts ...string) manifest.Secret {
		secret := manifest.Secret{Inject: in}
		for _, host := range hosts {
			secret.Hosts = append(secret.Hosts, manifest.Value{Const: host})
		}
		return secret
	}
	entered, seen, elsewhere := at("api.acme.dev", "b.acme.dev"), at("api.acme.dev"), at("api.acme.dev", "b.acme.dev")
	seen.Delivery, elsewhere.Inject = manifest.DeliveryValue, &manifest.Inject{Query: "key"}
	w.declared = map[string]manifest.Secret{"api_key": entered}
	w.mustPut(s, "subs", map[string]string{"api_key": "a-long-key"})
	for name, c := range map[string]struct {
		asked manifest.Secret
		keeps bool
	}{
		"the same": {entered, true}, "one host less": {at("API.acme.dev"), true},
		"another host": {at("api.acme.dev", "evil.example.com"), false}, "the addon sees it": {seen, false}, "another place": {elsewhere, false},
	} {
		t.Run(name, func(t *testing.T) {
			w.t, w.declared = t, map[string]manifest.Secret{"api_key": c.asked}
			if !c.keeps {
				w.wantState(s, "subs", "api_key", StateUnset)
				w.wantUnset(s, "subs", "api_key", StateUnset, nil)
				return
			}
			w.wantState(s, "subs", "api_key", StateSet)
			if got, err := s.Values(t.Context(), "subs", []string{"api_key"}, w.declared); err != nil || got[0] != "a-long-key" {
				t.Errorf("%q, %v", got, err)
			}
		})
	}
}

// The value asked first that cannot be given is the one named, and none is given then: a request
// with half of its secrets does not go out.
func TestValuesAreAllOrNone(t *testing.T) {
	w := newWorld(t)
	s := w.service("0a")
	w.mustPut(s, "subs", map[string]string{"a": "1", "b": "2"})
	w.exec(`UPDATE addon_secrets SET key_id = repeat('f', 16) WHERE name = 'b'`)
	for _, c := range []struct {
		names []string
		first string
		state State
	}{
		{[]string{"a", "none", "b"}, "none", StateUnset},
		{[]string{"a", "b", "none"}, "b", StateReenter},
	} {
		got, err := s.Values(context.Background(), "subs", c.names, nil)
		var unset *UnsetError
		if !errors.As(err, &unset) || unset.Name != c.first || unset.State != c.state || got != nil {
			t.Errorf("%q: %q, %v; want %s of %q", c.names, got, err, c.state, c.first)
		}
	}
}

// A secret the panel cannot open asks to be entered again, whatever the reason: it has no key,
// another key encrypted it, or its bytes are not what they were, a row moved from another
// installation among them. What is kept stays: with the key back, the values are there again.
func TestWhatDoesNotOpenIsEnteredAgain(t *testing.T) {
	w := newWorld(t)
	s := w.service("0a")
	w.mustPut(s, "subs", map[string]string{"api_key": "a value", "hook": "another"})
	w.mustPut(s, "shop", map[string]string{"shop_key": "the shop's"})
	for _, c := range []struct {
		what    string
		service *Service
		cause   error
	}{
		{"no key", w.service(""), ErrUnavailable},
		{"another key", w.service("0b"), ErrUnknownKey},
	} {
		t.Run(c.what, func(t *testing.T) {
			w.wantState(c.service, "subs", "api_key", StateReenter)
			w.wantState(c.service, "subs", "none", StateUnset)
			w.wantUnset(c.service, "subs", "api_key", StateReenter, c.cause)
			w.wantUnset(c.service, "subs", "none", StateUnset, nil)
		})
	}

	w.exec(`UPDATE addon_secrets SET ciphertext = set_byte(ciphertext, 0, get_byte(ciphertext, 0) # 1) WHERE name = 'hook'`)
	w.wantState(s, "subs", "hook", StateReenter)
	w.wantUnset(s, "subs", "hook", StateReenter, ErrCorrupt)
	w.exec(`UPDATE addon_secrets SET iid = 'subs' WHERE name = 'shop_key'`)
	w.wantState(s, "subs", "shop_key", StateReenter)
	w.wantUnset(s, "subs", "shop_key", StateReenter, ErrCorrupt)

	w.wantState(s, "subs", "api_key", StateSet)
	if n := w.count(`SELECT count(*) FROM addon_secrets`); n != 3 {
		t.Errorf("%d of the 3 secrets left", n)
	}
}

// Without its key the panel keeps no secret (secrets_unavailable) and writes nothing of the save;
// a save without secrets passes, and what is there may still be cleared.
func TestWithoutAKeyNothingIsKept(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.mustPut(w.service("0a"), "subs", map[string]string{"api_key": "a value"})
	w.exec(`DELETE FROM audit_log`)
	s := w.service("")
	if err := w.put(s, "subs", map[string]string{"hook": "a value"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a save: %v", err)
	}
	if err := w.put(s, "subs", nil); err != nil {
		t.Errorf("a save without secrets: %v", err)
	}
	if n := w.count(`SELECT (SELECT count(*) FROM addon_secrets WHERE name = 'hook') + (SELECT count(*) FROM audit_log)`); n != 0 {
		t.Errorf("%d rows written", n)
	}
	if err := w.st.Tx(ctx, func(q *db.Queries) error { return s.Clear(ctx, q, "subs", []string{"api_key"}, 1) }); err != nil {
		t.Errorf("a clearing: %v", err)
	}
	w.wantState(s, "subs", "api_key", StateUnset)
}

// A removal erases the secrets at once (§9.4), and the same pair installed again within the 30
// days, which takes the row and the iid back, has none: neither the values nor that there were
// any. A save that comes after the removal is refused.
func TestRemovalErasesTheSecrets(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	s := w.service("0a")
	w.mustPut(s, "subs", map[string]string{"api_key": "a value"})
	w.mustPut(s, "shop", map[string]string{"api_key": "the shop's"})
	grants := v3store.NewGrants(v3auth.Hooks{}, v3store.NewHostTable(), func() time.Time { return w.now })
	if err := w.st.Tx(ctx, func(q *db.Queries) error {
		_, err := grants.Remove(ctx, q, "subs", 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.put(s, "subs", map[string]string{"api_key": "late"}); !errors.Is(err, v3auth.ErrNotFound) {
		t.Errorf("a save after the removal: %v", err)
	}
	if n := w.count(`SELECT count(*) FROM addon_secrets WHERE iid = 'subs'`); n != 0 {
		t.Errorf("%d secrets after the removal", n)
	}

	var back v3store.IIDPick
	if err := w.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		back, err = v3store.PickIID(ctx, q, v3store.IIDRequest{Ref: "local/subs", SourceKind: v3auth.SourceLocal},
			func() time.Time { return w.now.Add(29 * 24 * time.Hour) })
		return err
	}); err != nil || back != (v3store.IIDPick{IID: "subs", Removed: true}) {
		t.Fatalf("the pair installed again: %+v, %v", back, err)
	}
	w.exec(`UPDATE addon_installs SET state = 'installing', removed_at = NULL WHERE iid = 'subs'`)
	w.wantState(s, "subs", "api_key", StateUnset)
	w.wantUnset(s, "subs", "api_key", StateUnset, nil)
	w.wantState(s, "shop", "api_key", StateSet)
}

// A secret without a value to use tells why in the contract's words, which the addon reads in
// errors[0].value: they are the values of secret_unset in errors.yaml, no more and no fewer.
func TestTheStatesOfAnUnsetSecretAreTheContracts(t *testing.T) {
	var contract []string
	for _, v := range spec.Errors[string(addonauth.CodeSecretUnset)].Values {
		contract = append(contract, v.Name)
	}
	slices.Sort(contract)
	if want := []string{string(StateReenter), string(StateUnset)}; !slices.Equal(contract, want) {
		t.Errorf("errors.yaml has %q for secret_unset, the service %q", contract, want)
	}
}

// The panel counts, as it starts, the secrets it has no key for: another key's by installation,
// and with no key of its own all of them.
func TestUnreadableCountsWhatTheKeyDoesNotFit(t *testing.T) {
	w := newWorld(t)
	w.mustPut(w.service("0a"), "subs", map[string]string{"a": "1", "b": "2"})
	w.mustPut(w.service("0b"), "subs", map[string]string{"c": "3"})
	w.mustPut(w.service("0b"), "shop", map[string]string{"a": "4"})
	for digits, want := range map[string]map[string]int64{
		"0a": {"subs": 1, "shop": 1},
		"0b": {"subs": 2},
		"0c": {"subs": 3, "shop": 1},
		"":   {"subs": 3, "shop": 1},
	} {
		if got, err := w.service(digits).Unreadable(context.Background()); err != nil || !maps.Equal(got, want) {
			t.Errorf("by the key %q: %v, %v; want %v", digits, got, err, want)
		}
	}
	w.exec(`DELETE FROM addon_secrets`)
	if got, err := w.service("").Unreadable(context.Background()); err != nil || len(got) != 0 {
		t.Errorf("no secrets: %v, %v", got, err)
	}
}

// databaseText is every row of every table as PostgreSQL writes it, bytes in hex.
func (w *world) databaseText() string {
	w.t.Helper()
	ctx := context.Background()
	rows, err := w.st.DB.QueryContext(ctx, `SELECT quote_ident(table_name) FROM information_schema.tables WHERE table_schema = current_schema()`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			w.t.Fatal(err)
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	var text strings.Builder
	for _, table := range tables {
		var all string
		if err := w.st.DB.QueryRowContext(ctx, `SELECT coalesce(string_agg(t::TEXT, E'\n'), '') FROM `+table+` t`).Scan(&all); err != nil {
			w.t.Fatalf("%s: %v", table, err)
		}
		text.WriteString(all)
	}
	return text.String()
}

// The value of a secret is nowhere but in the answer to who asked for it: not in the database as
// a text or as bytes, the journal of the admins' actions among its tables, and not in an error,
// whatever went wrong.
func TestTheValueIsNowhereElse(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	const value = "a-value-to-look-for"
	forms := map[string]string{"as it is": value, "in hex": hex.EncodeToString([]byte(value)),
		"in base64": strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(value)), "=")}
	s := w.service("0a")
	w.mustPut(s, "subs", map[string]string{"api_key": value})
	w.mustPut(s, "subs", map[string]string{"api_key": value, "hook": "x" + value})
	if err := w.st.Tx(ctx, func(q *db.Queries) error { return s.Clear(ctx, q, "subs", []string{"hook"}, 1) }); err != nil {
		t.Fatal(err)
	}
	text := w.databaseText()
	for form, piece := range forms {
		if strings.Contains(text, piece) {
			t.Errorf("the database has the value %s", form)
		}
	}
	// The search does see what is there: the ciphertext, and the lines of the journal.
	var kept string
	if err := w.st.DB.QueryRowContext(ctx, `SELECT encode(ciphertext, 'hex') FROM addon_secrets`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, kept) || !strings.Contains(text, "addon.secret_set") || !strings.Contains(text, "addon.secret_cleared") {
		t.Error("the search does not see what the database has")
	}

	errs := map[string]error{
		"no key":              w.put(w.service(""), "subs", map[string]string{"api_key": value}),
		"no installation":     w.put(s, "none", map[string]string{"api_key": value}),
		"a name of no secret": w.put(s, "subs", map[string]string{"NO NAME": value}),
		"too long":            w.put(s, "subs", map[string]string{"api_key": strings.Repeat(value, egress.SecretValueMaxBytes)}),
	}
	_, errs["another key"] = w.service("0b").Values(ctx, "subs", []string{"api_key"}, nil)
	w.exec(`UPDATE addon_secrets SET ciphertext = substr(ciphertext, 1, 17)`)
	_, errs["changed bytes"] = s.Values(ctx, "subs", []string{"api_key"}, nil)
	for what, err := range errs {
		if err == nil {
			t.Errorf("%s: no error", what)
			continue
		}
		for form, piece := range forms {
			if strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), piece) {
				t.Errorf("%s: the error has the value %s: %v", what, form, err)
			}
		}
	}
}

// Of the secrets installations declare, those without a value to use are told with why, for all of the
// installations at once; one that was entered and does not open is not one that is there.
func TestMissing(t *testing.T) {
	w := newWorld(t)
	w.mustPut(w.service("0a"), "subs", map[string]string{"old": "a value"})
	s := w.service("0b")
	w.mustPut(s, "subs", map[string]string{"key": "a value", "broken": "a value", "wider": "a value", "undeclared": "a value"})
	w.mustPut(s, "shop", map[string]string{"key": "a value"})
	w.exec(`UPDATE addon_secrets SET ciphertext = set_byte(ciphertext, 0, get_byte(ciphertext, 0) # 1) WHERE name = 'broken'`)
	got, err := s.Missing(context.Background(), map[string]map[string]manifest.Secret{
		"subs": {"key": {}, "old": {}, "broken": {}, "none": {}, "wider": {Hosts: []manifest.Value{{Const: "api.example.com"}}}}, "shop": {"key": {}}, "nobody": {"key": {}}})
	want := map[string]map[string]State{
		"subs":   {"old": StateReenter, "broken": StateReenter, "none": StateUnset, "wider": StateUnset},
		"nobody": {"key": StateUnset},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v; want %v", got, err, want)
	}
}
