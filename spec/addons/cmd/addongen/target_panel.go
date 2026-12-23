package main

import (
	"bytes"
	"fmt"
	"go/format"
	"maps"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	addonspec "mikan/spec/addons"
)

// panelPath is the panel's tables of the contract; danger.go and consent.go next to it read them.
const panelPath = "internal/panel/addons/spec/zz_generated.go"

func init() {
	register(target{name: "panel", render: renderPanel})
}

// panelWriter writes the generated Go source; vocabularies turn contract values into names.
type panelWriter struct {
	b          bytes.Buffer
	levels     []string
	tiers      []string
	selectors  []string
	fieldClass []string
}

func renderPanel(c *addonspec.Contract) (map[string][]byte, error) {
	w := &panelWriter{levels: c.Points.DangerLevels, tiers: c.Points.Tiers,
		selectors: panelSelectors(c.Scopes), fieldClass: panelFieldClasses(c.Fields)}
	w.b.WriteString(panelHeader)
	w.b.WriteString(panelProtocolTypes)
	w.writeVocabularies()
	steps := []struct {
		file  string
		write func() error
	}{
		{"scopes.yaml", func() error { return w.writeScopes(c.Scopes, c.Budgets) }},
		{"scopes.yaml combos", func() error { return w.writeCombos(c.Scopes.Combos) }},
		{"budgets.yaml", func() error { return w.writeBudgets(c.Budgets) }},
		{"errors.yaml", func() error { return w.writeErrors(c.Errors) }},
		{"fields.yaml", func() error { return w.writeFieldClasses(c.Fields) }},
		{"fields.yaml parts", func() error { return w.writeFieldParts(c) }},
		{"points.yaml", func() error { return w.writePoints(c.Points) }},
		{"features.yaml", func() error { return w.writeFeatures(c.Features) }},
		{"host_features.yaml", func() error { return w.writeHostFeatures(c.HostFeatures) }},
		{"inbox.yaml", func() error { return w.writeInbox(c.Inbox) }},
		{"addon_api.yaml", func() error { return w.writeRatedOps(c.AddonAPI) }},
		{"egress.yaml", func() error { return w.writeEgressRules(c.Egress) }},
		{"manifest.schema.json", func() error { return w.writeRuntimeLimits(c.ManifestSchema) }},
	}
	for _, s := range steps {
		if err := s.write(); err != nil {
			return nil, fmt.Errorf("%s: %w", s.file, err)
		}
	}
	src, err := format.Source(w.b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("gofmt of the panel tables: %w", err)
	}
	return map[string][]byte{panelPath: src}, nil
}

