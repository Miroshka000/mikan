package v3store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"mikan/internal/panel/addons/v3auth"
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
	cases := slices.Concat(installCases(source), manifestCases(), grantCases(manifest), runtimeCases())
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
		{"a source of no kind", `UPDATE addon_installs SET source_kind = 'mirror'`, nil, "addon_installs_source_kind_check"},
		{"a source without its id", `UPDATE addon_installs SET source_kind = 'source'`, nil, "addon_installs_source"},
		{"the id of a source on the registry's", `UPDATE addon_installs SET source_id = $1`, []any{source}, "addon_installs_source"},
		{"protocol 3 without its manifest", `UPDATE addon_installs SET manifest_sha256 = NULL`, nil, "addon_installs_manifest"},
		{"removed without the time", `UPDATE addon_installs SET state = 'removed'`, nil, "addon_installs_removed"},
		{"a running one with a time of removal", `UPDATE addon_installs SET removed_at = 1`, nil, "addon_installs_removed"},
		{"a key of handles not of 32 bytes", `UPDATE addon_installs SET handle_key = $1`, []any{make([]byte, 31)}, "addon_installs_handle_key_check"},
	}
}

func manifestCases() []schemaCase {
	big := []byte(`{"pad": "` + strings.Repeat("x", 65536) + `"}`)
	return []schemaCase{
		{"a manifest over 64 KiB", `INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES ($1, $2, 'local/big', '1.0.0', 1)`,
			[]any{sha256Hex(big), big}, "addon_manifests_body_check"},
		{"bytes of another sha256", `INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES (repeat('0', 64), '{}', 'local/odd', '1.0.0', 1)`,
			nil, "addon_manifests_sha256"},
		{"a ref of no publisher", `UPDATE addon_manifests SET ref = 'subs'`, nil, "addon_manifests_ref_check"},
		{"a signature not of 64 bytes", `UPDATE addon_manifests SET sig = $1`, []any{make([]byte, 63)}, "addon_manifests_sig_check"},
		{"a signature without a key", `UPDATE addon_manifests SET publisher_fp = ''`, nil, "addon_manifests_signed"},
		{"a key without a signature", `UPDATE addon_manifests SET sig = NULL`, nil, "addon_manifests_signed"},
		{"other bytes of a signed version", `INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at)
			VALUES ($1, $2, $3, 'acme/subs', '1.4.0', 'SHA256:fp', 1)`,
			[]any{sha256Hex([]byte(`{"swapped": true}`)), []byte(`{"swapped": true}`), make([]byte, 64)}, "addon_manifests_signed_version"},
	}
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
		{"a message not by language", `UPDATE addon_runtime SET reported_message = '[]'`, nil, "addon_runtime_reported_message_check"},
		{"a check of no outcome", `UPDATE addon_runtime SET check_status = 'maybe'`, nil, "addon_runtime_check_status_check"},
		{"problems not a list", `UPDATE addon_runtime SET check_problems = '{}'`, nil, "addon_runtime_check_problems_check"},
	}
}

// What the constraints let through: the build of an update in the slot next, an unsigned
// local manifest rebuilt at one version, a segment by annotations alone (§4.1).
func TestSchemaTakesGoodRows(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil)
	next := addManifest(t, st, "acme/subs", "1.5.0")
	exec(t, st, `INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at)
		VALUES ('subs', 'next', 8, 'active', 'sha256:next', $1, repeat('d', 64), 2)`, next)
	exec(t, st, `UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'emergency_stop', suspended_at = 5 WHERE slot = 'next'`)
	exec(t, st, `UPDATE addon_grants_v3 SET segments = '{"users:read": {"annotations": {"x.acme.vip": "1"}}, "users:grant": {"states": ["active"]}}'`)
	for _, body := range []string{`{"build": 1}`, `{"build": 2}`} {
		exec(t, st, `INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES ($1, $2, 'local/dev', '0.1.0', 1)`,
			sha256Hex([]byte(body)), []byte(body))
	}
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = 9, handle_key = $1`, make([]byte, 32))
}

// The schema refuses a predicate exactly when Segment.Empty reports it: what the consent may
// not store is what the resolver must not match, as a list left empty narrows nothing (§4.1).
func TestSchemaRefusesTheSegmentsGoCallsEmpty(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil)
	for _, predicate := range []string{
		`{}`, `{"tariffs": []}`, `{"tariffs": [], "groups": [], "folders": [], "tags": [], "states": []}`, `{"annotations": {}}`,
		`{"nodes": [1]}`, `{"tariffs": [3]}`, `{"groups": [1]}`, `{"folders": [2]}`, `{"tags": ["vip"]}`, `{"states": ["active"]}`,
		`{"annotations": {"x.acme.vip": "1"}}`, `{"tariffs": [], "tags": ["vip"]}`,
	} {
		var seg v3auth.Segment
		if err := json.Unmarshal([]byte(predicate), &seg); err != nil {
			t.Fatal(err)
		}
		_, err := st.DB.ExecContext(context.Background(), `UPDATE addon_grants_v3 SET segments = jsonb_build_object('users:read', $1::jsonb)`, predicate)
		refused := constraintOf(err) == "addon_grants_v3_segment_not_empty"
		if err != nil && !refused {
			t.Fatalf("%s: %v", predicate, err)
		}
		if refused != seg.Empty() {
			t.Errorf("%s: refused %t, Segment.Empty %t", predicate, refused, seg.Empty())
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
		if _, err := st.DB.ExecContext(context.Background(), `UPDATE addon_grants_v3 SET segments = jsonb_build_object('users:read', $1::jsonb)`, string(predicate)); err != nil {
			t.Errorf("%s: %v", predicate, err)
		}
	}
}

// constraintOf is the constraint a statement broke, "" when it broke none.
func constraintOf(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}
	return ""
}
