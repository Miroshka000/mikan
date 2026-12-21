package addonspec

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The breaking change detector of §4.5 and §14.2: in 3.x the contract only grows, so the
// current one is compared with the contract of the last release kept in history/. The signed
// documents of trust.yaml other than the manifest do not even grow: every panel reads the
// same file strictly, so a new shape is a new document with its own format and file (§2.3).
//
// history/3.N is a copy of spec/addons as released with addon-api 3.N: every YAML file,
// manifest.schema.json and trust/*.schema.json, in the same folders, byte for byte. The release PR of 3.N adds the
// new folder by copying spec/addons, and nothing in history/ changes between releases: a
// snapshot updated together with an edit would hide the break from this test. Older
// snapshots stay, the generator takes since of each element from them (§14.1).

// historyDir holds one snapshot a released addon-api minor, named by the version.
const historyDir = "history"

// acceptedBreaks are breaks released in a minor on purpose: a narrowing security fix with its
// own CHANGELOG item (§14.2). The key is the finding as this test prints it, the value the
// reason. The release that writes the next snapshot empties it.
var acceptedBreaks = map[string]string{}

func TestNoBreakingChangesSinceLastRelease(t *testing.T) {
	released, version := loadLatestSnapshot(t)
	if released == nil {
		// Before 3.0 ships the contract may still narrow; the release PR of 3.0 adds history/3.0.
		t.Skip("no released contract in history/ yet")
	}
	found := breakingChanges(released, load(t))
	for _, f := range found {
		if _, ok := acceptedBreaks[f]; !ok {
			t.Errorf("breaking change since %s: %s (3.x only adds, §14.2)", version, f)
		}
	}
	for f := range acceptedBreaks {
		if !slices.Contains(found, f) {
			t.Errorf("acceptedBreaks: %q is no longer found; remove it", f)
		}
	}
}

// loadLatestSnapshot loads the snapshot of the highest version in history/, or nil when no
// version has been released yet.
func loadLatestSnapshot(t *testing.T) (*Contract, string) {
	t.Helper()
	entries, err := os.ReadDir(historyDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ""
	}
	if err != nil {
		t.Fatalf("read %s: %v", historyDir, err)
	}
	latest, latestParts := "", []int(nil)
	for _, e := range entries {
		parts, err := versionParts(e.Name())
		if !e.IsDir() || err != nil {
			t.Fatalf("%s/%s: want only folders named by a version such as 3.0", historyDir, e.Name())
		}
		if slices.Compare(parts, latestParts) > 0 {
			latest, latestParts = e.Name(), parts
		}
	}
	if latest == "" {
		return nil, ""
	}
	c, err := LoadFS(os.DirFS(path.Join(historyDir, latest)))
	if err != nil {
		t.Fatalf("%s/%s: %v", historyDir, latest, err)
	}
	return c, latest
}

// versionParts reads a dotted version or phase such as 3, 3.0 or 3.1.
func versionParts(s string) ([]int, error) {
	var parts []int
	for _, p := range strings.Split(s, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, fmt.Errorf("version %q: %w", s, err)
		}
		parts = append(parts, n)
	}
	return parts, nil
}

// breakingChanges lists, sorted, what current takes away from what released promised. The
// signed documents of trust.yaml break in both directions: see trust and frozenSchema.
func breakingChanges(released, current *Contract) []string {
	r := &breakReport{}
	r.scopes(released.Scopes.Scopes, current.Scopes.Scopes)
	r.operations(operationRules(released), operationRules(current))
	r.events(released.Events, current.Events)
	r.errorCodes(released.Errors.Errors, current.Errors.Errors)
	r.points(released.Points.Points, current.Points.Points)
	r.contributions(released.Points, current.Points)
	r.hostFeatures(released.HostFeatures.Features, current.HostFeatures.Features)
	r.features(released.Features, current.Features)
	r.inbox(released.Inbox, current.Inbox)
	r.trust(released.Trust, current.Trust)
	r.schema(manifestSchemaFile, released.ManifestSchema, current.ManifestSchema)
	for _, name := range slices.Sorted(maps.Keys(released.TrustSchemas)) {
		cur, ok := current.TrustSchemas[name]
		if !ok {
			r.addf("%s: removed or renamed", name)
			continue
		}
		r.frozenSchema(name, released.TrustSchemas[name], cur)
	}
	slices.Sort(r.found)
	return r.found
}

// breakReport collects breaking changes, one line each.
type breakReport struct {
	found []string
}

func (r *breakReport) addf(format string, args ...any) {
	r.found = append(r.found, fmt.Sprintf(format, args...))
}

// narrowed reports the values of released that current no longer has.
func (r *breakReport) narrowed(where string, released, current []string) {
	var lost []string
	for _, v := range released {
		if !slices.Contains(current, v) {
			lost = append(lost, v)
		}
	}
	if len(lost) > 0 {
		r.addf("%s narrowed: %s dropped", where, strings.Join(lost, ", "))
	}
}

// changed reports a value that has to stay as released.
func (r *breakReport) changed(where, what, released, current string) {
	if released != current {
		r.addf("%s: %s changed from %q to %q", where, what, released, current)
	}
}

// tightened reports a requirement that appeared or changed; dropping one breaks no caller.
func (r *breakReport) tightened(where, what, released, current string) {
	if released != current && current != "" {
		r.addf("%s: %s became %q (was %q)", where, what, current, released)
	}
}

// phaseRaised reports an element that opens later than released: authors built on the earlier phase.
func (r *breakReport) phaseRaised(where, released, current string) {
	old, errOld := versionParts(released)
	cur, errCur := versionParts(current)
	if err := errors.Join(errOld, errCur); err != nil {
		r.addf("%s: phase unreadable: %v", where, err)
		return
	}
	if slices.Compare(cur, old) > 0 {
		r.addf("%s: phase raised from %s to %s", where, released, current)
	}
}