// panelSelectors are every selector some scope allows, sorted.
func panelSelectors(s addonspec.ScopesFile) []string {
	set := map[string]bool{}
	for _, sc := range s.Scopes.Items {
		for _, o := range sc.Objects.Allowed {
			set[o] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// panelFieldClasses are every class fields.yaml gives, sorted.
func panelFieldClasses(fields map[string]map[string]string) []string {
	set := map[string]bool{}
	for _, model := range fields {
		for _, class := range model {
			set[class] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// writeVocabularies writes the constants every table below refers to.
func (w *panelWriter) writeVocabularies() {
	w.b.WriteString("\n// Danger levels of §4.2 in the order of points.yaml: a larger value is more dangerous.\nconst (\n")
	for i, l := range w.levels {
		fmt.Fprintf(&w.b, "\tDanger%s Danger = %d\n", panelIdent(l), i+1)
	}
	w.b.WriteString(")\n\n// String is the level's name in the contract.\nfunc (d Danger) String() string {\n\tswitch d {\n")
	for _, l := range w.levels {
		fmt.Fprintf(&w.b, "\tcase Danger%s:\n\t\treturn %q\n", panelIdent(l), l)
	}
	w.b.WriteString("\t}\n\treturn \"\"\n}\n")
	w.writeStringConsts("Tier", "Trust tiers of §2.5.", w.tiers)
	w.writeStringConsts("Selector", "Selectors of §4.1 that some scope allows.", w.selectors)
	w.writeStringConsts("Field", "Field classes of §9.1.", w.fieldClass)
}

func (w *panelWriter) writeStringConsts(typ, doc string, values []string) {
	fmt.Fprintf(&w.b, "\n// %s\nconst (\n", doc)
	for _, v := range values {
		fmt.Fprintf(&w.b, "\t%s%s %s = %q\n", typ, panelIdent(v), panelTypeOf(typ), v)
	}
	w.b.WriteString(")\n")
}

// panelTypeOf is the Go type of a vocabulary's constants.
func panelTypeOf(prefix string) string {
	if prefix == "Field" {
		return "FieldClass"
	}
	return prefix
}

// panelIdent turns a contract name such as bot_contacts or before.user.create into BotContacts.
func panelIdent(name string) string {
	var b strings.Builder
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r < '0' || r > 'z' || r == '_' }) {
		b.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	return b.String()
}

// ref is the constant of a vocabulary value; a value outside the vocabulary is a contract bug.
func (w *panelWriter) ref(typ, value string) (string, error) {
	vocab := map[string][]string{"Danger": w.levels, "Tier": w.tiers, "Selector": w.selectors, "Field": w.fieldClass}[typ]
	if !slices.Contains(vocab, value) {
		return "", fmt.Errorf("%q is not a %s", value, strings.ToLower(typ))
	}
	return typ + panelIdent(value), nil
}

// refs writes a slice literal of vocabulary constants.
func (w *panelWriter) refs(typ string, values []string) (string, error) {
	if len(values) == 0 {
		return "nil", nil
	}
	out := make([]string, len(values))
	for i, v := range values {
		r, err := w.ref(typ, v)
		if err != nil {
			return "", err
		}
		out[i] = r
	}
	return "[]" + panelTypeOf(typ) + "{" + strings.Join(out, ", ") + "}", nil
}

// refMap writes a map literal from vocabulary keys to vocabulary values, sorted by key.
func (w *panelWriter) refMap(keyTyp, valTyp string, m map[string]string) (string, error) {
	if len(m) == 0 {
		return "nil", nil
	}
	var items []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		key, err := w.ref(keyTyp, k)
		if err != nil {
			return "", err
		}
		val, err := w.ref(valTyp, m[k])
		if err != nil {
			return "", err
		}
		items = append(items, key+": "+val)
	}
	return "map[" + panelTypeOf(keyTyp) + "]" + panelTypeOf(valTyp) + "{" + strings.Join(items, ", ") + "}", nil
}

func panelText(t addonspec.Text) (string, error) {
	if t["ru"] == "" || t["en"] == "" {
		return "", fmt.Errorf("want ru and en, got %d languages", len(t))
	}
	return fmt.Sprintf("Text{Ru: %q, En: %q}", t["ru"], t["en"]), nil
}

func panelStrings(values []string) string {
	if len(values) == 0 {
		return "nil"
	}
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	return "[]string{" + strings.Join(quoted, ", ") + "}"
}

// panelAmount turns a number, a size, null or an empty list into an Amount literal.
func panelAmount(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "Amount{}", nil
	case int:
		return fmt.Sprintf("Amount{N: %d, Set: true}", x), nil
	case []any:
		if len(x) == 0 {
			return "Amount{}", nil
		}
	case string:
		size, err := addonspec.ParseSize(x)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Amount{N: %d, Set: true}", size.Bytes()), nil
	}
	return "", fmt.Errorf("amount %v: want a number, a size, null or []", v)
}

// writeScopes writes the scope catalogue keyed by name, plus the names in the file's order.
func (w *panelWriter) writeScopes(s addonspec.ScopesFile, budgets addonspec.BudgetsFile) error {
	w.b.WriteString("\n// ScopeNames are the scopes in the order of scopes.yaml, which the consent window follows.\n")
	fmt.Fprintf(&w.b, "var ScopeNames = %s\n", panelStrings(s.Scopes.Keys))
	w.b.WriteString("\n// Scopes is the scope catalogue of §4.3 by name.\nvar Scopes = map[string]Scope{\n")
	for _, name := range slices.Sorted(maps.Keys(s.Scopes.Items)) {
		sc := s.Scopes.Items[name]
		if err := w.writeScope(name, sc, budgets); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	w.b.WriteString("}\n")
	return nil
}

func (w *panelWriter) writeScope(name string, sc addonspec.Scope, budgets addonspec.BudgetsFile) error {
	title, err := panelText(sc.Title)
	if err != nil {
		return fmt.Errorf("title: %w", err)
	}
	consent, err := panelText(sc.Consent)
	if err != nil {
		return fmt.Errorf("consent: %w", err)
	}
	tiers, err := w.refs("Tier", sc.Tiers)
	if err != nil {
		return err
	}
	objects, err := w.scopeObjects(sc.Objects)
	if err != nil {
		return err
	}
	fields, err := w.scopeFields(sc.Fields)
	if err != nil {
		return err
	}
	danger, err := w.scopeDanger(sc.Danger)
	if err != nil {
		return err
	}
	limits, err := w.scopeLimits(name, sc.Limits, budgets)
	if err != nil {
		return err
	}
	tierLimits, err := w.scopeTierLimits(sc.TierLimits)
	if err != nil {
		return err
	}
	fmt.Fprintf(&w.b, "\t%q: {Name: %q, Phase: %q, Resource: %q, Tiers: %s, DevMode: %t, Exclusive: %t,\n\t\t%s, %s,\n\t\tDanger: %s,\n\t\tLimits: %s,\n\t\tTierLimits: %s,\n%s\t\tTitle: %s,\n\t\tConsent: %s},\n",
		name, name, sc.Phase, sc.Resource, tiers, sc.DevMode, sc.Exclusive, objects, fields, danger, limits, tierLimits, scopeRequires(sc), title, consent)
	return nil
}

// scopeRequires is the line of the scopes a scope does nothing without, "" for one that needs none.
func scopeRequires(sc addonspec.Scope) string {
	if len(sc.Requires)+len(sc.RequiresInPhase1) == 0 {
		return ""
	}
	return fmt.Sprintf("\t\tRequires: %s, RequiresInPhase1: %s,\n", panelStrings(sc.Requires), panelStrings(sc.RequiresInPhase1))
}

// scopeTierLimits writes what narrows the scope for a tier, sorted by tier.
func (w *panelWriter) scopeTierLimits(limits map[string]addonspec.TierLimit) (string, error) {
	if len(limits) == 0 {
		return "nil", nil
	}
	var items []string
	for _, tier := range slices.Sorted(maps.Keys(limits)) {
		key, err := w.ref("Tier", tier)
		if err != nil {
			return "", err
		}
		l := limits[tier]
		items = append(items, fmt.Sprintf("%s: {Decisions: %s, NoOutputChannels: %t}", key, panelStrings(l.Decisions), l.NoOutputChannels))
	}
	return "map[Tier]TierLimit{" + strings.Join(items, ", ") + "}", nil
}

func (w *panelWriter) scopeObjects(o addonspec.Objects) (string, error) {
	allowed, err := w.refs("Selector", o.Allowed)
	if err != nil {
		return "", err
	}
	def := `""`
	if o.Default != nil {
		if !slices.Contains(o.Allowed, *o.Default) {
			return "", fmt.Errorf("default selector %q is not allowed", *o.Default)
		}
		if def, err = w.ref("Selector", *o.Default); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("Objects: %s, DefaultObjects: %s", allowed, def), nil
}

func (w *panelWriter) scopeFields(f addonspec.FieldsSpec) (string, error) {
	base, err := w.ref("Field", f.Base)
	if err != nil {
		return "", err
	}
	optional, err := w.refs("Field", f.Optional)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("BaseFields: %s, OptionalFields: %s", base, optional), nil
}

func (w *panelWriter) scopeDanger(d addonspec.ScopeDanger) (string, error) {
	base, err := w.ref("Danger", d.Base)
	if err != nil {
		return "", err
	}
	objects, err := w.refMap("Selector", "Danger", d.Objects)
	if err != nil {
		return "", err
	}
	fields, err := w.refMap("Field", "Danger", d.Fields)
	if err != nil {
		return "", err
	}
	tiers, err := w.refMap("Tier", "Danger", d.Tiers)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("ScopeDanger{Base: %s, Objects: %s, Fields: %s, Tiers: %s, Combos: %s}",
		base, objects, fields, tiers, panelStrings(d.Combos)), nil
}

// scopeLimits writes the scope's budgets in the file's order; each must be in budgets.yaml.
func (w *panelWriter) scopeLimits(scope string, limits addonspec.Ordered[addonspec.Limit], budgets addonspec.BudgetsFile) (string, error) {
	if len(limits.Keys) == 0 {
		return "nil", nil
	}
	var items []string
	for _, name := range limits.Keys {
		if _, ok := budgets.Budgets.Get(name); !ok {
			return "", fmt.Errorf("scope %s: limit %s is not in budgets.yaml", scope, name)
		}
		l, _ := limits.Get(name)
		def, err := panelAmount(l.Default)
		if err != nil {
			return "", fmt.Errorf("scope %s: limit %s: %w", scope, name, err)
		}
		limitMax, err := panelAmount(l.Max)
		if err != nil {
			return "", fmt.Errorf("scope %s: limit %s: %w", scope, name, err)
		}
		tiers, err := w.refs("Tier", l.Tiers)
		if err != nil {
			return "", fmt.Errorf("scope %s: limit %s: %w", scope, name, err)
		}
		items = append(items, fmt.Sprintf("{Name: %q, Default: %s, Max: %s, Tiers: %s}", name, def, limitMax, tiers))
	}
	return "[]ScopeLimit{\n\t\t\t" + strings.Join(items, ",\n\t\t\t") + "}", nil
}

// panelWhen is the strict shape of a combo's when: one condition or all_of a list of them.
type panelWhen struct {
	Permission    *panelPermissionCond `yaml:"permission"`
	Secret        *panelSecretCond     `yaml:"secret"`
	SettingsField *panelSettingsCond   `yaml:"settings_field"`
	GrantedChat   *panelChatCond       `yaml:"granted_chat"`
	AllOf         []panelWhen          `yaml:"all_of"`
}

type panelPermissionCond struct {
	Scope                     string   `yaml:"scope"`
	Objects                   string   `yaml:"objects"`
	ObjectsAny                []string `yaml:"objects_any"`
	FieldsAny                 []string `yaml:"fields_any"`
	PredicateUsesSelfWritable bool     `yaml:"predicate_uses_self_writable"`
}

type panelSecretCond struct {
	DeliveryAny []string `yaml:"delivery_any"`
	WithHosts   bool     `yaml:"with_hosts"`
}

type panelSettingsCond struct {
	ExtensionsAny []string `yaml:"extensions_any"`
}

// panelChatCond is over the chats the admin granted (§8.9): public is the one thing asked of them.
type panelChatCond struct {
	Public bool `yaml:"public"`
}

// panelThen is a combo's effect. danger and danger_min both lift the level: crit is the top
// level a grant can reach, so setting it and raising to it are the same.
type panelThen struct {
	Danger         string `yaml:"danger"`
	DangerMin      string `yaml:"danger_min"`
	TreatObjectsAs string `yaml:"treat_objects_as"`
}

// panelDecodeNode decodes a yaml node refusing unknown keys, like the contract's loader.
func panelDecodeNode(n *yaml.Node, out any) error {
	raw, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	return dec.Decode(out)
}

// writeCombos writes the combination rules of §4.2 in the file's order.
func (w *panelWriter) writeCombos(combos addonspec.Ordered[addonspec.Combo]) error {
	w.b.WriteString("\n// Combos are the combination rules of §4.2 and §9.3 in the order of scopes.yaml.\nvar Combos = []Combo{\n")
	for _, id := range combos.Keys {
		combo, _ := combos.Get(id)
		if err := w.writeCombo(id, combo); err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
	}
	w.b.WriteString("}\n")
	return nil
}

func (w *panelWriter) writeCombo(id string, combo addonspec.Combo) error {
	var when panelWhen
	if err := panelDecodeNode(&combo.When, &when); err != nil {
		return fmt.Errorf("when: %w", err)
	}
	var then panelThen
	if err := panelDecodeNode(&combo.Then, &then); err != nil {
		return fmt.Errorf("then: %w", err)
	}
	conds, err := w.comboConditions(when)
	if err != nil {
		return err
	}
	effect, err := w.comboEffect(then, len(conds))
	if err != nil {
		return err
	}
	selfWritable := "nil"
	if len(combo.SelfWritable) > 0 {
		var items []string
		for _, scope := range slices.Sorted(maps.Keys(combo.SelfWritable)) {
			items = append(items, fmt.Sprintf("%q: %s", scope, strings.TrimPrefix(panelStrings(combo.SelfWritable[scope]), "[]string")))
		}
		selfWritable = "map[string][]string{" + strings.Join(items, ", ") + "}"
	}
	fmt.Fprintf(&w.b, "\t{ID: %q,\n\t\tWhen: []Condition{\n\t\t\t%s},\n\t\tSelfWritable: %s,\n\t\tThen: %s},\n",
		id, strings.Join(conds, ",\n\t\t\t"), selfWritable, effect)
	return nil
}

// comboConditions flattens when into a list of conditions that must all hold.
func (w *panelWriter) comboConditions(when panelWhen) ([]string, error) {
	set := 0
	for _, isSet := range []bool{when.Permission != nil, when.Secret != nil, when.SettingsField != nil, when.GrantedChat != nil, when.AllOf != nil} {
		if isSet {
			set++
		}
	}
	if set != 1 {
		return nil, fmt.Errorf("when wants exactly one of permission, secret, settings_field, granted_chat, all_of")
	}
	switch {
	case when.Secret != nil:
		return []string{fmt.Sprintf("{On: ConditionSecret, DeliveryAny: %s, WithHosts: %t}",
			panelStrings(when.Secret.DeliveryAny), when.Secret.WithHosts)}, nil
	case when.SettingsField != nil:
		return []string{fmt.Sprintf("{On: ConditionSettingsField, ExtensionsAny: %s}", panelStrings(when.SettingsField.ExtensionsAny))}, nil
	case when.GrantedChat != nil:
		if !when.GrantedChat.Public {
			return nil, fmt.Errorf("granted_chat wants public: true")
		}
		return []string{"{On: ConditionPublicChat}"}, nil
	case when.Permission != nil:
		cond, err := w.permissionCondition(*when.Permission)
		return []string{cond}, err
	}
	var out []string
	for _, sub := range when.AllOf {
		if sub.AllOf != nil {
			return nil, fmt.Errorf("all_of inside all_of")
		}
		conds, err := w.comboConditions(sub)
		if err != nil {
			return nil, err
		}
		out = append(out, conds...)
	}
	return out, nil
}

func (w *panelWriter) permissionCondition(p panelPermissionCond) (string, error) {
	objects := p.ObjectsAny
	if p.Objects != "" {
		if len(objects) > 0 {
			return "", fmt.Errorf("permission has both objects and objects_any")
		}
		objects = []string{p.Objects}
	}
	sel, err := w.refs("Selector", objects)
	if err != nil {
		return "", err
	}
	fields, err := w.refs("Field", p.FieldsAny)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("{On: ConditionPermission, Scope: %q, ObjectsAny: %s, FieldsAny: %s, PredicateUsesSelfWritable: %t}",
		p.Scope, sel, fields, p.PredicateUsesSelfWritable), nil
}

// comboEffect writes then. Treating objects as another selector concerns one permission, so
// such a rule may have only that permission's condition.
func (w *panelWriter) comboEffect(then panelThen, conditions int) (string, error) {
	switch {
	case then.TreatObjectsAs != "" && then.Danger == "" && then.DangerMin == "":
		if conditions != 1 {
			return "", fmt.Errorf("treat_objects_as wants a single permission condition")
		}
		sel, err := w.ref("Selector", then.TreatObjectsAs)
		return fmt.Sprintf("ComboEffect{TreatObjectsAs: %s}", sel), err
	case then.TreatObjectsAs == "" && (then.Danger == "") != (then.DangerMin == ""):
		level, err := w.ref("Danger", then.Danger+then.DangerMin)
		return fmt.Sprintf("ComboEffect{DangerAtLeast: %s}", level), err
	}
	return "", fmt.Errorf("then wants exactly one of danger, danger_min, treat_objects_as")
}

// writeBudgets writes the budgets of §4.6 by name.
func (w *panelWriter) writeBudgets(f addonspec.BudgetsFile) error {
	w.b.WriteString("\n// Budgets are the budgets of §4.6 by name.\nvar Budgets = map[string]Budget{\n")
	for _, name := range slices.Sorted(maps.Keys(f.Budgets.Items)) {
		bu := f.Budgets.Items[name]
		def, byTier, err := w.budgetDefault(bu.Default)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		budgetMax, err := panelAmount(bu.Max)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		window := ""
		if bu.Window != nil {
			window = *bu.Window
		}
		fmt.Fprintf(&w.b, "\t%q: {Name: %q, Unit: %q, Window: %q, Kind: %q, Default: %s, DefaultByTier: %s, Max: %s},\n",
			name, name, bu.Unit, window, bu.Kind, def, byTier, budgetMax)
	}
	w.b.WriteString("}\n")
	return nil
}

// budgetDefault splits a default by tier, such as egress_mib_per_day's, from a plain one.
func (w *panelWriter) budgetDefault(v any) (string, string, error) {
	byTier, ok := v.(map[string]any)
	if !ok {
		def, err := panelAmount(v)
		return def, "nil", err
	}
	var items []string
	for _, tier := range slices.Sorted(maps.Keys(byTier)) {
		ref, err := w.ref("Tier", tier)
		if err != nil {
			return "", "", err
		}
		n, isInt := byTier[tier].(int)
		if !isInt {
			return "", "", fmt.Errorf("default for %s: want a number", tier)
		}
		items = append(items, fmt.Sprintf("%s: %d", ref, n))
	}
	return "Amount{}", "map[Tier]int64{" + strings.Join(items, ", ") + "}", nil
}

// writeErrors writes the error codes of §6.6 by code.
func (w *panelWriter) writeErrors(f addonspec.ErrorsFile) error {
	w.b.WriteString("\n// Errors are the error codes of §6.6 by code.\nvar Errors = map[string]ErrorCode{\n")
	for _, code := range slices.Sorted(maps.Keys(f.Errors.Items)) {
		e := f.Errors.Items[code]
		text, err := panelText(e.Text)
		if err != nil {
			return fmt.Errorf("%s text: %w", code, err)
		}
		hint, err := panelText(e.Hint)
		if err != nil {
			return fmt.Errorf("%s hint: %w", code, err)
		}
		values, err := panelErrorValues(e.Values)
		if err != nil {
			return fmt.Errorf("%s values: %w", code, err)
		}
		fmt.Fprintf(&w.b, "\t%q: {Code: %q, Status: %d, Value: %q, Values: %s,\n\t\tText: %s,\n\t\tHint: %s},\n", code, code, e.Status, e.Value, values, text, hint)
	}
	w.b.WriteString("}\n")
	return nil
}

// panelErrorValues writes the closed list of an error's values in the file's order.
func panelErrorValues(values addonspec.Ordered[addonspec.Text]) (string, error) {
	if len(values.Keys) == 0 {
		return "nil", nil
	}
	items := make([]string, 0, len(values.Keys))
	for _, name := range values.Keys {
		text, err := panelText(values.Items[name])
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		items = append(items, fmt.Sprintf("{Name: %q, Text: %s}", name, text))
	}
	return "[]ErrorValue{\n\t\t\t" + strings.Join(items, ",\n\t\t\t") + "}", nil
}

// writeFieldClasses writes the class of each field of each model and schema of fields.yaml.
func (w *panelWriter) writeFieldClasses(fields map[string]map[string]string) error {
	w.b.WriteString("\n// FieldClasses give the class of each field by model or schema (§9.1): model.* by Go\n// field name, openapi.* by JSON name. The serializer projects a response through them.\nvar FieldClasses = map[string]map[string]FieldClass{\n")
	for _, model := range slices.Sorted(maps.Keys(fields)) {
		fmt.Fprintf(&w.b, "\t%q: {\n", model)
		for _, field := range slices.Sorted(maps.Keys(fields[model])) {
			ref, err := w.ref("Field", fields[model][field])
			if err != nil {
				return fmt.Errorf("%s.%s: %w", model, field, err)
			}
			fmt.Fprintf(&w.b, "\t\t%q: %s,\n", field, ref)
		}
		w.b.WriteString("\t},\n")
	}
	w.b.WriteString("}\n")
	return nil
}

// writeFieldParts writes the schemas another scope opens besides the answer's.
func (w *panelWriter) writeFieldParts(c *addonspec.Contract) error {
	w.b.WriteString("\n// FieldParts name the scope whose classes open a schema besides those of the scope of the answer it\n// is in (§16.3): an account under accounts:read has the names of the subscriptions users:read opens.\nvar FieldParts = map[string]string{\n")
	for _, schema := range slices.Sorted(maps.Keys(c.FieldParts)) {
		scope := c.FieldParts[schema]
		if _, ok := c.Fields[schema]; !ok {
			return fmt.Errorf("%s has no classes", schema)
		}
		if _, ok := c.Scopes.Scopes.Get(scope); !ok {
			return fmt.Errorf("%s: no scope %q", schema, scope)
		}
		fmt.Fprintf(&w.b, "\t%q: %q,\n", schema, scope)
	}
	w.b.WriteString("}\n")
	return nil
}

const panelHeader = `// Code generated by addongen; DO NOT EDIT.

// Package spec is the addon protocol v3 contract as the panel uses it: the scope catalogue,
// the combination rules of danger, the budgets, the error codes, the field classes, the
// extension points, the capabilities of the panel, the SDK and the host, the inbox, the runtime
// limits and the rules of a manifest's hosts and secrets, from spec/addons. Run
// ` + "`go run ./spec/addons/cmd/addongen`" + ` after a change there.
package spec

// Danger is a danger level of §4.2; the zero value is no level.
type Danger int

// Tier is a trust tier of an installation (§2.5).
type Tier string

// Selector says which objects a permission covers (§4.1).
type Selector string

// FieldClass is the class of a field (§9.1).
type FieldClass string

// Text is a human text in Russian and English.
type Text struct {
	Ru, En string
}

// Amount is a budget value; Set is false for null and for an empty allowlist.
type Amount struct {
	N   int64
	Set bool
}

// Scope is one scope of the catalogue (§4.3, §4.4).
type Scope struct {
	Name     string
	Phase    string
	Resource string
	Tiers    []Tier
	// DevMode lets the local tier have the scope in the owner's developer mode (§2.8).
	DevMode bool
	// Exclusive scopes have one holder a panel.
	Exclusive      bool
	Objects        []Selector
	DefaultObjects Selector
	BaseFields     FieldClass
	OptionalFields []FieldClass
	Danger         ScopeDanger
	Limits         []ScopeLimit
	// TierLimits narrow the scope for a tier: the anti-fraud hooks of community (§7.6).
	TierLimits map[Tier]TierLimit
	// Requires are the scopes this one does nothing without (§4.3): the notices of the bot are its
	// holder's alone. RequiresInPhase1 are those until phase 2 opens another way to use the scope.
	Requires, RequiresInPhase1 []string
	Title, Consent             Text
}

// TierLimit narrows a scope for one tier. Decisions are the only answers the host takes from
// the hook; NoOutputChannels holds the scope back from a grant with any output channel.
type TierLimit struct {
	Decisions        []string
	NoOutputChannels bool
}

// ScopeDanger is a scope's base level and what changes it. Tiers replace the base for one
// tier: accounts:link and the anti-fraud hooks are milder for some tiers, not harsher.
type ScopeDanger struct {
	Base    Danger
	Objects map[Selector]Danger
	Fields  map[FieldClass]Danger
	Tiers   map[Tier]Danger
	// Combos name the rules of Combos that concern the scope; the rules apply to any grant.
	Combos []string
}

// ScopeLimit is a scope's budget: its default and ceiling. Tiers, when set, are the only
// tiers the budget binds.
type ScopeLimit struct {
	Name         string
	Default, Max Amount
	Tiers        []Tier
}

// ConditionOn is what a combo condition looks at.
type ConditionOn int

// What a condition looks at.
const (
	ConditionPermission ConditionOn = iota + 1
	ConditionSecret
	ConditionSettingsField
	ConditionPublicChat // a chat with a public name granted for bot:chats (§8.9)
)

// Combo is a danger rule over a combination (§4.2). Every condition must hold.
type Combo struct {
	ID   string
	When []Condition
	// SelfWritable are the segment fields the addon writes itself, by the scope that lets it;
	// <ns> stands for the addon's namespace.
	SelfWritable map[string][]string
	Then         ComboEffect
}

// Condition is one condition of a combo; empty lists do not narrow it. WithHosts holds a
// secret to one with a host to be sent to: of its own or of a settings field.
type Condition struct {
	On                        ConditionOn
	Scope                     string
	ObjectsAny                []Selector
	FieldsAny                 []FieldClass
	PredicateUsesSelfWritable bool
	DeliveryAny               []string
	WithHosts                 bool
	ExtensionsAny             []string
}

// ComboEffect raises the grant's level or makes the matched permission count as another selector.
type ComboEffect struct {
	DangerAtLeast  Danger
	TreatObjectsAs Selector
}

// Budget is one budget of §4.6. Window is empty for a quota or a bound; Kind is empty for a
// counter and allowlist, range, cap or quota otherwise.
type Budget struct {
	Name          string
	Unit          string
	Window        string
	Kind          string
	Default       Amount
	DefaultByTier map[Tier]int64
	Max           Amount
}

// ErrorCode is an error code of the addon API (§6.6). Values is the closed list of what
// Value may be, when the list is fixed: the reasons of grant_suspended.
type ErrorCode struct {
	Code       string
	Status     int
	Value      string // what errors[0].value carries; it fills the hint's {Value}
	Values     []ErrorValue
	Text, Hint Text
}

// ErrorValue is one value of an error's closed list and what it means.
type ErrorValue struct {
	Name string
	Text Text
}
`
