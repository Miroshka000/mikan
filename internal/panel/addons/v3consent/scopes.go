package v3consent

import (
	"fmt"
	"slices"

	"mikan/internal/panel/addons/spec"
)

// scopeRows are the scopes of the window. A scope the admin denies tells what it would be along
// with the ones he gives.
func (o *offer) scopeRows(d *decision, lang spec.Lang) ([]ConsentScope, error) {
	lines, err := o.scopeLines(d, lang)
	if err != nil {
		return nil, err
	}
	rows := make([]ConsentScope, 0, len(o.scopes))
	for i := range o.scopes {
		s := &o.scopes[i]
		rows = append(rows, o.scopeRow(s, lines[s.asked.Scope], lang))
	}
	return rows, nil
}

// scopeLines are the lines of the contract by scope: of a denied one from the grant with all of
// the scopes, of any other from what the admin gives, whose level a denied scope does not lift.
func (o *offer) scopeLines(d *decision, lang spec.Lang) (map[string]spec.ConsentLine, error) {
	lines := map[string]spec.ConsentLine{}
	add := func(a spec.Assessment) error {
		of, err := spec.Consent(a, lang)
		for _, line := range of {
			lines[line.Scope] = line
		}
		return err
	}
	if len(d.grant.Permissions) < len(o.scopes) {
		all := d.grant
		all.Permissions = nil
		for _, s := range o.scopes {
			all.Permissions = append(all.Permissions, s.given)
		}
		a, err := spec.Assess(all, o.tier, o.checked.DevMode)
		if err != nil {
			return nil, fmt.Errorf("v3consent: with the scopes denied: %w", err)
		}
		if err := add(a); err != nil {
			return nil, err
		}
	}
	return lines, add(d.assessed)
}

// scopeRow is a scope with what the admin gives of it and what he may give.
func (o *offer) scopeRow(s *scopeOffer, line spec.ConsentLine, lang spec.Lang) ConsentScope {
	p := s.given
	row := ConsentScope{Scope: p.Scope, Title: spec.Scopes[p.Scope].Title.In(lang), Text: line.Text, Why: words(o.checked.Texts.Why[p.Scope], lang),
		Danger: line.Danger.String(), Optional: s.optional, Given: !s.denied, Objects: string(p.Objects), Selectors: s.selectors(lang)}
	if line.Objects != p.Objects {
		row.CountsAs = string(line.Objects)
	}
	if p.Objects == spec.SelectorSegment && !p.Segment.Empty() {
		row.Segment = &p.Segment
	}
	for _, f := range s.asked.Fields {
		row.Fields = append(row.Fields, ConsentField{Class: string(f), Title: titled(fieldTitles, f, lang), Given: slices.Contains(p.Fields, f)})
	}
	for _, l := range spec.Scopes[p.Scope].Limits {
		budget, title := spec.Budgets[l.Name], titled(budgetTitles, l.Name, lang)
		most, numbered := s.asked.Limits[l.Name]
		switch {
		case numbered:
			row.Limits = append(row.Limits, ConsentLimit{Name: l.Name, Title: title, Value: p.Limits[l.Name], Max: most, Unit: budget.Unit, Window: budget.Window})
		case budget.Kind == kindList:
			row.Lists = append(row.Lists, ConsentList{Name: l.Name, Title: title, Chosen: p.Lists[l.Name], Options: append([]ConsentOption{}, o.in.Tariffs...)})
		case budget.Kind == kindRange:
			row.Ranges = append(row.Ranges, ConsentRange{Name: l.Name, Title: title, Chosen: rangesRecord(p.Ranges)[l.Name], Currencies: slices.Clone(priceCurrencies)})
		}
	}
	switch {
	case s.lacks != "":
		row.Needs, row.Note = []string{s.lacks}, fmt.Sprintf(noteNoScope.In(lang), spec.Scopes[s.lacks].Title.In(lang))
	case !s.denied:
		row.Needs, row.Note = s.needs(lang)
	}
	return row
}

// needs are the choices the scope waits for, with a note when it does nothing at all until then:
// one with a price of two set works for that one.
func (s *scopeOffer) needs(lang spec.Lang) (needs []string, note string) {
	if s.unset() {
		return []string{string(spec.SelectorSegment)}, noteNoSegment.In(lang)
	}
	made := false
	for _, l := range spec.Scopes[s.given.Scope].Limits {
		list, isList := s.given.Lists[l.Name]
		prices, isRange := s.given.Ranges[l.Name]
		switch {
		case !isList && !isRange:
		case len(list)+len(prices) > 0:
			made = true
		default:
			needs = append(needs, l.Name)
		}
	}
	if len(needs) > 0 && !made {
		note = noteNoChoice.In(lang)
	}
	return needs, note
}

// selectors are those the admin may give the scope with, none when there is but one.
func (s *scopeOffer) selectors(lang spec.Lang) []ConsentSelector {
	var out []ConsentSelector
	for _, objects := range spec.Scopes[s.asked.Scope].Objects {
		var segment spec.Segment
		if objects == spec.SelectorSegment {
			segment.Tariffs = []int64{1} // any one
		}
		if s.covers(objects, segment) {
			out = append(out, ConsentSelector{Objects: string(objects), Title: selectorTitle(objects, lang)})
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}