func (r *breakReport) scopes(released, current Ordered[Scope]) {
	for _, name := range released.Keys {
		where := "scope " + name
		cur, ok := current.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		old := released.Items[name]
		r.narrowed(where+" objects", old.Objects.Allowed, cur.Objects.Allowed)
		r.narrowed(where+" field classes", grantableClasses(old.Fields), grantableClasses(cur.Fields))
		r.narrowed(where+" tiers", old.Tiers, cur.Tiers)
		r.phaseRaised(where, old.Phase, cur.Phase)
	}
}

// fieldClasses are the classes a grant of the scope can get.
func grantableClasses(f FieldsSpec) []string {
	return append([]string{f.Base}, f.Optional...)
}

// operationRule is what an addon relies on in one operation. Operations of operations/ and
// addon_api.yaml share one index: an addon-only operation moves to operations/ once the
// panel routes it, and the move alone breaks nobody.
type operationRule struct {
	endpoint, scope, never, object, idempotency, interaction, rate string
}

func operationRules(c *Contract) map[string]operationRule {
	rules := map[string]operationRule{}
	for _, op := range c.AllOperations() {
		rules[op.Op] = operationRule{
			endpoint: op.Method + " " + op.Path, scope: op.Scope, never: op.Never,
			object: objectKey(op.Object), idempotency: op.Idempotency,
		}
	}
	for _, area := range c.AddonAPI.Areas {
		for _, op := range area.Operations {
			rules[op.Op] = operationRule{
				endpoint: op.Method + " " + op.Path, scope: op.Scope,
				idempotency: op.Idempotency, interaction: op.Interaction, rate: op.Rate,
			}
		}
	}
	return rules
}

func objectKey(o *ObjectRef) string {
	if o == nil {
		return ""
	}
	return fmt.Sprintf("%s %s (%s)", o.From, o.Name, o.Resource)
}

func (r *breakReport) operations(released, current map[string]operationRule) {
	for id, old := range released {
		where := "operation " + id
		cur, ok := current[id]
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		r.changed(where, "endpoint", old.endpoint, cur.endpoint)
		r.changed(where, "scope", old.scope, cur.scope)
		r.changed(where, "never", old.never, cur.never)
		r.changed(where, "object", old.object, cur.object)
		r.tightened(where, "idempotency", old.idempotency, cur.idempotency)
		r.tightened(where, "interaction", old.interaction, cur.interaction)
		// A protocol call that starts counting in mutations eats what the addon may change.
		if old.rate == RateProtocol && cur.rate != RateProtocol {
			r.addf("%s: rate protocol dropped", where)
		}
	}
}

func (r *breakReport) events(released, current EventsFile) {
	for _, name := range released.Events.Keys {
		where := "event " + name
		cur, ok := current.Events.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		old := released.Events.Items[name]
		r.phaseRaised(where, strconv.Itoa(old.Phase), strconv.Itoa(cur.Phase))
		r.eventFields(where, eventFields(released, old.Data), eventFields(current, cur.Data))
	}
}

// eventFields are the fields of event data with its $include resolved, so moving a field
// into a fieldset breaks nothing.
func eventFields(f EventsFile, d EventData) map[string]EventField {
	out := map[string]EventField{}
	if set, ok := f.Fieldsets.Get(d.Include); ok {
		maps.Copy(out, set.Fields.Items)
	}
	maps.Copy(out, d.Fields.Items)
	return out
}

func (r *breakReport) eventFields(where string, released, current map[string]EventField) {
	for name, old := range released {
		cur, ok := current[name]
		if !ok {
			r.addf("%s field %s: removed or renamed", where, name)
			continue
		}
		r.changed(where+" field "+name, "type", old.Type, cur.Type)
	}
}

func (r *breakReport) errorCodes(released, current Ordered[ErrorCode]) {
	for _, code := range released.Keys {
		where := "error " + code
		cur, ok := current.Get(code)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		r.changed(where, "status", strconv.Itoa(released.Items[code].Status), strconv.Itoa(cur.Status))
	}
}

func (r *breakReport) points(released, current Ordered[Point]) {
	for _, name := range released.Keys {
		where := "point " + name
		cur, ok := current.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		old := released.Items[name]
		r.narrowed(where+" tiers", old.Tiers, cur.Tiers)
		r.narrowed(where+" parts", old.Parts.Keys, cur.Parts.Keys)
		r.narrowed(where+" hooks", old.Hooks.Keys, cur.Hooks.Keys)
		r.narrowed(where+" intent kinds", old.Kinds.Keys, cur.Kinds.Keys)
		r.partTiers(where, old, cur)
		r.pointPhases(where, old.Phase, cur.Phase)
		r.bundle(where, old.Bundle, cur.Bundle)
	}
}

// contributions compares the manifest's paths of contributes: a path a released manifest
// declares stays and declares the same point (§3.4); which part of the point holds it may
// change, as the manifest does not say.
func (r *breakReport) contributions(released, current PointsFile) {
	old, errOld := released.Contributions()
	cur, errCur := current.Contributions()
	if err := errors.Join(errOld, errCur); err != nil {
		r.addf("contributes: unreadable: %v", err)
		return
	}
	for _, path := range slices.Sorted(maps.Keys(old)) {
		where := "contributes " + path
		c, ok := cur[path]
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		r.changed(where, "point", old[path].Point, c.Point)
	}
}

