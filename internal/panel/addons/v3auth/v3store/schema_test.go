package v3store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
)

// schemaCase is a statement migration 0105 refuses, by the constraint that refuses it.
type schemaCase struct {
	name, query string
	args        []any
	constraint  string
}

// Each constraint of 0105 refuses its bad row on its own: every statement below breaks one
// rule of a valid installation, its manifest, its grant and its runtime.
func TestSchemaRefusesBadRows(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil)
	exec(t, st, `INSERT INTO addon_runtime (iid) VALUES ('subs')`)
	exec(t, st, `INSERT INTO admins (id, username, password_hash, created_at) VALUES (1, 'owner', 'x', 1)`)
	source := addSource(t, st)
	manifest := addManifest(t, st, "acme/subs", "1.4.0")
	cases := slices.Concat(installCases(source), trustCases(source), manifestCases(), fingerprintCases(), grantCases(manifest), runtimeCases())
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := st.DB.ExecContext(context.Background(), c.query, c.args...)
			if name := constraintOf(err); name != c.constraint {
				t.Fatalf("%s: %v (constraint %q), want refused by %s", c.query, err, name, c.constraint)
			}
		})
	}
}

func installCases(source int64) []schemaCase {
	return []schemaCase{
		{"a state outside §11.4", `UPDATE addon_installs SET state = 'paused'`, nil, "addon_installs_state_check"},
		{"degraded, which the panel works out and never stores", `UPDATE addon_installs SET state = 'degraded'`, nil, "addon_installs_state_check"},
		{"a source of no kind", `UPDATE addon_installs SET source_kind = 'mirror'`, nil, "addon_installs_source_kind_check"},
		{"a source without its id", `UPDATE addon_installs SET source_kind = 'source'`, nil, "addon_installs_source"},
		{"the id of a source on the registry's", `UPDATE addon_installs SET source_id = $1`, []any{source}, "addon_installs_source"},
		{"protocol 3 without its manifest", `UPDATE addon_installs SET manifest_sha256 = NULL`, nil, "addon_installs_manifest"},
		{"removed without the time", `UPDATE addon_installs SET state = 'removed'`, nil, "addon_installs_removed"},
		{"a running one with a time of removal", `UPDATE addon_installs SET removed_at = 1`, nil, "addon_installs_removed"},
		{"a key of handles not of 32 bytes", `UPDATE addon_installs SET handle_key = $1`, []any{make([]byte, 31)}, "addon_installs_handle_key_check"},
	}
}

// trustCases break what an installation of protocol 3 is by where it came from (§2.5, §3.2):
// only the admin's own one of the namespace local goes without a publisher's key, and the
// source gives the tier, never the manifest.
func trustCases(source int64) []schemaCase {
	return []schemaCase{
		{"an unsigned one from the registry", `UPDATE addon_installs SET publisher_fp = ''`, nil, "addon_installs_unsigned"},
		{"an unsigned local one outside local/", `UPDATE addon_installs SET publisher_fp = '', tier = 'local', source_kind = 'local'`, nil,
			"addon_installs_unsigned"},
		{"a signed one of local/", `UPDATE addon_installs SET ref = 'local/subs', tier = 'local', source_kind = 'local'`, nil, "addon_installs_unsigned"},
		{"official from the registry", `UPDATE addon_installs SET tier = 'official'`, nil, "addon_installs_tier"},
		{"local from the registry", `UPDATE addon_installs SET tier = 'local'`, nil, "addon_installs_tier"},
		{"core, the panel's own code", `UPDATE addon_installs SET tier = 'core'`, nil, "addon_installs_tier"},
		{"a local one of the registry's tier", `UPDATE addon_installs SET source_kind = 'local'`, nil, "addon_installs_tier"},
		{"verified from a source", `UPDATE addon_installs SET tier = 'verified', source_kind = 'source', source_id = $1`, []any{source},
			"addon_installs_tier"},
		{"getmikan from the registry", `UPDATE addon_installs SET ref = 'getmikan/subs'`, nil, "addon_installs_official"},
		{"another namespace from the catalog", `UPDATE addon_installs SET tier = 'official', source_kind = 'catalog'`, nil,
			"addon_installs_official"},
	}
}

