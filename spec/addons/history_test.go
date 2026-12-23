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
	r.host(released.Host, current.Host)
	r.egress(released.Egress, current.Egress)
	r.bot(released.BotMethods, current.BotMethods)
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
		r.deniedNow(where, "a grant without", old.Requires, cur.Requires)
		r.deniedNow(where, "a grant of phase 1 without", old.RequiresInPhase1, cur.RequiresInPhase1)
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
	endpoint, scope, never, object, lists, idempotency, interaction, rate string
	bodyScopes                                                            map[string]string
}

func operationRules(c *Contract) map[string]operationRule {
	rules := map[string]operationRule{}
	for _, op := range c.AllOperations() {
		rules[op.Op] = operationRule{
			endpoint: op.Method + " " + op.Path, scope: op.Scope, never: op.Never,
			object: objectKey(op.Object), lists: op.Lists, idempotency: op.Idempotency, bodyScopes: op.BodyScopes,
		}
	}
	for _, area := range c.AddonAPI.Areas {
		for _, op := range area.Operations {
			rules[op.Op] = operationRule{
				endpoint: op.Method + " " + op.Path, scope: op.Scope, lists: op.Lists,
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
		r.changed(where, "lists", old.lists, cur.lists)
		for _, field := range slices.Sorted(maps.Keys(old.bodyScopes)) {
			r.changed(where, "scope of "+field, old.bodyScopes[field], cur.bodyScopes[field])
		}
		r.tightened(where, "idempotency", old.idempotency, cur.idempotency)
		r.tightened(where, "interaction", old.interaction, cur.interaction)
		// A call that starts counting in mutations eats what the addon may change.
		if old.rate != "" && cur.rate == "" {
			r.addf("%s: rate %s dropped", where, old.rate)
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

// host compares the files the panel and the host exchange and what a container is promised. The
// two are of different releases for a while: the host comes first and reads what the panel before
// it wrote, and after a failed update a panel left behind reads what a newer host writes. So a
// file, a type, a field or a value that is gone or changed breaks one of them, and a new field
// comes optional.
func (r *breakReport) host(released, current HostFile) {
	r.changed("host files", "file_format", strconv.Itoa(released.FileFormat), strconv.Itoa(current.FileFormat))
	for _, name := range released.Files.Keys {
		where := "host file " + name
		cur, ok := current.Files.Get(name)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		old := released.Files.Items[name]
		r.changed(where, "path", old.Path, cur.Path)
		r.changed(where, "writer", old.Writer, cur.Writer)
		r.changed(where, "type", old.Type, cur.Type)
		r.lowered(where, "max_bytes", old.MaxBytes, cur.MaxBytes)
	}
	for _, name := range released.Enums.Keys {
		cur, ok := current.Enums.Get(name)
		if !ok {
			r.addf("host enum %s: removed or renamed", name)
			continue
		}
		r.narrowed("host enum "+name, released.Enums.Items[name].Values, cur.Values)
	}
	for _, name := range released.Types.Keys {
		cur, ok := current.Types.Get(name)
		if !ok {
			r.addf("host type %s: removed or renamed", name)
			continue
		}
		r.hostFields("host type "+name, released.Types.Items[name].Fields, cur.Fields)
	}
	r.changed("host external", "addr", released.External.Addr, current.External.Addr)
	r.changed("host external", "digest_prefix", released.External.DigestPrefix, current.External.DigestPrefix)
	r.container(released, current)
}

func (r *breakReport) hostFields(where string, released, current Ordered[HostField]) {
	for _, name := range released.Keys {
		cur, ok := current.Get(name)
		if !ok {
			r.addf("%s field %s: removed or renamed", where, name)
			continue
		}
		old := released.Items[name]
		r.changed(where+" field "+name, "type", old.Type, cur.Type)
		if old.Optional && !cur.Optional {
			r.addf("%s field %s: became required", where, name)
		}
	}
	for _, name := range current.Keys {
		if _, had := released.Get(name); !had && !current.Items[name].Optional {
			r.addf("%s field %s: is new and required", where, name)
		}
	}
}

// container compares what an image is built to: the files and the variables it reads, its limits
// and the time it has to shake hands.
func (r *breakReport) container(released, current HostFile) {
	const where = "host container"
	r.changed(where, "credentials", released.Credentials.Dir, current.Credentials.Dir)
	r.changed(where, "bootstrap", released.Credentials.Bootstrap, current.Credentials.Bootstrap)
	r.changed(where, "bot_token", released.Credentials.BotToken, current.Credentials.BotToken)
	r.changed(where, "credentials on the host", released.Credentials.HostDir, current.Credentials.HostDir)
	old, cur := released.Container, current.Container
	r.narrowed(where+" env", old.Env, cur.Env)
	r.narrowed(where+" holder_env", old.HolderEnv, append(slices.Clone(cur.HolderEnv), cur.Env...))
	r.lowered(where, "tmp_mib", old.TmpMiB, cur.TmpMiB)
	r.lowered(where, "volume_mib", old.VolumeMiB, cur.VolumeMiB)
	r.lowered(where, "volumes_max", old.VolumesMax, cur.VolumesMax)
	r.lowered(where, "shm_mib", old.ShmMiB, cur.ShmMiB)
	r.lowered(where, "pids", old.Pids, cur.Pids)
	r.lowered(where, "nofile", old.NoFile, cur.NoFile)
	r.lowered(where, "image_max_mib", old.ImageMaxMiB, cur.ImageMaxMiB)
	r.lowered("host start", "handshake_s", released.Start.HandshakeS, current.Start.HandshakeS)
	r.lowered("host start", "attempts", released.Start.Attempts, current.Start.Attempts)
	r.lowered("host health", "crashloop_restarts", released.Health.CrashloopRestarts, current.Health.CrashloopRestarts)
	r.raised("host health", "window_min", released.Health.WindowMin, current.Health.WindowMin)
}

// egress compares what an addon counts on when it goes out: the hosts it may name, the limits, the
// codes it reads and the forms of net/fetch and of a check. Telegram's lists are not compared:
// they follow what Telegram publishes and close more in any release.
func (r *breakReport) egress(released, current EgressFile) {
	old, cur := released.Hosts, current.Hosts
	r.changed("egress hosts", "mask", fmt.Sprint(old.Mask), fmt.Sprint(cur.Mask))
	r.narrowed("egress hosts mask_tiers", old.MaskTiers, cur.MaskTiers)
	r.changed("egress hosts", "default_port", strconv.Itoa(old.DefaultPort), strconv.Itoa(cur.DefaultPort))
	for _, tier := range slices.Sorted(maps.Keys(cur.Max)) {
		if had, ok := old.Max[tier]; !ok || cur.Max[tier] < had {
			r.addf("egress hosts: max of %s is %d now", tier, cur.Max[tier])
		}
	}
	for _, port := range cur.ClosedPorts {
		if !slices.Contains(old.ClosedPorts, port) {
			r.addf("egress hosts: port %d is closed now", port)
		}
	}
	r.lowered("egress dns", "addrs_max", released.DNS.AddrsMax, current.DNS.AddrsMax)
	r.lowered("egress dns", "refusals_max", released.DNS.RefusalsMax, current.DNS.RefusalsMax)
	r.lowered("egress gateway", "conns_per_address", released.Gateway.ConnsPerAddress, current.Gateway.ConnsPerAddress)
	r.lowered("egress gateway", "listener_new_per_s", released.Gateway.ListenerNewPerS, current.Gateway.ListenerNewPerS)
	r.lowered("egress gateway", "listener_new_burst", released.Gateway.ListenerNewBurst, current.Gateway.ListenerNewBurst)
	r.egressProxy(released.Proxy, current.Proxy)
	r.egressFetch(released.Fetch, current.Fetch)
	r.egressCodes("egress failure", released.Failures, current.Failures)
	r.lowered("egress secret_value", "max", released.SecretValue.Max, current.SecretValue.Max)
	r.raised("egress secret_value", "min_with_hosts", released.SecretValue.MinWithHosts, current.SecretValue.MinWithHosts)
	r.raised("egress secret_value", "min_digits", released.SecretValue.MinDigits, current.SecretValue.MinDigits)
	r.raised("egress secret_value", "min_hex", released.SecretValue.MinHex, current.SecretValue.MinHex)
	r.raised("egress redaction", "part_min", released.Redaction.PartMin, current.Redaction.PartMin)
	r.narrowed("egress redaction forms", released.Redaction.Forms.Keys, current.Redaction.Forms.Keys)
	r.narrowed("egress verify algs", released.Verify.Algs.Keys, current.Verify.Algs.Keys)
	r.narrowed("egress verify mac_encodings", released.Verify.MACEncodings, current.Verify.MACEncodings)
	r.changed("egress verify", "default mac_encoding", released.Verify.MACEncodings[0], current.Verify.MACEncodings[0])
	r.lowered("egress verify", "failures", released.Verify.Failures.Max, current.Verify.Failures.Max)
	r.changed("egress verify", "window of failures", released.Verify.Failures.Window, current.Verify.Failures.Window)
	r.changed("egress verify", "limit_name", released.Verify.LimitName, current.Verify.LimitName)
}

func (r *breakReport) egressProxy(released, current EgressProxy) {
	const where = "egress proxy"
	r.lowered(where, "conns", released.Conns, current.Conns)
	r.lowered(where, "conns_total", released.ConnsTotal, current.ConnsTotal)
	r.lowered(where, "connects_per_s", released.ConnectsPerS, current.ConnectsPerS)
	r.lowered(where, "mib_per_s", released.MiBPerS, current.MiBPerS)
	r.sizeLowered(where, "connect max", released.Connect.Max, current.Connect.Max)
	r.lowered(where, "connect timeout_ms", released.Connect.TimeoutMS, current.Connect.TimeoutMS)
	r.sizeLowered(where, "hello max", released.Hello.Max, current.Hello.Max)
	r.lowered(where, "hello timeout_ms", released.Hello.TimeoutMS, current.Hello.TimeoutMS)
	r.lowered(where, "dial_timeout_ms", released.DialTimeoutMS, current.DialTimeoutMS)
	r.lowered(where, "idle_timeout_ms", released.IdleTimeoutMS, current.IdleTimeoutMS)
	r.changed(where, "refused_header", released.RefusedHeader, current.RefusedHeader)
	r.egressCodes("egress refusal", released.Refusals, current.Refusals)
	r.narrowed("egress hello refusals", released.HelloRefusals.Keys, current.HelloRefusals.Keys)
}

func (r *breakReport) egressFetch(released, current EgressFetch) {
	const where = "egress fetch"
	r.changed(where, "scheme_refusal", released.SchemeRefusal, current.SchemeRefusal)
	r.narrowed(where+" methods", released.Methods, current.Methods)
	r.lowered(where, "timeout_ms max", released.TimeoutMS.Max, current.TimeoutMS.Max)
	r.raised(where, "timeout_ms min", released.TimeoutMS.Min, current.TimeoutMS.Min)
	r.lowered(where, "timeout_ms default", released.TimeoutMS.Default, current.TimeoutMS.Default)
	r.sizeLowered(where, "response_max", released.ResponseMax, current.ResponseMax)
	r.narrowed(where+" unpacks", released.Unpacks, current.Unpacks)
	r.lowered(where, "secrets_max", released.SecretsMax, current.SecretsMax)
	r.lowered(where, "sigv4_max", released.Sigv4Max, current.Sigv4Max)
	r.lowered(where, "concurrent install", released.Concurrent.Install, current.Concurrent.Install)
	r.lowered(where, "concurrent panel", released.Concurrent.Panel, current.Concurrent.Panel)
	r.changed(where, "limit_name", released.LimitName, current.LimitName)
	r.deniedNow(where, "header", released.DeniedHeaders, current.DeniedHeaders)
	r.deniedNow(where, "header prefix", released.DeniedHeaderPrefixes, current.DeniedHeaderPrefixes)
	r.deniedNow(where, "header (dropped)", released.DroppedHeaders, current.DroppedHeaders)
	r.deniedNow(where, "header (range)", released.RangeHeaders, current.RangeHeaders)
}

func (r *breakReport) egressCodes(what string, released, current Ordered[EgressCode]) {
	for _, code := range released.Keys {
		where := what + " " + code
		cur, ok := current.Get(code)
		if !ok {
			r.addf("%s: removed or renamed", where)
			continue
		}
		r.changed(where, "status", strconv.Itoa(released.Items[code].Status), strconv.Itoa(cur.Status))
	}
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
	for _, tc := range slices.Concat(breakingEdits(), trustBreaks(), bundleBreaks(), hostBreaks(), egressBreaks(), botBreaks()) {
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
		{"scope requires another", func(t *testing.T, c *Contract) {
			editItem(t, c.Scopes.Scopes, "users:read", func(s *Scope) { s.Requires = []string{"accounts:read"} })
		}, `scope users:read: a grant without "accounts:read" denied now`},
		{"scope requires another in phase 1", func(t *testing.T, c *Contract) {
			editItem(t, c.Scopes.Scopes, "users:read", func(s *Scope) { s.RequiresInPhase1 = []string{"accounts:read"} })
		}, `scope users:read: a grant of phase 1 without "accounts:read" denied now`},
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
		{"operation list closed below all", func(t *testing.T, c *Contract) {
			editOperation(t, c, "list-users", func(op *Operation) { op.Lists = ListsAll })
		}, `operation list-users: lists changed from "users" to "all"`},
		{"operation body field scope changed", func(t *testing.T, c *Contract) {
			editOperation(t, c, "update-user", func(op *Operation) {
				op.BodyScopes = map[string]string{"custom_fields": "users.fields:write", "disabled": "org:write", "group_id": "org:write"}
			})
		}, `operation update-user: scope of disabled changed from "users:moderate" to "org:write"`},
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
		{"read call counts in mutations", func(t *testing.T, c *Contract) {
			editAddonOperation(t, c, "fetch-addon-net", func(op *AddonAPIOperation) { op.Rate = "" })
		}, "operation fetch-addon-net: rate read dropped"},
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

// hostBreaks change the files the panel and the host exchange, or take from the container what an
// image was built to.
func hostBreaks() []contractEdit {
	installField := func(edit func(o *Ordered[HostField])) func(*testing.T, *Contract) {
		return func(t *testing.T, c *Contract) {
			editItem(t, c.Host.Types, "want_install", func(typ *HostType) { edit(&typ.Fields) })
		}
	}
	return []contractEdit{
		{"host file moved", func(t *testing.T, c *Contract) {
			editItem(t, c.Host.Files, "want", func(f *HostExchangeFile) { f.Path = "want.json" })
		}, `host file want: path changed from "v3/want.json" to "want.json"`},
		{"host file limit lowered", func(t *testing.T, c *Contract) {
			editItem(t, c.Host.Files, "stop", func(f *HostExchangeFile) { f.MaxBytes = 1024 })
		}, "host file stop: max_bytes lowered from 4096 to 1024"},
		{"host enum narrowed", func(t *testing.T, c *Contract) {
			editItem(t, c.Host.Enums, "status", func(e *HostEnum) { e.Values = without(e.Values, "failed") })
		}, "host enum status narrowed: failed dropped"},
		{"host type removed", func(t *testing.T, c *Contract) {
			delete(c.Host.Types.Items, "fallback")
		}, "host type fallback: removed or renamed"},
		{"host field removed", installField(func(o *Ordered[HostField]) { delete(o.Items, "rev") }),
			"host type want_install field rev: removed or renamed"},
		{"host field type changed", installField(func(o *Ordered[HostField]) { o.Items["rev"] = HostField{Type: HostString} }),
			`host type want_install field rev: type changed from "rev" to "string"`},
		{"host field became required", installField(func(o *Ordered[HostField]) { o.Items["lift"] = HostField{Type: HostString} }),
			"host type want_install field lift: became required"},
		{"host field new and required", installField(func(o *Ordered[HostField]) {
			o.Keys = append(o.Keys, "after")
			o.Items["after"] = HostField{Type: HostIID}
		}), "host type want_install field after: is new and required"},
		{"container variable dropped", func(t *testing.T, c *Contract) {
			c.Host.Container.Env = without(c.Host.Container.Env, "MIKAN_IID")
		}, "host container env narrowed: MIKAN_IID dropped"},
		{"container processes lowered", func(t *testing.T, c *Contract) {
			c.Host.Container.Pids = 32
		}, "host container: pids lowered from 64 to 32"},
		{"bootstrap moved in the container", func(t *testing.T, c *Contract) {
			c.Host.Credentials.Dir = "/run/addon"
		}, `host container: credentials changed from "/run/mikan" to "/run/addon"`},
		{"less time to shake hands", func(t *testing.T, c *Contract) {
			c.Host.Start.HandshakeS = 30
		}, "host start: handshake_s lowered from 60 to 30"},
	}
}

// egressBreaks take from an addon a way out it was promised.
func egressBreaks() []contractEdit {
	return []contractEdit{
		{"mask means more", func(t *testing.T, c *Contract) {
			c.Egress.Hosts.Mask.Labels = 2
		}, `egress hosts: mask changed from "{*. 1}" to "{*. 2}"`},
		{"tier gets fewer hosts", func(t *testing.T, c *Contract) {
			c.Egress.Hosts.Max["verified"] = 8
		}, "egress hosts: max of verified is 8 now"},
		{"port closed", func(t *testing.T, c *Contract) {
			c.Egress.Hosts.ClosedPorts = append(c.Egress.Hosts.ClosedPorts, 8443)
		}, "egress hosts: port 8443 is closed now"},
		{"proxy connections lowered", func(t *testing.T, c *Contract) {
			c.Egress.Proxy.Conns = 16
		}, "egress proxy: conns lowered from 32 to 16"},
		{"refusal renamed", func(t *testing.T, c *Contract) {
			delete(c.Egress.Proxy.Refusals.Items, "budget")
		}, "egress refusal budget: removed or renamed"},
		{"refusal status changed", func(t *testing.T, c *Contract) {
			editItem(t, c.Egress.Proxy.Refusals, "limit", func(r *EgressCode) { r.Status = 503 })
		}, `egress refusal limit: status changed from "429" to "503"`},
		{"fetch method dropped", func(t *testing.T, c *Contract) {
			c.Egress.Fetch.Methods = without(c.Egress.Fetch.Methods, "PATCH")
		}, "egress fetch methods narrowed: PATCH dropped"},
		{"fetch header denied", func(t *testing.T, c *Contract) {
			c.Egress.Fetch.DeniedHeaders = append(c.Egress.Fetch.DeniedHeaders, "Cookie")
		}, `egress fetch: header "Cookie" denied now`},
		{"fetch answer lowered", func(t *testing.T, c *Contract) {
			c.Egress.Fetch.ResponseMax = "512KiB"
		}, "egress fetch: response_max lowered from 1MiB to 512KiB"},
		{"form of a secret no longer cut out", func(t *testing.T, c *Contract) {
			c.Egress.Redaction.Forms.Keys = without(c.Egress.Redaction.Forms.Keys, "hex")
		}, "egress redaction forms narrowed: hex dropped"},
		{"verify algorithm dropped", func(t *testing.T, c *Contract) {
			c.Egress.Verify.Algs.Keys = without(c.Egress.Verify.Algs.Keys, "hmac-sha1")
		}, "egress verify algs narrowed: hmac-sha1 dropped"},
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
		{"scope requires no other", func(t *testing.T, c *Contract) {
			editItem(t, c.Scopes.Scopes, "bot:notices", func(s *Scope) { s.Requires = nil })
			editItem(t, c.Scopes.Scopes, "bot:chats", func(s *Scope) { s.RequiresInPhase1 = nil })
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
		{"bot parameter added", func(t *testing.T, c *Contract) {
			params := c.BotMethods.ParamGroups.Items["send"]
			params.Keys = append(params.Keys, "link_color")
			params.Items["link_color"] = "plain"
			c.BotMethods.ParamGroups.Items["send"] = params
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
		{"host field and value added, a file grows", func(t *testing.T, c *Contract) {
			editItem(t, c.Host.Types, "want_install", func(typ *HostType) {
				typ.Fields.Keys = append(typ.Fields.Keys, "node")
				typ.Fields.Items["node"] = HostField{Type: HostString, Optional: true}
			})
			editItem(t, c.Host.Enums, "status", func(e *HostEnum) { e.Values = append(e.Values, "migrating") })
			editItem(t, c.Host.Files, "want", func(f *HostExchangeFile) { f.MaxBytes = 2 << 20 })
		}, ""},
		{"telegram closes more, egress lets more through", func(t *testing.T, c *Contract) {
			c.Egress.Telegram.Networks = append(c.Egress.Telegram.Networks, "91.108.24.0/22")
			c.Egress.Telegram.Suffixes = append(c.Egress.Telegram.Suffixes, "telegram.example")
			c.Egress.Proxy.Conns, c.Egress.Fetch.TimeoutMS.Max = 64, 60000
			delete(c.Egress.Hosts.Max, "local")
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