// bundle compares the rules a released bundle was built to (§8.6): a lower limit, a dropped
// format or type, another name, suffix or entry and a newly denied segment or prefix of one
// refuse bundles already out, and a type served as another breaks the pages that load it.
func (r *breakReport) bundle(where string, released, current *BundleRules) {
	if released == nil {
		return
	}
	if current == nil {
		r.addf("%s: bundle removed", where)
		return
	}
	where += " bundle"
	r.sizeLowered(where, "body_max", released.BodyMax, current.BodyMax)
	r.sizeLowered(where, "unpacked_max", released.UnpackedMax, current.UnpackedMax)
	r.sizeLowered(where, "stream_max", released.StreamMax, current.StreamMax)
	r.lowered(where, "files_max", released.FilesMax, current.FilesMax)
	r.lowered(where, "entries_max", released.EntriesMax, current.EntriesMax)
	r.lowered(where, "path_max", released.PathMax, current.PathMax)
	r.narrowed(where+" formats", released.Formats, current.Formats)
	r.narrowed(where+" types", released.Types.Keys, current.Types.Keys)
	for _, ext := range released.Types.Keys {
		if served, ok := current.Types.Get(ext); ok {
			r.changed(where+" type "+ext, "content type", released.Types.Items[ext], served)
		}
	}
	r.changed(where, "name", released.Name, current.Name)
	r.changed(where, "dir_suffix", released.DirSuffix, current.DirSuffix)
	r.changed(where, "entry", released.Entry, current.Entry)
	r.deniedNow(where, "segment", released.SegmentsDenied, current.SegmentsDenied)
	r.deniedNow(where, "segment prefix", released.SegmentPrefixesDenied, current.SegmentPrefixesDenied)
}

// deniedNow reports each of what a released contract let through and the current one denies.
func (r *breakReport) deniedNow(where, what string, released, current []string) {
	for _, v := range current {
		if !slices.Contains(released, v) {
			r.addf("%s: %s %q denied now", where, what, v)
		}
	}
}

// partTiers compares the tiers of the parts that set their own; the others follow the
// point's tiers, which are compared already.
func (r *breakReport) partTiers(where string, released, current Point) {
	for _, name := range released.Parts.Keys {
		old := released.Parts.Items[name]
		cur, ok := current.Parts.Get(name)
		if !ok || len(old.Tiers)+len(cur.Tiers) == 0 {
			continue
		}
		r.narrowed(where+" part "+name+" tiers", tiersOr(old.Tiers, released.Tiers), tiersOr(cur.Tiers, current.Tiers))
	}
}

func tiersOr(own, inherited []string) []string {
	if len(own) > 0 {
		return own
	}
	return inherited
}

// pointPhases compares when a point opens, part by part or tier by tier: none may open later
// than released. A point of one phase that now opens by part or tier opens each of them no
// later than it opened whole.
func (r *breakReport) pointPhases(where string, released, current Phase) {
	if released.Parts == nil {
		r.phaseRaised(where, strconv.Itoa(released.Single), strconv.Itoa(slices.Max(current.Values())))
		return
	}
	for _, key := range slices.Sorted(maps.Keys(released.Parts)) {
		label := fmt.Sprintf("%s (%s)", where, key)
		phase, ok := current.Of(key)
		if !ok {
			r.addf("%s: no phase now", label)
			continue
		}
		r.phaseRaised(label, strconv.Itoa(released.Parts[key]), strconv.Itoa(phase))
	}
}

// lowered reports a ceiling that went down: what passed under it may not now.
func (r *breakReport) lowered(where, what string, released, current int) {
	if current < released {
		r.addf("%s: %s lowered from %d to %d", where, what, released, current)
	}
}

// raised reports a floor that went up.
func (r *breakReport) raised(where, what string, released, current int) {
	if current > released {
		r.addf("%s: %s raised from %d to %d", where, what, released, current)
	}
}

// sizeLowered reports a size ceiling such as 16MiB that went down.
func (r *breakReport) sizeLowered(where, what, released, current string) {
	old, errOld := ParseSize(released)
	cur, errCur := ParseSize(current)
	if err := errors.Join(errOld, errCur); err != nil {
		r.addf("%s: %s unreadable: %v", where, what, err)
		return
	}
	if cur.Bytes() < old.Bytes() {
		r.addf("%s: %s lowered from %s to %s", where, what, released, current)
	}
}

// dropped reports a promise, such as extend or ack, that is gone.
func (r *breakReport) dropped(where, what string, released, current bool) {
	if released && !current {
		r.addf("%s: %s dropped", where, what)
	}
}

func (r *breakReport) hostFeatures(released, current Ordered[HostFeature]) {
	for _, name := range released.Keys {
		where := "host feature " + name
		cur, ok := current.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		r.phaseRaised(where, strconv.Itoa(released.Items[name].Phase), strconv.Itoa(cur.Phase))
	}
}

func (r *breakReport) features(released, current FeaturesFile) {
	if versionAfter(released.AddonAPI, current.AddonAPI) {
		r.addf("addon_api went back from %s to %s", released.AddonAPI, current.AddonAPI)
	}
	for _, name := range released.Features.Keys {
		where := "feature " + name
		cur, ok := current.Features.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		old := released.Features.Items[name]
		r.changed(where, "side", old.Side, cur.Side)
		r.phaseRaised(where, strconv.Itoa(old.Phase), strconv.Itoa(cur.Phase))
	}
}

// inbox compares what an SDK is written against: the poll's bounds, each lane's promises and
// where each kind comes.
func (r *breakReport) inbox(released, current InboxFile) {
	r.lowered("inbox poll", "max", released.Poll.Max.Max, current.Poll.Max.Max)
	r.raised("inbox poll", "max min", released.Poll.Max.Min, current.Poll.Max.Min)
	r.lowered("inbox poll", "wait_ms", released.Poll.WaitMS.Max, current.Poll.WaitMS.Max)
	r.raised("inbox poll", "wait_ms min", released.Poll.WaitMS.Min, current.Poll.WaitMS.Min)
	r.lowered("inbox poll", "pending_max", released.Poll.PendingMax, current.Poll.PendingMax)
	r.lowered("inbox problems", "max", released.Problems.Max, current.Problems.Max)
	r.lowered("inbox problems", "message_max", released.Problems.MessageMax, current.Problems.MessageMax)
	r.changed("inbox problems", "code", released.Problems.Code, current.Problems.Code)
	r.changed("inbox answer", "body_max", released.Answer.BodyMax, current.Answer.BodyMax)
	for _, name := range released.Lanes.Keys {
		cur, ok := current.Lanes.Get(name)
		if !ok {
			r.addf("lane %s: removed or renamed", name)
			continue
		}
		r.lane("lane "+name, released.Lanes.Items[name], cur)
	}
	for _, name := range released.Kinds.Keys {
		where := "inbox kind " + name
		cur, ok := current.Kinds.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		old := released.Kinds.Items[name]
		r.changed(where, "lane", old.Lane, cur.Lane)
		r.phaseRaised(where, strconv.Itoa(old.Phase), strconv.Itoa(cur.Phase))
	}
}