func manifestCases() []schemaCase {
	big := []byte(`{"pad": "` + strings.Repeat("x", 65536) + `"}`)
	bare := []byte(`{"ref": "acme/bare"}`)
	return []schemaCase{
		{"a manifest over 64 KiB", `INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES ($1, $2, 'local/big', '1.0.0', 1)`,
			[]any{sha256Hex(big), big}, "addon_manifests_body_check"},
		{"bytes of another sha256", `INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (repeat('0', 64), '{}', 'local/odd', '1.0.0', 1)`,
			nil, "addon_manifests_sha256"},
		{"a ref of no publisher", `UPDATE addon_manifests SET ref = 'subs'`, nil, "addon_manifests_ref_check"},
		{"a signature not of 64 bytes", `UPDATE addon_manifests SET sig = $1`, []any{make([]byte, 63)}, "addon_manifests_sig_check"},
		{"a signature without a key", `UPDATE addon_manifests SET publisher_fp = '', ref = 'local/subs'`, nil, "addon_manifests_signed"},
		{"a key without a signature", `UPDATE addon_manifests SET sig = NULL`, nil, "addon_manifests_signed"},
		{"an unsigned manifest outside local/", `INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES ($1, $2, 'acme/bare', '1.0.0', 1)`,
			[]any{sha256Hex(bare), bare}, "addon_manifests_unsigned"},
		{"a signed manifest of local/", `UPDATE addon_manifests SET ref = 'local/subs'`, nil, "addon_manifests_unsigned"},
		{"other bytes of a signed version", `INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
			VALUES ($1, $2, $3, 'acme/subs', '1.4.0', $4, 1)`,
			[]any{sha256Hex([]byte(`{"swapped": true}`)), []byte(`{"swapped": true}`), make([]byte, 64), publisherFP}, "addon_manifests_signed_version"},
	}
}

// fingerprintCases break the one form of a key's fingerprint (§2.3) in a manifest and in an
// installation, of protocol 2 as well: a revocation by revoked_keys[].fp matches the string,
// so another form, the hex groups of v2 above all, would be a key no revocation reaches.
func fingerprintCases() []schemaCase {
	var cases []schemaCase
	for _, bad := range []struct{ what, fp string }{
		{"hex groups of v2", "ab:cd:ef:01:23:45:67:89"},
		{"no prefix", publisherFP[len("SHA256:"):]},
		{"the prefix in lower case", "sha256:" + publisherFP[len("SHA256:"):]},
		{"padding", publisherFP + "="},
		{"a character short", publisherFP[:len(publisherFP)-1]},
		{"a character more", publisherFP + "A"},
		{"base64url", "SHA256:" + strings.Repeat("-", 42) + "A"},
		{"bits past the 256", publisherFP[:len(publisherFP)-1] + "R"},
	} {
		cases = append(cases,
			schemaCase{"a manifest's key of " + bad.what, `UPDATE addon_manifests SET publisher_fp = $1`, []any{bad.fp}, "addon_manifests_publisher_fp"},
			schemaCase{"an installation's key of " + bad.what, `UPDATE addon_installs SET publisher_fp = $1`, []any{bad.fp}, "addon_installs_publisher_fp"},
			schemaCase{"a key of " + bad.what + " of protocol 2", `UPDATE addon_installs SET publisher_fp = $1, protocol = 2`, []any{bad.fp},
				"addon_installs_publisher_fp"})
	}
	return cases
}

// grantCases break the grant of the current build; manifest is the one it was approved with.
func grantCases(manifest string) []schemaCase {
	insert := `INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at)
		VALUES ('subs', $1, 1, 'active', 'sha256:other', $2, repeat('c', 64), 1)`
	segments := `UPDATE addon_grants_v3 SET segments = $1`
	return []schemaCase{
		{"a third slot", insert, []any{"previous", manifest}, "addon_grants_v3_slot_check"},
		{"a second current", insert, []any{"current", manifest}, "addon_grants_v3_pkey"},
		{"suspended without a reason", `UPDATE addon_grants_v3 SET state = 'suspended', suspended_at = 1`, nil, "addon_grants_v3_suspension"},
		{"active with a reason", `UPDATE addon_grants_v3 SET suspend_reason = 'admin'`, nil, "addon_grants_v3_suspension"},
		{"a reason outside the list", `UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'bored', suspended_at = 1`, nil,
			"addon_grants_v3_suspend_reason_check"},
		{"suspended without the time", `UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin'`, nil, "addon_grants_v3_suspended_at"},
		{"an active one with a time of suspension", `UPDATE addon_grants_v3 SET suspended_at = 1`, nil, "addon_grants_v3_suspended_at"},
		{"an active one with who suspended it", `UPDATE addon_grants_v3 SET suspended_by = 1`, nil, "addon_grants_v3_suspended_by"},
		{"a grant of no build", `UPDATE addon_grants_v3 SET digest = ''`, nil, "addon_grants_v3_digest_check"},
		{"a consent of another form", `UPDATE addon_grants_v3 SET consent_sha256 = 'c0ff'`, nil, "addon_grants_v3_consent_sha256_check"},
		{"inactive not a list", `UPDATE addon_grants_v3 SET inactive = '{}'`, nil, "addon_grants_v3_inactive_check"},
		{"a bundle of another form", `UPDATE addon_grants_v3 SET ui_bundle = 'bundle.tar'`, nil, "addon_grants_v3_ui_bundle_check"},
		{"segments not by scope", segments, []any{`[]`}, "addon_grants_v3_segments_check"},
		{"an empty segment", segments, []any{`{"users:read": {}}`}, "addon_grants_v3_segment_not_empty"},
		{"a segment of empty lists", segments, []any{`{"users:read": {"tariffs": [], "tags": []}}`}, "addon_grants_v3_segment_not_empty"},
		{"an empty segment beside one", segments, []any{`{"users:read": {"tariffs": [3]}, "users:grant": {}}`}, "addon_grants_v3_segment_not_empty"},
		{"a segment that is no predicate", segments, []any{`{"users:read": []}`}, "addon_grants_v3_segment_not_empty"},
		{"a segment of nothing", segments, []any{`{"users:read": null}`}, "addon_grants_v3_segment_not_empty"},
	}
}

