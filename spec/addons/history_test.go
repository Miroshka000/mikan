package addonspec

import (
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
// current one is compared with the contract of the last release kept in history/.
//
// history/3.N is a copy of spec/addons as released with addon-api 3.N: every YAML file and
// manifest.schema.json, in the same folders, byte for byte. The release PR of 3.N adds the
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

// breakingChanges lists, sorted, what current takes away from what released promised.
func breakingChanges(released, current *Contract) []string {
	r := &breakReport{}
	r.scopes(released.Scopes.Scopes, current.Scopes.Scopes)
	r.operations(operationRules(released), operationRules(current))
	r.events(released.Events, current.Events)
	r.errorCodes(released.Errors.Errors, current.Errors.Errors)
	r.points(released.Points.Points, current.Points.Points)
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
	endpoint, scope, never, object, idempotency, interaction string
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
				idempotency: op.Idempotency, interaction: op.Interaction,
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

// pointPhases compares a point's phases key by key. A key current no longer names opens
// with the whole point, at its latest phase.
func (r *breakReport) pointPhases(where string, released, current Phase) {
	old := released.Parts
	if old == nil {
		old = map[string]int{"": released.Single}
	}
	for key, phase := range old {
		label := where
		if key != "" {
			label = fmt.Sprintf("%s (%s)", where, key)
		}
		r.phaseRaised(label, strconv.Itoa(phase), strconv.Itoa(phaseOf(current, key)))
	}
}

func phaseOf(p Phase, key string) int {
	if v, ok := p.Parts[key]; ok {
		return v
	}
	values := p.Values()
	if len(values) == 0 {
		return p.Single
	}
	return slices.Max(values)
}

// ── the detector on edited copies of the contract ─────────────────────────────────

// contractEdit edits a freshly loaded contract the way a change of the YAML would.
type contractEdit struct {
	name string
	edit func(t *testing.T, c *Contract)
	want string // the finding the edit has to produce; empty for an edit that breaks nothing
}

func TestBreakingChangeDetectorFindsBreaks(t *testing.T) {
	for _, tc := range breakingEdits() {
		t.Run(tc.name, func(t *testing.T) {
			found := breakingChangesAfter(t, tc.edit)
			if !slices.Contains(found, tc.want) {
				t.Errorf("want %q, found %q", tc.want, found)
			}
		})
	}
}

func TestBreakingChangeDetectorAllowsAdditions(t *testing.T) {
	for _, tc := range harmlessEdits() {
		t.Run(tc.name, func(t *testing.T) {
			if found := breakingChangesAfter(t, tc.edit); len(found) > 0 {
				t.Errorf("an addition or relaxation reported as breaking: %q", found)
			}
		})
	}
}

// breakingChangesAfter compares the contract with an edited copy of itself.
func breakingChangesAfter(t *testing.T, edit func(*testing.T, *Contract)) []string {
	t.Helper()
	released, current := load(t), load(t)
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
	}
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