func (r *breakReport) lane(where string, released, current InboxLane) {
	r.changed(where, "id", released.ID, current.ID)
	r.lowered(where, "in_flight", released.InFlight, current.InFlight)
	r.raised(where, "deadline_ms min", released.DeadlineMS.Min, current.DeadlineMS.Min)
	r.lowered(where, "deadline_ms max", released.DeadlineMS.Max, current.DeadlineMS.Max)
	r.lowered(where, "lease_ms", released.LeaseMS, current.LeaseMS)
	r.lowered(where, "extend_max_ms", released.ExtendMaxMS, current.ExtendMaxMS)
	r.dropped(where, "extend", released.Extend, current.Extend)
	r.dropped(where, "ack", released.Ack, current.Ack)
	r.phaseRaised(where, strconv.Itoa(released.Phase), strconv.Itoa(current.Phase))
}

// trust compares the documents a released panel and host verify. Who signs a document, in
// which context and under which file name stays as released.
func (r *breakReport) trust(released, current TrustFile) {
	r.changed("trust signature", "suffix", released.Signature.Suffix, current.Signature.Suffix)
	r.changed("trust signature", "key_prefix", released.Signature.KeyPrefix, current.Signature.KeyPrefix)
	r.changed("trust signature", "key_spki_prefix", released.Signature.KeySPKIPrefix, current.Signature.KeySPKIPrefix)
	r.changed("trust signature", "fingerprint_prefix", released.Signature.FingerprintPrefix, current.Signature.FingerprintPrefix)
	r.lowered("trust", "clock_skew_s", released.ClockSkewS, current.ClockSkewS)
	for _, name := range released.Documents.Keys {
		where := "trust document " + name
		cur, ok := current.Documents.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		old := released.Documents.Items[name]
		r.changed(where, "context", old.Context, cur.Context)
		r.changed(where, "file", old.File, cur.File)
		r.changed(where, "signer", old.Signer, cur.Signer)
		r.trustLimits(where, old, cur)
	}
}

// trustLimits compares a document's limits. A manifest says which addon-api it needs (§14.2),
// so its limit may only grow. Any other document is one file that every panel reads, the
// released ones too, and parses strictly (§2.3): a larger limit or a longer term lets the
// marketplace publish what they refuse, a smaller one refuses what it already published. Its
// limits change only with a new format and a new file, as a new document of trust.yaml.
func (r *breakReport) trustLimits(where string, released, current TrustDocument) {
	if released.Schema == manifestSchemaFile {
		r.lowered(where, "max_bytes", released.MaxBytes, current.MaxBytes)
		return
	}
	r.changed(where, "max_bytes", strconv.Itoa(released.MaxBytes), strconv.Itoa(current.MaxBytes))
	r.changed(where, "expires_max_days", strconv.Itoa(released.ExpiresMaxDays), strconv.Itoa(current.ExpiresMaxDays))
}

// ── the detector on edited copies of the contract ─────────────────────────────────

// contractEdit edits a freshly loaded contract the way a change of the YAML would.
type contractEdit struct {
	name string
	edit func(t *testing.T, c *Contract)
	want string // the finding the edit has to produce; empty for an edit that breaks nothing
}

func TestBreakingChangeDetectorFindsBreaks(t *testing.T) {
	released := load(t)
	for _, tc := range slices.Concat(breakingEdits(), trustBreaks(), bundleBreaks()) {
		t.Run(tc.name, func(t *testing.T) {
			found := breakingChangesAfter(t, released, tc.edit)
			if !slices.Contains(found, tc.want) {
				t.Errorf("want %q, found %q", tc.want, found)
			}
		})
	}
}

func TestBreakingChangeDetectorAllowsAdditions(t *testing.T) {
	released := load(t)
	for _, tc := range harmlessEdits() {
		t.Run(tc.name, func(t *testing.T) {
			if found := breakingChangesAfter(t, released, tc.edit); len(found) > 0 {
				t.Errorf("an addition or relaxation reported as breaking: %q", found)
			}
		})
	}
}

// breakingChangesAfter compares the contract with an edited copy of itself. released is
// shared by the cases and only read; each case edits a fresh load.
func breakingChangesAfter(t *testing.T, released *Contract, edit func(*testing.T, *Contract)) []string {
	t.Helper()
	current := load(t)
	edit(t, current)
	return breakingChanges(released, current)
}