func runtimeCases() []schemaCase {
	return []schemaCase{
		{"a rev seen below zero", `UPDATE addon_runtime SET grant_rev_seen = -1`, nil, "addon_runtime_grant_rev_seen_check"},
		{"failures below zero", `UPDATE addon_runtime SET migrate_failures = -1`, nil, "addon_runtime_migrate_failures_check"},
		{"settings of a rev below zero", `UPDATE addon_runtime SET settings_rev_due = -1`, nil, "addon_runtime_settings_rev_due_check"},
		{"a status no addon reports", `UPDATE addon_runtime SET reported_status = 'warn'`, nil, "addon_runtime_reported_status_check"},
		{"a message not by language", `UPDATE addon_runtime SET reported_message = '[]'`, nil, "addon_runtime_reported_message_check"},
		{"a check of no outcome", `UPDATE addon_runtime SET check_status = 'maybe'`, nil, "addon_runtime_check_status_check"},
		{"problems not a list", `UPDATE addon_runtime SET check_problems = '{}'`, nil, "addon_runtime_check_problems_check"},
	}
}

// What the constraints let through: the build of an update in the slot next, the admin's own
// unsigned addon rebuilt at one version and running, a segment by annotations alone (§4.1),
// official from the catalog, and an installation of v2 without a key that step 10 keeps
// stopped (§16.6): the rules of protocol 3 are not its.
func TestSchemaTakesGoodRows(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil)
	next := addManifest(t, st, "acme/subs", "1.5.0")
	exec(t, st, `INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at)
		VALUES ('subs', 'next', 8, 'active', 'sha256:next', $1, repeat('d', 64), 2)`, next)
	exec(t, st, `UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'emergency_stop', suspended_at = 5 WHERE slot = 'next'`)
	exec(t, st, `UPDATE addon_grants_v3 SET segments = '{"users:read": {"annotations": {"x.acme.vip": "1"}}, "users:grant": {"states": ["active"]}}'`)
	addLocalManifest(t, st, "dev", 1)
	addLocalInstall(t, st, "dev", addLocalManifest(t, st, "dev", 2))
	exec(t, st, `INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, source_kind, state, created_at, updated_at)
		VALUES ('legacy', 'looksmm/legacy', 'community', 2, '2.1.0', '', 'registry', 'stopped', 1, 1)`)
	exec(t, st, `UPDATE addon_installs SET ref = 'getmikan/subs', tier = 'official', source_kind = 'catalog' WHERE iid = 'subs'`)
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = 9, handle_key = $1 WHERE iid = 'subs'`, make([]byte, 32))
}

// A source holds the installations it brought while they live, so the admin removes the addon
// before its source. A removed one lets it go: what it keeps 30 days needs no source, and the
// same pair installing again names its source anew (§9.4).
func TestSchemaLetsARemovedInstallationGoOfItsSource(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	addInstall(t, st, "subs", 3)
	source := addSource(t, st)
	exec(t, st, `UPDATE addon_installs SET source_kind = 'source', source_id = $1`, source)
	_, err := st.DB.ExecContext(ctx, `DELETE FROM addon_sources WHERE id = $1`, source)
	if name := constraintOf(err); name != "addon_installs_source" {
		t.Fatalf("the source of a running installation removed: %v (constraint %q)", err, name)
	}
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = 9`)
	exec(t, st, `DELETE FROM addon_sources WHERE id = $1`, source)
	var kind string
	var id sql.NullInt64
	if err := st.DB.QueryRowContext(ctx, `SELECT source_kind, source_id FROM addon_installs WHERE iid = 'subs'`).Scan(&kind, &id); err != nil {
		t.Fatal(err)
	}
	if kind != "source" || id.Valid {
		t.Fatalf("the removed installation after its source went: %s %v, want source without an id", kind, id)
	}
}

