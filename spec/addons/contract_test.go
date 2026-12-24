package addonspec

import (
	"encoding/json"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"go.yaml.in/yaml/v3"
)

// openAPIPath is the panel's published OpenAPI document.
const openAPIPath = "../../web/src/api/openapi.json"

// Vocabularies of the spec. Points.yaml repeats tiers and danger levels; the rest are fixed
// by the spec's text, so a new value has to be added here on purpose.
var (
	fieldClasses = []string{"public", "pii", "credential", "admin", "secret"}
	selectors    = []string{"subject", "contacts", "own", "segment", "all", "event", "granted", "bot_contacts", "refs"}
	scopePhases  = []string{"1", "2", "3", "3.1", "4"}
	intPhases    = []int{1, 2, 3, 4}
	registries   = []string{"auto", "manual", "never"}
	neverReasons = []string{"admin_credentials", "support", "server", "data_dump", "money", "node_keys", "admin_paths", "platform", "egress_bypass"}
	// Budget targets that are not scopes or points: the installation as a whole, egress,
	// intents, jobs and own events.
	budgetTargets = []string{"all", "egress", "net/fetch", "intents", "jobs", "x.*"}
	httpMethods   = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
	// How a budget is counted; the header of budgets.yaml says what each means.
	budgetCounters = []string{"memory", "tx", "size", "meter"}
	// Prerequisites a point may require that are panel settings, not host features: the
	// addons domain is set by the admin (§8.7).
	panelPrerequisites = []string{"addons_domain"}
	// A point's danger may be "scopes": the max of its scopes' danger (§4.2).
	pointDanger = "scopes"
	// An event group's danger may follow the class of the fields it carries (§7.4).
	groupDangerByClass = "by_field_class"
)

func load(t *testing.T) *Contract {
	t.Helper()
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A typo in a key must fail the load, also deep inside a mapping that keeps order.
func TestLoadRefusesUnknownFields(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"scopes.yaml": func(s string) string {
			return strings.Replace(s, "    resource: user\n", "    resource: user\n    resorce: user\n", 1)
		},
		"operations/users.yaml": func(s string) string {
			return strings.Replace(s, "    method: GET\n", "    method: GET\n    scopes: users:read\n", 1)
		},
		"bot_methods.yaml": func(s string) string {
			return strings.Replace(s, "    call: local\n", "    call: local\n    cal: local\n", 1)
		},
		"host.yaml": func(s string) string {
			return strings.Replace(s, "gen: {type: unix_ms,", "gen: {typ: x, type: unix_ms,", 1)
		},
		"egress.yaml": func(s string) string {
			return strings.Replace(s, "  conns_total: 1024", "  conns_totl: 1\n  conns_total: 1024", 1)
		},
	} {
		fsys := copyFS(t)
		orig := strings.ReplaceAll(string(fsys[name].Data), "\r\n", "\n")
		changed := edit(orig)
		if changed == orig {
			t.Fatalf("%s: the edit did not apply", name)
		}
		fsys[name] = &fstest.MapFile{Data: []byte(changed)}
		if _, err := LoadFS(fsys); err == nil {
			t.Errorf("%s: an unknown field loaded", name)
		}
	}
}