func breakingEdits() []contractEdit {
	return []contractEdit{
		{"scope removed", func(t *testing.T, c *Contract) {
			delete(c.Scopes.Scopes.Items, "users:read")
		}, "scope users:read: removed or renamed"},
		{"selectors narrowed", func(t *testing.T, c *Contract) {
			editItem(t, c.Scopes.Scopes, "users:read", func(s *Scope) { s.Objects.Allowed = without(s.Objects.Allowed, "all") })
		}, "scope users:read objects narrowed: all dropped"},
		{"field classes narrowed", func(t *testing.T, c *Contract) {
			editItem(t, c.Scopes.Scopes, "users:read", func(s *Scope) { s.Fields.Optional = nil })
		}, "scope users:read field classes narrowed: pii dropped"},
		{"scope tiers narrowed", func(t *testing.T, c *Contract) {
			editItem(t, c.Scopes.Scopes, "users:read", func(s *Scope) { s.Tiers = without(s.Tiers, "community") })
		}, "scope users:read tiers narrowed: community dropped"},
		{"scope phase raised", func(t *testing.T, c *Contract) {
			editItem(t, c.Scopes.Scopes, "users:read", func(s *Scope) { s.Phase = "2" })
		}, "scope users:read: phase raised from 1 to 2"},
		{"operation renamed", func(t *testing.T, c *Contract) {
			editOperation(t, c, "get-user", func(op *Operation) { op.Op = "fetch-user" })
		}, "operation get-user: removed or renamed"},
		{"operation path changed", func(t *testing.T, c *Contract) {
			editOperation(t, c, "get-user", func(op *Operation) { op.Path = "/api/v1/subscriptions/{id}" })
		}, `operation get-user: endpoint changed from "GET /api/v1/users/{id}" to "GET /api/v1/subscriptions/{id}"`},
		{"operation scope changed", func(t *testing.T, c *Contract) {
			editOperation(t, c, "get-user", func(op *Operation) { op.Scope = "users:moderate" })
		}, `operation get-user: scope changed from "users:read" to "users:moderate"`},
		{"operation closed", func(t *testing.T, c *Contract) {
			editOperation(t, c, "get-user", func(op *Operation) { op.Never = "data_dump" })
		}, `operation get-user: never changed from "" to "data_dump"`},
		{"operation object changed", func(t *testing.T, c *Contract) {
			editOperation(t, c, "get-user", func(op *Operation) { op.Object.Name = "tg_id" })
		}, `operation get-user: object changed from "path id (user)" to "path tg_id (user)"`},
		{"idempotency required", func(t *testing.T, c *Contract) {
			editOperation(t, c, "get-user", func(op *Operation) { op.Idempotency = "required" })
		}, `operation get-user: idempotency became "required" (was "")`},
		{"interaction required", func(t *testing.T, c *Contract) {
			editAddonOperation(t, c, "get-bot-config", func(op *AddonAPIOperation) { op.Interaction = "required" })
		}, `operation get-bot-config: interaction became "required" (was "")`},
		{"event removed", func(t *testing.T, c *Contract) {
			delete(c.Events.Events.Items, "user.created")
		}, "event user.created: removed or renamed"},
		{"event phase raised", func(t *testing.T, c *Contract) {
			editItem(t, c.Events.Events, "user.created", func(e *Event) { e.Phase = 2 })
		}, "event user.created: phase raised from 1 to 2"},
		{"event field removed", func(t *testing.T, c *Contract) {
			editItem(t, c.Events.Events, "user.created", func(e *Event) { delete(e.Data.Fields.Items, "source") })
		}, "event user.created field source: removed or renamed"},
		{"fieldset field removed", func(t *testing.T, c *Contract) {
			editItem(t, c.Events.Fieldsets, "user_state", func(d *EventData) { delete(d.Fields.Items, "tariff") })
		}, "event user.created field tariff: removed or renamed"},
		{"event field type changed", func(t *testing.T, c *Contract) {
			editItem(t, c.Events.Fieldsets, "user_state", func(d *EventData) {
				editItem(t, d.Fields, "tariff", func(f *EventField) { f.Type = "string" })
			})
		}, `event user.created field tariff: type changed from "int64" to "string"`},
		{"error removed", func(t *testing.T, c *Contract) {
			delete(c.Errors.Errors.Items, "scope_denied")
		}, "error scope_denied: removed or renamed"},
		{"error status changed", func(t *testing.T, c *Contract) {
			editItem(t, c.Errors.Errors, "scope_denied", func(e *ErrorCode) { e.Status = 404 })
		}, `error scope_denied: status changed from "403" to "404"`},
		{"point removed", func(t *testing.T, c *Contract) {
			delete(c.Points.Points.Items, "events")
		}, "point events: removed or renamed"},
		{"point tiers narrowed", func(t *testing.T, c *Contract) {
			editItem(t, c.Points.Points, "events", func(p *Point) { p.Tiers = without(p.Tiers, "local") })
		}, "point events tiers narrowed: local dropped"},
		{"point part removed", func(t *testing.T, c *Contract) {
			editItem(t, c.Points.Points, "events", func(p *Point) { p.Parts.Keys = without(p.Parts.Keys, "x_events") })
		}, "point events parts narrowed: x_events dropped"},
		{"point part phase raised", func(t *testing.T, c *Contract) {
			editItem(t, c.Points.Points, "events", func(p *Point) { p.Phase.Parts["groups"] = 2 })
		}, "point events (groups): phase raised from 1 to 2"},
		{"point phase split later", func(t *testing.T, c *Contract) {
			editItem(t, c.Points.Points, "bot.commands", func(p *Point) { p.Phase = Phase{Parts: map[string]int{"a": 2, "b": 3}} })
		}, "point bot.commands: phase raised from 2 to 3"},
		{"protocol call counts in mutations", func(t *testing.T, c *Contract) {
			editAddonOperation(t, c, "poll-addon-inbox", func(op *AddonAPIOperation) { op.Rate = "" })
		}, "operation poll-addon-inbox: rate protocol dropped"},
		{"host feature removed", func(t *testing.T, c *Contract) {
			delete(c.HostFeatures.Features.Items, "egress")
		}, "host feature egress: removed or renamed"},
		{"feature phase raised", func(t *testing.T, c *Contract) {
			editItem(t, c.Features.Features, "kv.batch", func(f *Feature) { f.Phase = 2 })
		}, "feature kv.batch: phase raised from 1 to 2"},
		{"addon-api went back", func(t *testing.T, c *Contract) {
			c.Features.AddonAPI = "2.9"
		}, "addon_api went back from 3.0 to 2.9"},
		{"lane holds fewer", func(t *testing.T, c *Contract) {
			editItem(t, c.Inbox.Lanes, "interactive", func(l *InboxLane) { l.InFlight = 16 })
		}, "lane interactive: in_flight lowered from 32 to 16"},
		{"lane loses ack", func(t *testing.T, c *Contract) {
			editItem(t, c.Inbox.Lanes, "events", func(l *InboxLane) { l.Ack = false })
		}, "lane events: ack dropped"},
		{"kind moved to another lane", func(t *testing.T, c *Contract) {
			editItem(t, c.Inbox.Kinds, "configure", func(k *InboxKind) { k.Lane = "interactive" })
		}, `inbox kind configure: lane changed from "control" to "interactive"`},
		{"trust context changed", func(t *testing.T, c *Contract) {
			editItem(t, c.Trust.Documents, "catalog_index", func(d *TrustDocument) { d.Context = "mikan catalog v3\n" })
		}, `trust document catalog_index: context changed from "mikan catalog index v3\n" to "mikan catalog v3\n"`},
		{"manifest field required", func(t *testing.T, c *Contract) {
			c.ManifestSchema = editSchema(t, c.ManifestSchema, func(root map[string]any) {
				root["required"] = append(root["required"].([]any), "homepage")
			})
		}, "manifest.schema.json /: homepage became required"},
		{"manifest enum narrowed", func(t *testing.T, c *Contract) {
			c.ManifestSchema = editSchema(t, c.ManifestSchema, func(root map[string]any) {
				schemaNode(t, root, "$defs", "runtime", "properties", "type")["enum"] = []any{"container", "external"}
			})
		}, "manifest.schema.json /properties/runtime/properties/type: enum narrowed: [wasm] dropped"},
		{"manifest ceiling lowered", func(t *testing.T, c *Contract) {
			c.ManifestSchema = editSchema(t, c.ManifestSchema, func(root map[string]any) {
				schemaNode(t, root, "properties", "permissions")["maxItems"] = json.Number("64")
			})
		}, "manifest.schema.json /properties/permissions: maxItems moved from 128 to 64"},
		{"manifest pattern changed", func(t *testing.T, c *Contract) {
			c.ManifestSchema = editSchema(t, c.ManifestSchema, func(root map[string]any) {
				schemaNode(t, root, "$defs", "ns")["pattern"] = "^[a-z]{2,39}$"
			})
		}, `manifest.schema.json /properties/publisher/properties/ns: pattern became ^[a-z]{2,39}$ (was ^[a-z0-9][a-z0-9-]{1,38}$)`},
		{"manifest property removed", func(t *testing.T, c *Contract) {
			c.ManifestSchema = editSchema(t, c.ManifestSchema, func(root map[string]any) {
				delete(schemaNode(t, root, "$defs", "settingField", "properties"), "maxItems")
			})
		}, "manifest.schema.json /properties/settings/properties/properties/additionalProperties/properties/maxItems: takes nothing now"},
		{"manifest condition changed", func(t *testing.T, c *Contract) {
			c.ManifestSchema = editSchema(t, c.ManifestSchema, func(root map[string]any) {
				schemaNode(t, root, "else")["required"] = []any{"publisher", "homepage"}
			})
		}, `manifest.schema.json /: else became {"required":["publisher","homepage"]} (was {"required":["publisher"]})`},
		{"manifest condition added", func(t *testing.T, c *Contract) {
			c.ManifestSchema = editSchema(t, c.ManifestSchema, func(root map[string]any) {
				permission := schemaNode(t, root, "$defs", "permission")
				permission["if"] = map[string]any{"required": []any{"limits"}}
				permission["then"] = map[string]any{"required": []any{"why"}}
			})
		}, `manifest.schema.json /properties/permissions/items: then became {"required":["why"]} (was nothing)`},
		{"trust schema removed", func(t *testing.T, c *Contract) {
			delete(c.TrustSchemas, "trust/publisher_doc.schema.json")
		}, "trust/publisher_doc.schema.json: removed or renamed"},
		{"contributes path renamed", func(t *testing.T, c *Contract) {
			path := "routes.list"
			editItem(t, c.Points.Points, "routes", func(p *Point) { p.Contributes = &path })
		}, "contributes routes: removed or renamed"},
		{"contributes path given to another point", func(t *testing.T, c *Contract) {
			path := "jobs"
			editItem(t, c.Points.Points, "jobs", func(p *Point) { p.Contributes = nil })
			editItem(t, c.Points.Points, "alerts", func(p *Point) { p.Contributes = &path })
		}, `contributes jobs: point changed from "jobs" to "alerts"`},
		{"poll wait floor raised", func(t *testing.T, c *Contract) {
			c.Inbox.Poll.WaitMS.Min = 1000
		}, "inbox poll: wait_ms min raised from 0 to 1000"},
		{"poll max floor raised", func(t *testing.T, c *Contract) {
			c.Inbox.Poll.Max.Min = 2
		}, "inbox poll: max min raised from 1 to 2"},
	}
}

