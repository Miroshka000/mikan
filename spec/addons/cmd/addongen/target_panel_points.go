package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	addonspec "mikan/spec/addons"
)

// pointDangerFromScopes is points.yaml's danger "scopes": the point has no level of its own,
// it is the max of its scopes' levels. The generated tables write it as the zero Danger.
const pointDangerFromScopes = "scopes"

// writePoints writes the extension points, the path of each contribution and the reasons a
// contribution or scope is inactive.
func (w *panelWriter) writePoints(f addonspec.PointsFile) error {
	w.b.WriteString("\n// Points are the extension points of §8 by name (points.yaml).\nvar Points = map[string]Point{\n")
	for _, name := range slices.Sorted(maps.Keys(f.Points.Items)) {
		if err := w.writePoint(name, f.Points.Items[name]); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	w.b.WriteString("}\n")
	if err := w.writeContributions(f.Points); err != nil {
		return err
	}
	return w.writeInactiveReasons(f.InactiveReasons)
}

func (w *panelWriter) writePoint(name string, p addonspec.Point) error {
	title, err := panelText(p.Title)
	if err != nil {
		return fmt.Errorf("title: %w", err)
	}
	tiers, err := w.refs("Tier", p.Tiers)
	if err != nil {
		return err
	}
	danger, err := w.pointDanger(p.Danger)
	if err != nil {
		return err
	}
	parts, err := w.pointParts(p.Parts)
	if err != nil {
		return err
	}
	fmt.Fprintf(&w.b, "\t%q: {Name: %q, Since: %q, Phase: %d, Phases: %s, Section: %q, Contributes: %q, Internal: %t,\n",
		name, name, p.Since, p.Phase.Single, panelIntMap(p.Phase.Parts), p.Section, contributesPath(p.Contributes), p.Internal)
	fmt.Fprintf(&w.b, "\t\tTiers: %s, DevMode: %t, Exclusive: %t,\n\t\tDanger: %s,\n", tiers, p.DevMode, p.Exclusive, danger)
	fmt.Fprintf(&w.b, "\t\tScopes: %s, OptionalScopes: %s, Requires: %s, RequiresPoint: %q, Budgets: %s,\n",
		panelStrings(p.Scopes), panelStrings(p.OptionalScopes), panelStrings(p.Requires), p.RequiresPoint, panelStrings(p.Budgets))
	fmt.Fprintf(&w.b, "\t\tParts: %s,\n\t\tTitle: %s},\n", parts, title)
	return nil
}

// contributesPath is a contributes path, "" for null.
func contributesPath(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// panelIntMap writes a map of name -> int sorted by name, nil when empty.
func panelIntMap(m map[string]int) string {
	if len(m) == 0 {
		return "nil"
	}
	items := make([]string, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		items = append(items, fmt.Sprintf("%q: %d", k, m[k]))
	}
	return "map[string]int{" + strings.Join(items, ", ") + "}"
}

// pointDanger writes a point's level; "scopes" is the zero Danger, in by_tier too.
func (w *panelWriter) pointDanger(d addonspec.PointDanger) (string, error) {
	base, err := w.pointLevel(d.Base)
	if err != nil {
		return "", err
	}
	fields := []string{}
	if base != "" {
		fields = append(fields, "Base: "+base)
	}
	if len(d.ByTier) == 0 {
		return "PointDanger{" + strings.Join(fields, ", ") + "}", nil
	}
	items := make([]string, 0, len(d.ByTier))
	for _, tier := range slices.Sorted(maps.Keys(d.ByTier)) {
		key, err := w.ref("Tier", tier)
		if err != nil {
			return "", err
		}
		level, err := w.pointLevel(d.ByTier[tier])
		if err != nil {
			return "", err
		}
		if level == "" {
			level = "0"
		}
		items = append(items, key+": "+level)
	}
	fields = append(fields, "ByTier: map[Tier]Danger{"+strings.Join(items, ", ")+"}")
	return "PointDanger{" + strings.Join(fields, ", ") + "}", nil
}

// pointLevel is a level's constant; "scopes" is the zero Danger, "" here, as a by-tier value 0.
func (w *panelWriter) pointLevel(level string) (string, error) {
	if level == pointDangerFromScopes {
		return "", nil
	}
	return w.ref("Danger", level)
}

// pointParts writes a point's parts as they are in the file: unset fields come from the point.
func (w *panelWriter) pointParts(parts addonspec.Ordered[addonspec.PointPart]) (string, error) {
	if len(parts.Keys) == 0 {
		return "nil", nil
	}
	items := make([]string, 0, len(parts.Keys))
	for _, name := range slices.Sorted(slices.Values(parts.Keys)) {
		item, err := w.pointPart(name, parts.Items[name])
		if err != nil {
			return "", fmt.Errorf("part %s: %w", name, err)
		}
		items = append(items, item)
	}
	return "map[string]PointPart{\n\t\t\t" + strings.Join(items, ",\n\t\t\t") + "}", nil
}

func (w *panelWriter) pointPart(name string, p addonspec.PointPart) (string, error) {
	tiers, err := w.refs("Tier", p.Tiers)
	if err != nil {
		return "", err
	}
	danger := "nil"
	if p.Danger != nil {
		d, err := w.pointDanger(*p.Danger)
		if err != nil {
			return "", err
		}
		danger = "&" + d
	}
	return fmt.Sprintf("%q: {Contributes: %q, Scopes: %s, Tiers: %s, DevMode: %t, Danger: %s, RequiresPoint: %q, Budgets: %s, HooksAllowed: %s, May: %s, RequiresNoOutputChannels: %t}",
		name, contributesPath(p.Contributes), panelStrings(p.Scopes), tiers, p.DevMode, danger, p.RequiresPoint,
		panelStrings(p.Budgets), panelStrings(p.HooksAllowed), panelStrings(p.May), p.RequiresNoOutputChannels), nil
}

// writeContributions writes the point and part of each contributes path; a path claimed twice
// is a contract bug the contract's test also catches.
func (w *panelWriter) writeContributions(f addonspec.Ordered[addonspec.Point]) error {
	paths := map[string]string{}
	claim := func(path *string, item string) error {
		if path == nil {
			return nil
		}
		if _, dup := paths[*path]; dup {
			return fmt.Errorf("contributes %s is claimed twice", *path)
		}
		paths[*path] = item
		return nil
	}
	for _, name := range f.Keys {
		p := f.Items[name]
		if err := claim(p.Contributes, fmt.Sprintf("{Point: %q}", name)); err != nil {
			return err
		}
		for _, part := range p.Parts.Keys {
			if err := claim(p.Parts.Items[part].Contributes, fmt.Sprintf("{Point: %q, Part: %q}", name, part)); err != nil {
				return err
			}
		}
	}
	w.b.WriteString("\n// Contributions give the point, and the part, of each path of contributes in the manifest (§3.4).\nvar Contributions = map[string]Contribution{\n")
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		fmt.Fprintf(&w.b, "\t%q: %s,\n", path, paths[path])
	}
	w.b.WriteString("}\n")
	return nil
}

// writeInactiveReasons writes the reasons of inactive{point | scope, reason} (§3.4, §12.2).
func (w *panelWriter) writeInactiveReasons(reasons addonspec.Ordered[addonspec.Text]) error {
	w.b.WriteString("\n// Reasons of the grant's inactive list (§3.4, §12.2).\nconst (\n")
	for _, r := range reasons.Keys {
		fmt.Fprintf(&w.b, "\tInactive%s = %q\n", panelIdent(r), r)
	}
	w.b.WriteString(")\n\n// InactiveReasons say what each reason of the inactive list means, for the consent window.\nvar InactiveReasons = map[string]Text{\n")
	for _, r := range reasons.Keys {
		text, err := panelText(reasons.Items[r])
		if err != nil {
			return fmt.Errorf("inactive_reasons.%s: %w", r, err)
		}
		fmt.Fprintf(&w.b, "\t%q: %s,\n", r, text)
	}
	w.b.WriteString("}\n")
	return nil
}