func copyFS(t *testing.T) fstest.MapFS {
	t.Helper()
	out := fstest.MapFS{}
	err := fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(files, p)
		out[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// scopeRef reports whether ref names a scope. Points and the official ceiling name scope
// families with a pattern: "events.<группа>:read", "hooks:<точка>", "accounts:*".
func scopeRef(c *Contract, ref string) bool {
	if _, ok := c.Scopes.Scopes.Get(ref); ok {
		return true
	}
	prefix, suffix, isPattern := splitPattern(ref)
	if !isPattern {
		return false
	}
	for _, k := range c.Scopes.Scopes.Keys {
		if strings.HasPrefix(k, prefix) && strings.HasSuffix(k, suffix) && len(k) > len(prefix)+len(suffix) {
			return true
		}
	}
	return false
}

func splitPattern(ref string) (prefix, suffix string, ok bool) {
	if i := strings.Index(ref, "<"); i >= 0 {
		j := strings.Index(ref, ">")
		return ref[:i], ref[j+1:], j > i
	}
	if i := strings.Index(ref, "*"); i >= 0 {
		return ref[:i], ref[i+1:], true
	}
	return "", "", false
}

func TestReferencedScopesExist(t *testing.T) {
	c := load(t)
	check := func(where, ref string) {
		t.Helper()
		if !scopeRef(c, ref) {
			t.Errorf("%s: scope %q is not in scopes.yaml", where, ref)
		}
	}
	for _, f := range c.Operations {
		for _, op := range f.Operations {
			if op.Scope != "" {
				check("operations/"+f.Name+" "+op.Op, op.Scope)
			}
		}
	}
	for _, a := range c.AddonAPI.Areas {
		for _, op := range a.Operations {
			if op.Scope != "" {
				check("addon_api.yaml "+op.Op, op.Scope)
			}
		}
	}
	for _, name := range c.Points.Points.Keys {
		p := c.Points.Points.Items[name]
		for _, s := range slices.Concat(p.Scopes, p.OptionalScopes) {
			check("points.yaml "+name, s)
		}
		for _, part := range p.Parts.Keys {
			for _, s := range p.Parts.Items[part].Scopes {
				check("points.yaml "+name+"."+part, s)
			}
		}
	}
	tg := c.Telegram
	for _, e := range tg.Ceiling {
		check("official/telegram.yaml ceiling", e.Scope)
	}
	for _, k := range tg.Excluded.Keys {
		check("official/telegram.yaml excluded", k)
	}
	for _, k := range tg.V2.Map.Keys {
		for _, target := range tg.V2.Map.Items[k] {
			if _, isPoint := c.Points.Points.Get(target.Scope); !isPoint {
				check("official/telegram.yaml v2.map."+k, target.Scope)
			}
		}
	}
	for _, g := range c.Events.Groups.Keys {
		if s := c.Events.Groups.Items[g].Scope; s != nil {
			check("events.yaml group "+g, *s)
		}
	}
	for _, name := range c.Scopes.Scopes.Keys {
		s := c.Scopes.Scopes.Items[name]
		for _, r := range slices.Concat(s.Requires, s.RequiresInPhase1) {
			check("scopes.yaml "+name+" requires", r)
		}
	}
	if c.BotMethods.Scope != "" {
		check("bot_methods.yaml", c.BotMethods.Scope)
	}
	for _, k := range c.BotMethods.Chats.Keys {
		if s := c.BotMethods.Chats.Items[k].Scope; s != "" {
			check("bot_methods.yaml chats."+k, s)
		}
	}
}

// A scope another one does nothing without needs none itself: taken away, it takes those that need
// it along and no more. It opens no later than the other and is of each tier of the other, which
// could not be had without it.
func TestRequiredScopesStandByThemselves(t *testing.T) {
	c := load(t)
	needing := 0
	for _, name := range c.Scopes.Scopes.Keys {
		s := c.Scopes.Scopes.Items[name]
		for _, needed := range slices.Concat(s.Requires, s.RequiresInPhase1) {
			needing++
			n := c.Scopes.Scopes.Items[needed]
			if len(n.Requires)+len(n.RequiresInPhase1) > 0 {
				t.Errorf("%s requires %s, which requires another", name, needed)
			}
			opens, err := versionParts(s.Phase)
			neededOpens, neededErr := versionParts(n.Phase)
			if err != nil || neededErr != nil || slices.Compare(neededOpens, opens) > 0 {
				t.Errorf("%s of phase %s requires %s of phase %s", name, s.Phase, needed, n.Phase)
			}
			for _, tier := range s.Tiers {
				if !slices.Contains(n.Tiers, tier) {
					t.Errorf("%s requires %s, which is not for the tier %s", name, needed, tier)
				}
			}
		}
	}
	if needing == 0 {
		t.Error("no scope requires another: bot:notices is the holder's (§7.5)")
	}
}

// openAPITags maps operationId to its tags in the panel's published OpenAPI document,
// which never.yaml's tag rules refer to.
func openAPITags(t *testing.T) map[string][]string {
	t.Helper()
	b, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string   `json:"operationId"`
			Tags        []string `json:"tags"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, item := range doc.Paths {
		for _, op := range item {
			if op.OperationID != "" {
				out[op.OperationID] = op.Tags
			}
		}
	}
	return out
}

// The never column of operations/* and the rules of never.yaml say the same thing: every
// never operation matches exactly one rule with its reason, and every rule matches only
// never operations with that reason.
func TestNeverMatchesOperations(t *testing.T) {
	c := load(t)
	tags := openAPITags(t)
	ops := map[string]Operation{}
	for _, op := range c.AllOperations() {
		ops[op.Op] = op
	}
	ruleOf := map[string][]int{}
	for i, r := range c.Never {
		if !slices.Contains(neverReasons, r.Reason) {
			t.Errorf("never.yaml rule %d: unknown reason %q", i, r.Reason)
		}
		if (r.Match.Tag == "") == (len(r.Match.Ops) == 0) {
			t.Errorf("never.yaml rule %d: match needs exactly one of tag and ops", i)
		}
		matched := slices.Clone(r.Match.Ops)
		if r.Match.Tag != "" {
			for id, tt := range tags {
				if slices.Contains(tt, r.Match.Tag) {
					matched = append(matched, id)
				}
			}
		}
		if len(matched) == 0 {
			t.Errorf("never.yaml rule %d (%s): matches nothing", i, r.Reason)
		}
		for _, id := range matched {
			ruleOf[id] = append(ruleOf[id], i)
			op, ok := ops[id]
			switch {
			case !ok:
				t.Errorf("never.yaml rule %d: %s is not in operations/", i, id)
			case op.Never != r.Reason:
				t.Errorf("never.yaml rule %d: %s has never %q in operations/, the rule says %q", i, id, op.Never, r.Reason)
			}
		}
	}
	for id, op := range ops {
		if op.Never != "" && len(ruleOf[id]) != 1 {
			t.Errorf("%s: never %q matches %d rules of never.yaml, want 1", id, op.Never, len(ruleOf[id]))
		}
	}
}

func TestOperationsHaveScopeOrNever(t *testing.T) {
	c := load(t)
	seen := map[string]string{}
	for _, f := range c.Operations {
		for _, op := range f.Operations {
			where := "operations/" + f.Name + " " + op.Op
			if prev, dup := seen[op.Op]; dup {
				t.Errorf("%s: operationId already in %s", where, prev)
			}
			seen[op.Op] = f.Name
			if (op.Scope == "") == (op.Never == "") {
				t.Errorf("%s: needs exactly one of scope and never", where)
			}
			if op.Never != "" && (op.Object != nil || len(op.Fields) > 0 || len(op.Budget) > 0 || op.Idempotency != "") {
				t.Errorf("%s: a never operation carries object, fields, budget or idempotency", where)
			}
			if !slices.Contains(httpMethods, op.Method) || !strings.HasPrefix(op.Path, "/api/v1/") {
				t.Errorf("%s: method %q path %q", where, op.Method, op.Path)
			}
			for _, cl := range op.Fields {
				if !slices.Contains(fieldClasses, cl) {
					t.Errorf("%s: field class %q", where, cl)
				}
			}
			if op.Idempotency != "" && op.Idempotency != "required" {
				t.Errorf("%s: idempotency %q", where, op.Idempotency)
			}
			if op.Object != nil && op.Object.From != "path" && op.Object.From != "query" {
				t.Errorf("%s: object.from %q", where, op.Object.From)
			}
		}
	}
}

// The fields body_scopes gives to other scopes are fields of the operation's body: a field renamed in
// the panel would otherwise come to an addon under the operation's own scope.
func TestBodyScopesNameFieldsOfTheBody(t *testing.T) {
	bodies := openAPIBodyFields(t)
	checked := 0
	for _, op := range load(t).AllOperations() {
		for field := range op.BodyScopes {
			checked++
			if !slices.Contains(bodies[op.Op], field) {
				t.Errorf("%s: body_scopes names %s, the body has %v", op.Op, field, bodies[op.Op])
			}
		}
	}
	if checked == 0 {
		t.Error("no operation has body_scopes: the rule was held to nothing")
	}
}

// openAPIBodyFields are the fields of each operation's JSON body in the panel's OpenAPI document.
func openAPIBodyFields(t *testing.T) map[string][]string {
	t.Helper()
	raw, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	type schema struct {
		Ref        string                     `json:"$ref"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	var doc struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			RequestBody struct {
				Content map[string]struct {
					Schema schema `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]schema `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, item := range doc.Paths {
		for _, op := range item {
			body := op.RequestBody.Content["application/json"].Schema
			if name, ok := strings.CutPrefix(body.Ref, "#/components/schemas/"); ok {
				body = doc.Components.Schemas[name]
			}
			out[op.OperationID] = slices.Sorted(maps.Keys(body.Properties))
		}
	}
	return out
}

// lookingPosts are the operations of another method than GET that change nothing: previews, a try of
// rules, a read by a list of ids and the state of the bot's own screen (rate: read).
var lookingPosts = []string{"batch-get-users", "preview-sub-template", "routes-preview", "set-account-current", "set-account-menu", "telegram-preview", "test-sub-rules", "user-sub-preview"}

// What changes something takes an Idempotency-Key (§6.7), and the panel tells a scope that changes
// something by it (spec.ScopeMutates): an operation of another method than GET without a key is
// named in lookingPosts once its author has seen that it only looks.
func TestPostsWithoutAKeyOnlyLook(t *testing.T) {
	c := load(t)
	var got []string
	note := func(op, method, scope, idempotency string) {
		if scope != "" && method != "GET" && idempotency == "" {
			got = append(got, op)
		}
	}
	for _, op := range c.AllOperations() {
		note(op.Op, op.Method, op.Scope, op.Idempotency)
	}
	for _, area := range c.AddonAPI.Areas {
		for _, op := range area.Operations {
			note(op.Op, op.Method, op.Scope, op.Idempotency)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, lookingPosts) {
		t.Errorf("without idempotency: %v, only looking: %v", got, lookingPosts)
	}
}

func TestVocabularies(t *testing.T) {
	c := load(t)
	tiers, levels := c.Points.Tiers, c.Points.DangerLevels
	pointLevels := append(slices.Clone(levels), pointDanger)
	in := func(where, kind, v string, allowed []string) {
		t.Helper()
		if !slices.Contains(allowed, v) {
			t.Errorf("%s: %s %q is not one of %v", where, kind, v, allowed)
		}
	}
	all := func(where, kind string, vs, allowed []string) {
		t.Helper()
		for _, v := range vs {
			in(where, kind, v, allowed)
		}
	}
	phase := func(where string, p int) {
		t.Helper()
		if !slices.Contains(intPhases, p) {
			t.Errorf("%s: phase %d", where, p)
		}
	}
	for _, name := range c.Scopes.Scopes.Keys {
		s, w := c.Scopes.Scopes.Items[name], "scopes.yaml "+name
		in(w, "phase", s.Phase, scopePhases)
		all(w, "tier", s.Tiers, tiers)
		all(w, "selector", s.Objects.Allowed, selectors)
		if d := s.Objects.Default; d != nil && !slices.Contains(s.Objects.Allowed, *d) {
			t.Errorf("%s: objects.default %q is not allowed", w, *d)
		}
		in(w, "field class", s.Fields.Base, fieldClasses)
		all(w, "field class", s.Fields.Optional, fieldClasses)
		in(w, "danger", s.Danger.Base, levels)
		for k, v := range s.Danger.Objects {
			in(w, "selector", k, s.Objects.Allowed)
			in(w, "danger", v, levels)
		}
		for k, v := range s.Danger.Fields {
			in(w, "field class", k, s.Fields.Optional)
			in(w, "danger", v, levels)
		}
		for k, v := range s.Danger.Tiers {
			in(w, "tier", k, s.Tiers)
			in(w, "danger", v, levels)
		}
		for _, k := range s.Danger.Combos {
			if _, ok := c.Scopes.Combos.Get(k); !ok {
				t.Errorf("%s: combo %q is not in combos", w, k)
			}
		}
		for k := range s.TierLimits {
			in(w, "tier", k, s.Tiers)
		}
		in(w, "review.registry", s.Review.Registry, registries)
		if m := s.Review.ManualIf; m != nil {
			all(w, "selector", m.Objects, s.Objects.Allowed)
			all(w, "field class", m.Fields, s.Fields.Optional)
		}
	}
	for _, name := range c.Points.Points.Keys {
		p, w := c.Points.Points.Items[name], "points.yaml "+name
		for _, ph := range p.Phase.Values() {
			phase(w, ph)
		}
		all(w, "tier", p.Tiers, tiers)
		in(w, "danger", p.Danger.Base, pointLevels)
		for k, v := range p.Danger.ByTier {
			in(w, "tier", k, tiers)
			in(w, "danger", v, pointLevels)
		}
		for _, part := range p.Parts.Keys {
			pp := p.Parts.Items[part]
			all(w+"."+part, "tier", pp.Tiers, tiers)
			if pp.Danger != nil {
				in(w+"."+part, "danger", pp.Danger.Base, pointLevels)
			}
			if pp.RequiresPoint != "" {
				if _, ok := c.Points.Points.Get(pp.RequiresPoint); !ok {
					t.Errorf("%s.%s: requires_point %q", w, part, pp.RequiresPoint)
				}
			}
		}
		if p.RequiresPoint != "" {
			if _, ok := c.Points.Points.Get(p.RequiresPoint); !ok {
				t.Errorf("%s: requires_point %q", w, p.RequiresPoint)
			}
		}
		for _, r := range p.Requires {
			if _, ok := c.HostFeatures.Features.Get(r); !ok && !slices.Contains(panelPrerequisites, r) {
				t.Errorf("%s: requires %q is not a host feature", w, r)
			}
		}
		checkItemFields(t, w+" invoice_fields", p.InvoiceFields)
		checkItemFields(t, w+" item_common_fields", p.ItemCommonFields)
		for _, kind := range p.BodyFields.Keys {
			checkItemFields(t, w+" body_fields "+kind, p.BodyFields.Items[kind])
		}
		for _, kind := range p.ResultFields.Keys {
			checkItemFields(t, w+" result_fields "+kind, p.ResultFields.Items[kind])
		}
	}
	for _, name := range c.Events.Groups.Keys {
		g, w := c.Events.Groups.Items[name], "events.yaml group "+name
		phase(w, g.Phase)
		if g.Scope == nil {
			// Service events reach every installation that reads any group: no grant of their own.
			continue
		}
		all(w, "tier", g.Tiers, tiers)
		all(w, "selector", g.Objects.Allowed, selectors)
		in(w, "field class", g.Fields.Base, c.Events.ClassesAllowed)
		all(w, "field class", g.Fields.Optional, c.Events.ClassesAllowed)
		in(w, "danger", g.Danger.Base, append(slices.Clone(levels), groupDangerByClass))
	}
	all("events.yaml classes_allowed", "field class", c.Events.ClassesAllowed, fieldClasses)
	for _, name := range c.Events.Fieldsets.Keys {
		checkEventData(t, c, "events.yaml fieldset "+name, c.Events.Fieldsets.Items[name])
	}
	for _, name := range c.Events.Events.Keys {
		e, w := c.Events.Events.Items[name], "events.yaml "+name
		phase(w, e.Phase)
		if _, ok := c.Events.Groups.Get(e.Group); !ok {
			t.Errorf("%s: group %q", w, e.Group)
		}
		checkEventData(t, c, w, e.Data)
	}
	for model, fields := range c.Fields {
		for f, cl := range fields {
			in("fields.yaml "+model+"."+f, "field class", cl, fieldClasses)
		}
	}
	if len(c.FieldParts) == 0 {
		t.Error("fields.yaml has no parts")
	}
	for schema, scope := range c.FieldParts {
		in("fields.yaml parts "+schema, "schema", schema, slices.Collect(maps.Keys(c.Fields)))
		in("fields.yaml parts "+schema, "scope", scope, c.Scopes.Scopes.Keys)
	}
	for _, name := range c.HostFeatures.Features.Keys {
		phase("host_features.yaml "+name, c.HostFeatures.Features.Items[name].Phase)
	}
	for _, name := range c.Bridge.Bridge.Messages.Keys {
		phase("bridge.yaml "+name, c.Bridge.Bridge.Messages.Items[name].Phase)
	}
	for _, name := range c.Budgets.Budgets.Keys {
		b := c.Budgets.Budgets.Items[name]
		if b.Phase != "" {
			in("budgets.yaml "+name, "phase", b.Phase, scopePhases)
		}
		all("budgets.yaml "+name, "tier", b.Tiers, tiers)
	}
}

func checkItemFields(t *testing.T, where string, fields Ordered[ItemField]) {
	t.Helper()
	for _, k := range fields.Keys {
		f := fields.Items[k]
		if f.Class != "" && !slices.Contains(fieldClasses, f.Class) {
			t.Errorf("%s.%s: field class %q", where, k, f.Class)
		}
		checkItemFields(t, where+"."+k, f.Fields)
	}
}

func checkEventData(t *testing.T, c *Contract, where string, d EventData) {
	t.Helper()
	if d.Include != "" {
		if _, ok := c.Events.Fieldsets.Get(d.Include); !ok {
			t.Errorf("%s: $include %q is not a fieldset", where, d.Include)
		}
	}
	for _, k := range d.Fields.Keys {
		f := d.Fields.Items[k]
		if !slices.Contains(c.Events.ClassesAllowed, f.Class) {
			t.Errorf("%s.%s: class %q is not in classes_allowed", where, k, f.Class)
		}
		base, _, _ := strings.Cut(strings.TrimPrefix(f.Type, "list<"), ">")
		if _, ok := c.Events.Types.Get(base); !ok && base != "object" {
			t.Errorf("%s.%s: type %q", where, k, f.Type)
		}
	}
}

// Events carry no address of a subscriber or a server: the panel cuts an IP to /24 or /48 in the
// answers of the REST API alone (§9.4), and the feed has no such cut.
func TestEventsCarryNoAddress(t *testing.T) {
	raw, err := fs.ReadFile(files, "events.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		src  string
		want []string
	}{
		"events.yaml":        {string(raw), nil},
		"a field":            {"data: {last_ip: {type: string}}", []string{"last_ip"}},
		"a type of a field":  {"data: {from: {type: address}}", []string{"address"}},
		"the form of a type": {"types: {peer: {json: string, format: ipv4}}", []string{"ipv4"}},
		"a list of a type":   {"data: {seen: {type: list<ip>}}", []string{"list<ip>"}},
	} {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(tc.src), &doc); err != nil {
			t.Fatal(err)
		}
		if got := addressesIn(&doc); !slices.Equal(got, tc.want) {
			t.Errorf("%s: addresses %v, want %v", name, got, tc.want)
		}
	}
}

// addressName is what a field or a type with an address is named like.
var addressName = regexp.MustCompile(`^(list<)?(.+_)?(ips?|ipv[46]|cidr|addr|address(es)?|host(name)?s?)>?$`)

// addressesIn are the keys of n named as an address, and the types and formats that are one.
func addressesIn(n *yaml.Node) []string {
	var out []string
	for i, child := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 1 {
			key := n.Content[i-1].Value
			if addressName.MatchString(key) {
				out = append(out, key)
			}
			if (key == "type" || key == "format") && addressName.MatchString(child.Value) {
				out = append(out, child.Value)
			}
		}
		out = append(out, addressesIn(child)...)
	}
	return out
}

// A budget is counted in one of the known ways. meter counts what has passed already, so it may
// be passed a little: only the traffic of egress is counted so, as nobody knows the bytes of a
// tunnel before they go. Whatever an action spends stays tx, which never passes the limit.
func TestBudgetCounters(t *testing.T) {
	c := load(t)
	for _, name := range c.Budgets.Budgets.Keys {
		counter := c.Budgets.Budgets.Items[name].Counter
		if !slices.Contains(budgetCounters, counter) {
			t.Errorf("budgets.yaml %s: counter %q is not one of %v", name, counter, budgetCounters)
		}
		if (counter == "meter") != (name == "egress_mib_per_day") {
			t.Errorf("budgets.yaml %s: counter %s; meter is egress_mib_per_day's alone", name, counter)
		}
	}
}

// Scope limits, point budgets and budget targets point at each other.
func TestBudgetsAreDeclared(t *testing.T) {
	c := load(t)
	has := func(where, b string) {
		t.Helper()
		if _, ok := c.Budgets.Budgets.Get(b); !ok {
			t.Errorf("%s: budget %q is not in budgets.yaml", where, b)
		}
	}
	for _, name := range c.Scopes.Scopes.Keys {
		for _, l := range c.Scopes.Scopes.Items[name].Limits.Keys {
			has("scopes.yaml "+name, l)
		}
	}
	for _, name := range c.Points.Points.Keys {
		p := c.Points.Points.Items[name]
		for _, b := range p.Budgets {
			has("points.yaml "+name, b)
		}
		for _, part := range p.Parts.Keys {
			for _, b := range p.Parts.Items[part].Budgets {
				has("points.yaml "+name+"."+part, b)
			}
		}
	}
	for _, name := range c.Budgets.Budgets.Keys {
		for _, target := range c.Budgets.Budgets.Items[name].Applies {
			_, isPoint := c.Points.Points.Get(target)
			if !isPoint && !scopeRef(c, target) && !slices.Contains(budgetTargets, target) {
				t.Errorf("budgets.yaml %s: applies to %q, which is no scope, point or known target", name, target)
			}
		}
	}
}

// errorWhere are the surfaces errors.yaml says a code is answered on.
var errorWhere = []string{"addon_api", "handshake", "bot_proxy", "messages", "install", "admin", "ui_bundle", "legacy"}

// errorValueName is what a value of a closed list is named like.
var errorValueName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func TestErrors(t *testing.T) {
	c := load(t)
	seen := map[string]bool{}
	for _, code := range c.Errors.Errors.Keys {
		e := c.Errors.Errors.Items[code]
		if seen[code] {
			t.Errorf("errors.yaml: duplicate %s", code)
		}
		seen[code] = true
		// 202 confirmation_pending is a code too: the action waits for the subscriber.
		if e.Status < 200 || e.Status > 599 {
			t.Errorf("errors.yaml %s: status %d", code, e.Status)
		}
		if e.Text["ru"] == "" || e.Text["en"] == "" || e.Hint["ru"] == "" || e.Hint["en"] == "" {
			t.Errorf("errors.yaml %s: text and hint need ru and en", code)
		}
		if len(e.Where) == 0 || slices.ContainsFunc(e.Where, func(w string) bool { return !slices.Contains(errorWhere, w) }) {
			t.Errorf("errors.yaml %s: where %v is not within %v", code, e.Where, errorWhere)
		}
		checkErrorValues(t, code, e)
	}
	bm := c.BotMethods
	refs := []string{}
	for _, ch := range bm.Checks {
		refs = append(refs, ch.Error)
	}
	for _, k := range bm.Chats.Keys {
		if e := bm.Chats.Items[k].Error; e != "" {
			refs = append(refs, e)
		}
	}
	for _, r := range refs {
		if !seen[r] {
			t.Errorf("bot_methods.yaml: error %q is not in errors.yaml", r)
		}
	}
}

// checkErrorValues: a closed list of values belongs to a code that carries a value, and each
// value is a name with its meaning in both languages.
func checkErrorValues(t *testing.T, code string, e ErrorCode) {
	t.Helper()
	if len(e.Values.Keys) > 0 && e.Value == "" {
		t.Errorf("errors.yaml %s: values without value", code)
	}
	for _, v := range e.Values.Keys {
		if text := e.Values.Items[v]; !errorValueName.MatchString(v) || text["ru"] == "" || text["en"] == "" {
			t.Errorf("errors.yaml %s values.%s: a name and ru and en", code, v)
		}
	}
}

// The reasons of grant_suspended are the ones the grant's states rest on (§4.9, §11.4); the
// panel, the SDK and the admin's card read them from here.
func TestGrantSuspendedReasons(t *testing.T) {
	e, ok := load(t).Errors.Errors.Get("grant_suspended")
	want := []string{"admin", "emergency_stop", "revoked", "key_revoked", "outdated", "dev_mode"}
	if !ok || e.Value != "reason" || !slices.Equal(e.Values.Keys, want) {
		t.Errorf("grant_suspended values %v, want %v", e.Values.Keys, want)
	}
}

// hintPlaceholder is a {name} of a hint, filled from errors[0].value; {{…}} is text the author
// writes as it is, such as the {{mikan:import:<app>}} placeholder of bot links.
var hintPlaceholder = regexp.MustCompile(`(?:^|[^{])\{([a-z_]+)\}`)

// A hint names only what errors[0].value carries (value), so the panel can fill it: any other
// placeholder would reach the author as it is.
func TestErrorHintPlaceholders(t *testing.T) {
	c := load(t)
	for _, code := range c.Errors.Errors.Keys {
		e := c.Errors.Errors.Items[code]
		for lang, hint := range e.Hint {
			for _, m := range hintPlaceholder.FindAllStringSubmatch(hint, -1) {
				if m[1] != e.Value {
					t.Errorf("errors.yaml %s: the %s hint has {%s}, errors[0].value is %q", code, lang, m[1], e.Value)
				}
			}
		}
	}
}

// keyFamily is a family of idempotency keys where the SDK makes them.
var keyFamily = regexp.MustCompile(`(?m)^\tfamily\w+ += "(\w+)"`)

// An author without an SDK makes his keys by the hint. A family no SDK has misleads him: a key of the
// interaction, which goes on for half an hour, gives a second purchase the answer to the first.
func TestIdempotencyHintNamesTheKeysOfTheSDK(t *testing.T) {
	source, err := os.ReadFile("../../sdk/addon-go/internal/item/item.go")
	if err != nil {
		t.Fatal(err)
	}
	var made []string
	for _, m := range keyFamily.FindAllStringSubmatch(string(source), -1) {
		made = append(made, m[1]+":")
	}
	if len(made) == 0 {
		t.Fatal("item.go of the Go SDK has no family of keys where this test looks for them")
	}
	for lang, hint := range load(t).Errors.Errors.Items["idempotency_required"].Hint {
		if _, named, _ := strings.Cut(strings.TrimSuffix(hint, ")"), "("); named != strings.Join(made, ", ") {
			t.Errorf("the %s hint names the keys %q, the SDK makes %q", lang, named, made)
		}
	}
}

// chats of a method is [contacts] or [contacts, granted]; only sending, editing and
// deleting own messages reach the chats the admin granted.
func TestBotMethodChats(t *testing.T) {
	c := load(t)
	bm := c.BotMethods
	for _, k := range bm.Chats.Keys {
		if k != "contacts" && k != "granted" && k != "closed" {
			t.Errorf("bot_methods.yaml chats: unknown kind %q", k)
		}
	}
	never := map[string]bool{}
	for _, g := range bm.Never.Keys {
		for _, m := range bm.Never.Items[g].Methods {
			never[m] = true
		}
	}
	for _, name := range bm.Methods.Keys {
		m, w := bm.Methods.Items[name], "bot_methods.yaml "+name
		if never[name] {
			t.Errorf("%s: both allowed and in never", w)
		}
		if len(m.Chats) == 0 || m.Chats[0] != "contacts" {
			t.Errorf("%s: chats %v must start with contacts", w, m.Chats)
		}
		for _, ch := range m.Chats {
			if ch != "contacts" && ch != "granted" {
				t.Errorf("%s: chats %q is neither contacts nor granted", w, ch)
			}
		}
		writes := m.Message || strings.HasPrefix(name, "edit") || strings.HasPrefix(name, "delete") && strings.HasSuffix(name, "Message") ||
			name == "deleteMessages"
		if slices.Contains(m.Chats, "granted") && !writes {
			t.Errorf("%s: granted on a method that neither sends nor edits nor deletes messages", w)
		}
		params, err := bm.ParamsOf(m)
		if err != nil {
			t.Errorf("%s: %v", w, err)
		}
		for p, rule := range params {
			if _, ok := bm.Rules.Get(rule); !ok {
				t.Errorf("%s.%s: rule %q is not in rules", w, p, rule)
			}
			if _, denied := bm.DeniedParams.Get(p); denied {
				t.Errorf("%s.%s: the parameter is in denied_params", w, p)
			}
		}
	}
}

// An attribute of a rule written without a value would read as one that is not there, and granted
// that is not there leaves everything open.
func TestBotRuleRefusesEmptyAttributes(t *testing.T) {
	for _, empty := range []string{"[]", "{}", "", "~"} {
		var r BotRule
		err := yaml.Unmarshal([]byte("kind: object\ntype: object\nfields: {text: plain}\ngranted: "+empty+"\n"), &r)
		if err == nil || !strings.Contains(err.Error(), "granted has no value") {
			t.Errorf("granted: %s: got %v", empty, err)
		}
	}
}

// The official bot's ceiling stays within what scopes.yaml gives an official addon.
func TestOfficialCeilingWithinScopes(t *testing.T) {
	c := load(t)
	tg := c.Telegram
	tier := tg.Addon.Tier
	for _, e := range tg.Ceiling {
		s, ok := c.Scopes.Scopes.Get(e.Scope)
		if !ok {
			t.Errorf("ceiling %s: not in scopes.yaml", e.Scope)
			continue
		}
		if !slices.Contains(s.Tiers, tier) {
			t.Errorf("ceiling %s: tier %s is not in %v", e.Scope, tier, s.Tiers)
		}
		for _, o := range e.Objects {
			if !slices.Contains(s.Objects.Allowed, o) {
				t.Errorf("ceiling %s: selector %s is not allowed", e.Scope, o)
			}
		}
		for _, f := range e.Fields {
			if f != s.Fields.Base && !slices.Contains(s.Fields.Optional, f) {
				t.Errorf("ceiling %s: field class %s cannot be asked for", e.Scope, f)
			}
		}
		for _, x := range tg.Excluded.Keys {
			if x == e.Scope {
				t.Errorf("ceiling %s: also excluded", e.Scope)
			}
		}
	}
	for _, p := range tg.Addon.Points {
		if _, ok := c.Points.Points.Get(p); !ok {
			t.Errorf("addon.points: %s is not in points.yaml", p)
		}
	}
	for _, k := range tg.V2.Map.Keys {
		if !slices.Contains(tg.V2.Grant, k) {
			t.Errorf("v2.map.%s: not in v2.grant", k)
		}
	}
}

// operationId is unique across every file that lists operations by id.
func TestOperationIDsUnique(t *testing.T) {
	c := load(t)
	seen := map[string]string{}
	for _, f := range c.Operations {
		for _, op := range f.Operations {
			where := path.Join("operations", f.Name)
			if prev, dup := seen[op.Op]; dup {
				t.Errorf("%s: %s is already in %s", where, op.Op, prev)
			}
			seen[op.Op] = where
		}
	}
	inNever := map[string]int{}
	for i, r := range c.Never {
		for _, id := range r.Match.Ops {
			if prev, dup := inNever[id]; dup {
				t.Errorf("never.yaml: %s is in rules %d and %d", id, prev, i)
			}
			inNever[id] = i
		}
	}
}

// noJSONAnswer are the operations whose answer the contract cannot show: the bytes of a value as they
// were written, and the OpenAPI document of the grant.
var noJSONAnswer = []string{"get-addon-kv", "get-addon-openapi"}

// Addon-only operations: ids and paths unique and apart from the panel's table, account
// operations always tied to an interaction, mutating ones always idempotent or inbox-bound, each
// with an example of its answer.
func TestAddonAPIOperations(t *testing.T) {
	c := load(t)
	seen := map[string]bool{}
	routes := map[string]bool{}
	for _, op := range c.AllOperations() {
		seen[op.Op] = true
		routes[op.Method+" "+op.Path] = true
	}
	for _, a := range c.AddonAPI.Areas {
		for _, op := range a.Operations {
			where := "addon_api.yaml " + op.Op
			if seen[op.Op] {
				t.Errorf("%s: id is taken", where)
			}
			seen[op.Op] = true
			route := op.Method + " " + op.Path
			if routes[route] {
				t.Errorf("%s: %s is taken", where, route)
			}
			routes[route] = true
			if strings.HasPrefix(op.Path, "/api/v1/accounts/") && op.Interaction != "required" {
				t.Errorf("%s: an account operation without interaction: required", where)
			}
			if !slices.Contains([]string{"", "required"}, op.Interaction) || !slices.Contains([]string{"", "required"}, op.Idempotency) {
				t.Errorf("%s: interaction and idempotency are empty or required", where)
			}
			if op.Ru == "" {
				t.Errorf("%s: no ru text", where)
			}
			checkRatedOperation(t, where, op)
			if op.Response.Kind == 0 && op.Status != http.StatusNoContent && !slices.Contains(noJSONAnswer, op.Op) {
				t.Errorf("%s: no example of the answer", where)
			}
		}
	}
}

// checkRatedOperation: rate is empty, protocol or read. A call of either takes no key, one of the
// protocol is the addon's own (no scope, no interaction), and the contract shows what it answers,
// as an SDK is written against that answer alone; a call for an inbox item reads and changes
// nothing.
func checkRatedOperation(t *testing.T, where string, op AddonAPIOperation) {
	t.Helper()
	if !slices.Contains([]string{"", RateProtocol, RateRead}, op.Rate) {
		t.Errorf("%s: rate %q", where, op.Rate)
	}
	if op.Item != "" && (op.Item != ItemOptional || op.Rate != RateRead) {
		t.Errorf("%s: item %q with rate %q", where, op.Item, op.Rate)
	}
	if op.Rate == "" {
		return
	}
	if op.Idempotency != "" || op.Rate == RateProtocol && (op.Scope != "" || op.Interaction != "") {
		t.Errorf("%s: a %s call with a key, or one of the protocol with a scope or an interaction", where, op.Rate)
	}
	if op.Response.Kind == 0 && op.Status == 0 {
		t.Errorf("%s: a %s call without a response or a status", where, op.Rate)
	}
	if op.Rate == RateRead && (op.Response.Kind == 0 && op.Status != http.StatusNoContent || op.Method != "GET" && op.Request.Kind == 0) {
		t.Errorf("%s: a read shows its request and its response", where)
	}
}

// The handshake, the inbox, the settings and the status report are the protocol's calls: they
// count in rps and not in mutations, or a poll and an answer would eat the addon's changes.
// Reads are the calls that change nothing in the panel though they are POST, and the value of a
// secret beside them. Both lists are pinned: a call marked so leaves the limit of changes, so
// adding one is a decision, not a side effect of an edit.
func TestRatedOperations(t *testing.T) {
	c := load(t)
	rated := map[string][]string{}
	for _, a := range c.AddonAPI.Areas {
		for _, op := range a.Operations {
			rated[op.Rate] = append(rated[op.Rate], op.Op)
		}
	}
	for rate, want := range map[string][]string{
		RateProtocol: {"create-addon-session", "poll-addon-inbox", "answer-addon-inbox", "extend-addon-inbox", "ack-addon-inbox", "get-addon-settings", "report-addon-status"},
		RateRead:     {"set-account-menu", "set-account-current", "batch-get-users", "fetch-addon-net", "verify-addon-secret", "hmac-addon-secret", "get-addon-secret"},
	} {
		if !slices.Equal(rated[rate], want) {
			t.Errorf("%s calls %v, want %v", rate, rated[rate], want)
		}
	}
}

// textRefusal is a refusal the text of an operation names: its status and code, such as
// 404 lease_unknown.
var textRefusal = regexp.MustCompile("\\b([2-5][0-9]{2}) `?([a-z]+(?:_[a-z]+)+)")

// The refusals an operation's text names are codes of errors.yaml with their statuses: an author
// writes the branches of an addon by them.
func TestAddonAPITextsNameRealCodes(t *testing.T) {
	c := load(t)
	named := map[string]bool{}
	for _, a := range c.AddonAPI.Areas {
		for _, op := range a.Operations {
			for _, m := range textRefusal.FindAllStringSubmatch(op.Ru, -1) {
				e, ok := c.Errors.Errors.Get(m[2])
				if !ok || strconv.Itoa(e.Status) != m[1] {
					t.Errorf("addon_api.yaml %s: %s %s, errors.yaml has status %d", op.Op, m[1], m[2], e.Status)
				}
				named[m[2]] = true
			}
		}
	}
	for _, code := range []string{"lease_unknown", "egress_denied", "fetch_failed", "fetch_timeout", "secret_unknown", "secret_unset", "secret_ref_only", "secret_host_denied", "inject_invalid"} {
		if !named[code] {
			t.Errorf("addon_api.yaml: no operation names %s", code)
		}
	}
}

// The example of net/fetch keeps to the limits of egress.yaml: an author copies it.
func TestFetchExampleKeepsTheLimits(t *testing.T) {
	c := load(t)
	fetch := addonOperation(t, c, "fetch-addon-net")
	var req struct {
		Method    string            `yaml:"method"`
		URL       string            `yaml:"url"`
		Headers   map[string]string `yaml:"headers"`
		Body      string            `yaml:"body"`
		Secrets   []string          `yaml:"secrets"`
		TimeoutMS int               `yaml:"timeout_ms"`
	}
	if err := fetch.Request.Decode(&req); err != nil {
		t.Fatal(err)
	}
	f := c.Egress.Fetch
	if !slices.Contains(f.Methods, req.Method) || !strings.HasPrefix(req.URL, "https://") || len(req.Secrets) == 0 || len(req.Secrets) > f.SecretsMax ||
		req.TimeoutMS < f.TimeoutMS.Min || req.TimeoutMS > f.TimeoutMS.Max {
		t.Errorf("addon_api.yaml fetch-addon-net: request %+v is over egress.yaml fetch", req)
	}
	verify := addonOperation(t, c, "verify-addon-secret")
	var check struct {
		Data string `yaml:"data"`
		MAC  string `yaml:"mac"`
		Alg  string `yaml:"alg"`
	}
	if err := verify.Request.Decode(&check); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Egress.Verify.Algs.Get(check.Alg); !ok || check.Data == "" || check.MAC == "" {
		t.Errorf("addon_api.yaml verify-addon-secret: request %+v", check)
	}
}

// addonOperation is an operation of addon_api.yaml by its id.
func addonOperation(t *testing.T, c *Contract, id string) AddonAPIOperation {
	t.Helper()
	for _, a := range c.AddonAPI.Areas {
		if i := slices.IndexFunc(a.Operations, func(op AddonAPIOperation) bool { return op.Op == id }); i >= 0 {
			return a.Operations[i]
		}
	}
	t.Fatalf("operation %s is not in addon_api.yaml", id)
	return AddonAPIOperation{}
}