// trustBreaks change signed documents. Each is one file that released panels and hosts parse
// strictly, so it may neither take more nor refuse more than it did; the manifest alone grows.
func trustBreaks() []contractEdit {
	return []contractEdit{
		{"trust term shortened", func(t *testing.T, c *Contract) {
			editItem(t, c.Trust.Documents, "catalog_index", func(d *TrustDocument) { d.ExpiresMaxDays = 90 })
		}, `trust document catalog_index: expires_max_days changed from "180" to "90"`},
		{"trust term longer", func(t *testing.T, c *Contract) {
			editItem(t, c.Trust.Documents, "source_index", func(d *TrustDocument) { d.ExpiresMaxDays = 60 })
		}, `trust document source_index: expires_max_days changed from "30" to "60"`},
		{"trust limit raised", func(t *testing.T, c *Contract) {
			editItem(t, c.Trust.Documents, "catalog_index", func(d *TrustDocument) { d.MaxBytes = 4 << 20 })
		}, `trust document catalog_index: max_bytes changed from "1048576" to "4194304"`},
		{"trust signer changed", func(t *testing.T, c *Contract) {
			editItem(t, c.Trust.Documents, "community_index", func(d *TrustDocument) { d.Signer = "catalog" })
		}, `trust document community_index: signer changed from "registry" to "catalog"`},
		{"manifest limit lowered", func(t *testing.T, c *Contract) {
			editItem(t, c.Trust.Documents, "manifest", func(d *TrustDocument) { d.MaxBytes = 32 << 10 })
		}, "trust document manifest: max_bytes lowered from 65536 to 32768"},
		{"trust schema takes a new field", func(t *testing.T, c *Contract) {
			editTrustSchema(t, c, "trust/catalog_index.schema.json", func(root map[string]any) {
				schemaNode(t, root, "properties")["notes"] = map[string]any{"type": "string"}
			})
		}, "trust/catalog_index.schema.json /properties/notes: added"},
		{"trust schema bound raised", func(t *testing.T, c *Contract) {
			editTrustSchema(t, c, "trust/catalog_index.schema.json", func(root map[string]any) {
				schemaNode(t, root, "properties", "timestamp_keys")["maxItems"] = json.Number("8")
			})
		}, "trust/catalog_index.schema.json /properties/timestamp_keys/maxItems: changed from 4 to 8"},
		{"trust schema enum widened", func(t *testing.T, c *Contract) {
			editTrustSchema(t, c, "trust/community_index.schema.json", func(root map[string]any) {
				schemaNode(t, root, "properties", "addons", "items", "properties", "tier")["enum"] = []any{"community", "verified", "official"}
			})
		}, `trust/community_index.schema.json /properties/addons/items/properties/tier/enum: changed from ["community","verified"] to ["community","verified","official"]`},
		{"trust schema bound lowered", func(t *testing.T, c *Contract) {
			editTrustSchema(t, c, "trust/catalog_index.schema.json", func(root map[string]any) {
				schemaNode(t, root, "$defs", "reason")["maxLength"] = json.Number("100")
			})
		}, "trust/catalog_index.schema.json /$defs/reason/maxLength: changed from 500 to 100"},
		{"trust schema field dropped", func(t *testing.T, c *Contract) {
			editTrustSchema(t, c, "trust/source_index.schema.json", func(root map[string]any) {
				delete(schemaNode(t, root, "properties"), "revoked_refs")
			})
		}, "trust/source_index.schema.json /properties/revoked_refs: removed"},
	}
}