// The schema stores a predicate only as json.Marshal of a Segment writes it, and only when
// something in it narrows: an empty predicate opens every subscription (§4.1). encoding/json
// takes a key in any case, folding ſ into s as well, and a null for no list, so a key that is
// not one of Segment's own names, or a list that is no list, could leave Go an empty predicate
// where the check of 0105 saw one that narrows.
func TestSchemaStoresOnlyTheSegmentsGoReadsAsNarrowing(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil)
	for _, c := range []struct {
		predicate string
		stored    bool
	}{
		{`{}`, false},
		{`{"tariffs": []}`, false},
		{`{"tariffs": [], "groups": [], "folders": [], "tags": [], "states": []}`, false},
		{`{"annotations": {}}`, false},
		{`{"nodes": [1]}`, false},
		{`{"tariffs": [3]}`, true},
		{`{"groups": [1]}`, true},
		{`{"folders": [2]}`, true},
		{`{"tags": ["vip"]}`, true},
		{`{"states": ["active"]}`, true},
		{`{"annotations": {"x.acme.vip": "1"}}`, true},
		{`{"tariffs": [], "tags": ["vip"]}`, true},
		{`{"tariffs": null}`, false},
		{`{"tariffs": null, "groups": null, "folders": null, "tags": null, "states": null, "annotations": null}`, false},
		{`{"tariffs": [3], "Tariffs": null}`, false},
		{`{"tariffs": null, "Tariffs": [3]}`, false},
		{`{"annotations": {"x.acme.vip": "1"}, "Annotations": null}`, false},
		{`{"tags": ["vip"], "tagſ": null}`, false},
		{`{"Tariffs": [3]}`, false},
		{`{"tariffs": 3}`, false},
		{`{"annotations": [{"x.acme.vip": "1"}]}`, false},
		{`{"tariffs": [3], "tags": null}`, false},
		{`{"tariffs": [3], "nodes": [1]}`, false},
	} {
		var seg v3auth.Segment
		readErr := json.Unmarshal([]byte(c.predicate), &seg)
		if c.stored && (readErr != nil || seg.Empty()) {
			t.Fatalf("%s: Go reads it as no predicate (%v), yet the case has it stored", c.predicate, readErr)
		}
		if refused := setSegment(t, st, c.predicate); refused == c.stored {
			t.Errorf("%s: refused %t, want stored %t", c.predicate, refused, c.stored)
		}
		if readErr != nil {
			continue
		}
		// What Go read, written back as the consent writes it, is stored exactly when it narrows.
		written, err := json.Marshal(seg)
		if err != nil {
			t.Fatal(err)
		}
		if refused := setSegment(t, st, string(written)); refused != seg.Empty() {
			t.Errorf("%s written as %s: refused %t, Segment.Empty %t", c.predicate, written, refused, seg.Empty())
		}
	}
}

// Each field of Segment narrows on its own, so a predicate of one of them alone is stored: a
// field Segment gains has to be one the check of 0105 knows as well.
func TestSchemaTakesEveryFieldOfASegment(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil)
	fields := reflect.TypeFor[v3auth.Segment]()
	for i := range fields.NumField() {
		field := fields.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		var value reflect.Value
		switch field.Type.Kind() {
		case reflect.Slice:
			value = reflect.Append(reflect.MakeSlice(field.Type, 0, 1), reflect.Zero(field.Type.Elem()))
		case reflect.Map:
			value = reflect.MakeMap(field.Type)
			value.SetMapIndex(reflect.ValueOf("x.acme.vip"), reflect.ValueOf("1"))
		default:
			t.Fatalf("Segment.%s is a %s: say here how it narrows", field.Name, field.Type)
		}
		predicate, err := json.Marshal(map[string]any{name: value.Interface()})
		if err != nil {
			t.Fatal(err)
		}
		var seg v3auth.Segment
		if err := json.Unmarshal(predicate, &seg); err != nil || seg.Empty() {
			t.Errorf("%s: Segment.Empty %t, %v", predicate, seg.Empty(), err)
		}
		if refused := setSegment(t, st, string(predicate)); refused {
			t.Errorf("%s: refused", predicate)
		}
	}
}

// setSegment makes predicate the segment of users:read in the grant of subs; true when the
// check of segments refuses it.
func setSegment(t *testing.T, st *store.Store, predicate string) bool {
	t.Helper()
	_, err := st.DB.ExecContext(context.Background(), `UPDATE addon_grants_v3 SET segments = jsonb_build_object('users:read', $1::jsonb)`, predicate)
	refused := constraintOf(err) == "addon_grants_v3_segment_not_empty"
	if err != nil && !refused {
		t.Fatalf("%s: %v", predicate, err)
	}
	return refused
}

// constraintOf is the constraint a statement broke, "" when it broke none.
func constraintOf(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}
	return ""
}