// bundleBreaks narrow the rules a released bundle was built to (§8.6).
func bundleBreaks() []contractEdit {
	bundle := func(edit func(b *BundleRules)) func(*testing.T, *Contract) {
		return func(t *testing.T, c *Contract) {
			editItem(t, c.Points.Points, "ui.pages", func(p *Point) { edit(p.Bundle) })
		}
	}
	return []contractEdit{
		{"bundle removed", func(t *testing.T, c *Contract) {
			editItem(t, c.Points.Points, "ui.pages", func(p *Point) { p.Bundle = nil })
		}, "point ui.pages: bundle removed"},
		{"bundle files lowered", bundle(func(b *BundleRules) { b.FilesMax = 10 }),
			"point ui.pages bundle: files_max lowered from 1000 to 10"},
		{"bundle entries lowered", bundle(func(b *BundleRules) { b.EntriesMax = 1000 }),
			"point ui.pages bundle: entries_max lowered from 2000 to 1000"},
		{"bundle stream lowered", bundle(func(b *BundleRules) { b.StreamMax = "32MiB" }),
			"point ui.pages bundle: stream_max lowered from 48MiB to 32MiB"},
		{"bundle format dropped", bundle(func(b *BundleRules) { b.Formats = []string{"tar"} }),
			"point ui.pages bundle formats narrowed: tar+gzip dropped"},
		{"bundle type dropped", bundle(func(b *BundleRules) { b.Types.Keys = without(b.Types.Keys, "svg") }),
			"point ui.pages bundle types narrowed: svg dropped"},
		{"bundle type served otherwise", bundle(func(b *BundleRules) { b.Types.Items["css"] = "text/plain" }),
			`point ui.pages bundle type css: content type changed from "text/css; charset=utf-8" to "text/plain"`},
		{"bundle name narrowed", bundle(func(b *BundleRules) { b.Name = "^[a-z0-9._-]*[a-z0-9_-](/[a-z0-9._-]*[a-z0-9_-])*$" }),
			`point ui.pages bundle: name changed from "^[A-Za-z0-9._-]*[A-Za-z0-9_-](/[A-Za-z0-9._-]*[A-Za-z0-9_-])*$" to "^[a-z0-9._-]*[a-z0-9_-](/[a-z0-9._-]*[a-z0-9_-])*$"`},
		{"bundle segment denied", bundle(func(b *BundleRules) { b.SegmentsDenied = append(b.SegmentsDenied, "-") }),
			`point ui.pages bundle: segment "-" denied now`},
		{"bundle segment prefix denied", bundle(func(b *BundleRules) { b.SegmentPrefixesDenied = append(b.SegmentPrefixesDenied, "-") }),
			`point ui.pages bundle: segment prefix "-" denied now`},
		{"bundle entry changed", bundle(func(b *BundleRules) { b.Entry = "main.html" }),
			`point ui.pages bundle: entry changed from "index.html" to "main.html"`},
	}
}

// editTrustSchema edits one schema of trust/ of a freshly loaded contract.
func editTrustSchema(t *testing.T, c *Contract, name string, edit func(root map[string]any)) {
	t.Helper()
	raw, ok := c.TrustSchemas[name]
	if !ok {
		t.Fatalf("%s is not in the contract; pick another for this test", name)
	}
	c.TrustSchemas[name] = editSchema(t, raw, edit)
}

// editSchema edits a JSON Schema as decoded values and returns it encoded again.
func editSchema(t *testing.T, raw json.RawMessage, edit func(root map[string]any)) json.RawMessage {
	t.Helper()
	v, err := decodeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	edit(v.(map[string]any))
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// schemaNode is the object under path in a decoded schema; a missing one fails the test.
func schemaNode(t *testing.T, root map[string]any, path ...string) map[string]any {
	t.Helper()
	node := root
	for _, key := range path {
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("schema has no %v; pick another for this test", path)
		}
		node = next
	}
	return node
}

func harmlessEdits() []contractEdit {
	return []contractEdit{
		{"nothing changed", func(*testing.T, *Contract) {}, ""},
		{"scope added", func(t *testing.T, c *Contract) {
			c.Scopes.Scopes.Keys = append(c.Scopes.Scopes.Keys, "reports:read")
			c.Scopes.Scopes.Items["reports:read"] = Scope{Phase: "3"}
		}, ""},
		{"operation added", func(t *testing.T, c *Contract) {
			c.Operations[0].Operations = append(c.Operations[0].Operations, Operation{Op: "get-report", Scope: "reports:read"})
		}, ""},
		{"idempotency dropped", func(t *testing.T, c *Contract) {
			editOperation(t, c, "update-user", func(op *Operation) { op.Idempotency = "" })
		}, ""},
		{"interaction dropped", func(t *testing.T, c *Contract) {
			editAddonOperation(t, c, "get-account", func(op *AddonAPIOperation) { op.Interaction = "" })
		}, ""},
		{"event field added", func(t *testing.T, c *Contract) {
			editItem(t, c.Events.Events, "user.created", func(e *Event) {
				e.Data.Fields.Items["referrer"] = EventField{Type: "string", Class: "public", Optional: true}
			})
		}, ""},
		{"error added", func(t *testing.T, c *Contract) {
			c.Errors.Errors.Keys = append(c.Errors.Errors.Keys, "report_busy")
			c.Errors.Errors.Items["report_busy"] = ErrorCode{Status: 409}
		}, ""},
		{"point part opens earlier", func(t *testing.T, c *Contract) {
			editItem(t, c.Points.Points, "events", func(p *Point) { p.Phase.Parts["x_events"] = 1 })
		}, ""},
		{"call becomes protocol", func(t *testing.T, c *Contract) {
			editAddonOperation(t, c, "send-addon-alert", func(op *AddonAPIOperation) { op.Rate = RateProtocol })
		}, ""},
		{"feature and lane added, lane holds more", func(t *testing.T, c *Contract) {
			c.Features.Features.Keys = append(c.Features.Features.Keys, "inbox.ws")
			c.Features.Features.Items["inbox.ws"] = Feature{Side: FeatureSidePanel, Since: "3.1", Phase: 2}
			c.Features.AddonAPI = "3.1"
			editItem(t, c.Inbox.Lanes, "interactive", func(l *InboxLane) { l.InFlight = 64 })
		}, ""},
		{"manifest limit raised", func(t *testing.T, c *Contract) {
			editItem(t, c.Trust.Documents, "manifest", func(d *TrustDocument) { d.MaxBytes = 128 << 10 })
		}, ""},
		{"trust schema annotations changed", func(t *testing.T, c *Contract) {
			editTrustSchema(t, c, "trust/catalog_index.schema.json", func(root map[string]any) {
				root["$comment"] = "reworded"
				schemaNode(t, root, "properties", "timestamp_keys")["description"] = "reworded"
				schemaNode(t, root, "$defs", "summary")["description"] = "reworded"
				root["examples"] = []any{}
			})
		}, ""},
		{"bundle limits raised and a type added", func(t *testing.T, c *Contract) {
			editItem(t, c.Points.Points, "ui.pages", func(p *Point) {
				p.Bundle.UnpackedMax, p.Bundle.StreamMax, p.Bundle.FilesMax = "64MiB", "96MiB", 1500
				p.Bundle.Types.Keys = append(p.Bundle.Types.Keys, "webm")
				p.Bundle.Types.Items["webm"] = "video/webm"
			})
		}, ""},
		{"contributes path moves within its point", func(t *testing.T, c *Contract) {
			path := "payment"
			editItem(t, c.Points.Points, "payment.provider", func(p *Point) {
				p.Contributes = &path
				editItem(t, p.Parts, "lane", func(part *PointPart) { part.Contributes = nil })
			})
		}, ""},
		{"manifest condition dropped", func(t *testing.T, c *Contract) {
			c.ManifestSchema = editSchema(t, c.ManifestSchema, func(root map[string]any) {
				delete(root, "if")
				delete(root, "else")
			})
		}, ""},
		{"manifest relaxed", func(t *testing.T, c *Contract) {
			c.ManifestSchema = editSchema(t, c.ManifestSchema, func(root map[string]any) {
				root["required"] = slices.DeleteFunc(root["required"].([]any), func(v any) bool { return v == "description" })
				schemaNode(t, root, "properties", "permissions")["maxItems"] = json.Number("256")
				schemaNode(t, root, "properties")["notes"] = map[string]any{"type": "string"}
				schemaNode(t, root, "$defs", "settingField", "properties", "format")["enum"] = []any{"url", "email", "host", "uuid"}
			})
		}, ""},
	}
}

// editItem edits the value under key in place; a missing key means the test is out of date.
func editItem[T any](t *testing.T, o Ordered[T], key string, edit func(*T)) {
	t.Helper()
	v, ok := o.Get(key)
	if !ok {
		t.Fatalf("%s is not in the contract; pick another for this test", key)
	}
	edit(&v)
	o.Items[key] = v
}

func editOperation(t *testing.T, c *Contract, id string, edit func(*Operation)) {
	t.Helper()
	for _, f := range c.Operations {
		if i := slices.IndexFunc(f.Operations, func(op Operation) bool { return op.Op == id }); i >= 0 {
			edit(&f.Operations[i])
			return
		}
	}
	t.Fatalf("operation %s is not in operations/; pick another for this test", id)
}

func editAddonOperation(t *testing.T, c *Contract, id string, edit func(*AddonAPIOperation)) {
	t.Helper()
	for _, area := range c.AddonAPI.Areas {
		if i := slices.IndexFunc(area.Operations, func(op AddonAPIOperation) bool { return op.Op == id }); i >= 0 {
			edit(&area.Operations[i])
			return
		}
	}
	t.Fatalf("operation %s is not in addon_api.yaml; pick another for this test", id)
}

// without copies values without v, leaving the loaded slice as it is.
func without(values []string, v string) []string {
	return slices.DeleteFunc(slices.Clone(values), func(s string) bool { return s == v })
}
