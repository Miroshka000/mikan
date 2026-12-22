package v3consent

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/panel/addons/spec"
)

// changes are how a version differs from the build in force (§4.8).
type changes struct {
	// GrantDiff goes from what the installation has to what the admin gives now, so it tells as a
	// widening whatever the build in force could not do: a scope he denied that the addon no longer
	// works without, or a selector that does not cover his own. The manifests alone do not show it.
	spec.GrantDiff
	// Withheld is what the version asks beyond the one before while the admin gives no more: his
	// lower number holds, or a new scope he denies.
	Withheld []spec.DiffEntry
}

// changes compares the grant the admin gives, nothing for a new installation. When the panel no
// longer takes the manifest of the build in force, all but the permissions counts as new.
func (o *offer) changes(given spec.Grant) changes {
	if o.was == nil {
		return changes{}
	}
	c := changes{GrantDiff: spec.Diff(o.was.held, given, o.tier)}
	if o.was.manifest == nil {
		return c
	}
	asks := spec.Diff(o.was.asked, o.checked.Grant, o.tier)
	for _, e := range slices.Concat(asks.Added, asks.Widened) {
		if !c.tells(e) {
			c.Withheld = append(c.Withheld, e)
		}
	}
	return c
}

// tells says whether the installation gains by the change e of what is asked. An entry without an
// old value names a member of a set, which counts by itself; any other a value, which the
// installation may gain less of.
func (c *changes) tells(e spec.DiffEntry) bool {
	return slices.ContainsFunc(slices.Concat(c.Added, c.Widened), func(told spec.DiffEntry) bool {
		return told.Axis == e.Axis && told.Scope == e.Scope && told.Item == e.Item && (e.Old != "" || told.New == e.New)
	})
}

// widens says whether the update takes the window (§4.8): it asks more than the version before,
// whatever the admin gives of that.
func (c *changes) widens() bool {
	return c.Widens() || len(c.Withheld) > 0
}

// diff is the changes in the words of the window.
func (o *offer) diff(c changes, lang spec.Lang) (ConsentDiff, error) {
	out := ConsentDiff{Widens: c.widens(), BaseUnknown: o.was != nil && o.was.manifest == nil}
	for _, list := range []struct {
		from []spec.DiffEntry
		to   *[]ConsentChange
	}{{c.Added, &out.Added}, {c.Widened, &out.Widened}, {c.Removed, &out.Removed}, {c.Narrowed, &out.Narrowed}, {c.Withheld, &out.Withheld}} {
		*list.to = make([]ConsentChange, 0, len(list.from))
		for _, e := range list.from {
			text, err := o.changeText(e, lang)
			if err != nil {
				return ConsentDiff{}, err
			}
			*list.to = append(*list.to, ConsentChange{Axis: string(e.Axis), Scope: e.Scope, Item: e.Item, Text: text})
		}
	}
	return out, nil
}

// changeText tells one change: what it is of and, where values are compared, the old and the new
// one. Whether it adds or takes away says the list it stands in.
func (o *offer) changeText(e spec.DiffEntry, lang spec.Lang) (string, error) {
	if e.Scope != "" {
		return o.scopeChange(e, lang)
	}
	switch e.Axis {
	case spec.DiffSettings:
		return titled(settingsTexts, e.Item, lang), nil
	case spec.DiffSettingsHosts:
		return o.settingChange(e, lang), nil
	case spec.DiffContribution:
		return contributionTitle(e.Item, lang), nil
	case spec.DiffRuntime:
		return arrow(titled(runtimeTexts, e.Item, lang), e.Old, e.New), nil
	case spec.DiffContacts:
		return arrow(contactsText.In(lang), e.Old, e.New), nil
	case spec.DiffPublisher:
		return arrow(publisherText.In(lang), e.Old, e.New), nil
	case spec.DiffPaymentCapabilities:
		return titled(capabilityTexts, e.Item, lang), nil
	case spec.DiffSecretHosts:
		return secretHostChange(e, lang), nil
	case spec.DiffSecretDelivery:
		return fmt.Sprintf(deliveryText(e.New).In(lang), e.Item), nil
	}
	if text, ok := itemTexts[e.Axis]; ok {
		return fmt.Sprintf(text.In(lang), e.Item), nil
	}
	return "", fmt.Errorf("v3consent: no words for a change of %q", e.Axis)
}

// arrow writes a change of a value, the new one alone when the old one is not known.
func arrow(what, old, now string) string {
	if old == "" {
		return what + ": " + now
	}
	return what + ": " + old + " → " + now
}

// scopeChange tells a change of one scope after its title.
func (o *offer) scopeChange(e spec.DiffEntry, lang spec.Lang) (string, error) {
	title := scopeTitle(e.Scope, lang)
	member := e.Old + e.New // the one that came or went
	switch e.Axis {
	case spec.DiffScope:
		return title, nil
	case spec.DiffObjects:
		return arrow(title, selectorTitle(spec.Selector(e.Old), lang), selectorTitle(spec.Selector(e.New), lang)), nil
	case spec.DiffSegment:
		return title + ": " + segmentText.In(lang), nil
	case spec.DiffFields:
		return title + ": " + titled(fieldTitles, spec.FieldClass(member), lang), nil
	case spec.DiffRefs:
		return title + ": " + member, nil
	case spec.DiffList:
		return title + ". " + o.tariffText(member, lang), nil
	case spec.DiffLimit:
		return limitChange(title+". "+titled(budgetTitles, e.Item, lang), e, lang)
	case spec.DiffRange:
		budget := title + ". " + titled(budgetTitles, e.Item, lang)
		if e.New == "" {
			return budget + ": " + e.Old, nil
		}
		return arrow(budget, e.Old, e.New), nil
	}
	return "", fmt.Errorf("v3consent: no words for a change of %q in %s", e.Axis, e.Scope)
}

// limitChange tells a change of a budget's number in its unit, as the text of the scope does.
func limitChange(budget string, e spec.DiffEntry, lang spec.Lang) (string, error) {
	was, err := strconv.ParseInt(e.Old, 10, 64)
	if err != nil {
		return "", fmt.Errorf("v3consent: the old %s of %s: %w", e.Item, e.Scope, err)
	}
	now, err := strconv.ParseInt(e.New, 10, 64)
	if err != nil {
		return "", fmt.Errorf("v3consent: the new %s of %s: %w", e.Item, e.Scope, err)
	}
	return arrow(budget, spec.LimitText(e.Item, was, lang), spec.LimitText(e.Item, now, lang)), nil
}

// tariffText names a tariff by its id, one the panel no longer offers by the id alone.
func (o *offer) tariffText(id string, lang spec.Lang) string {
	for _, t := range o.in.Tariffs {
		if strconv.FormatInt(t.ID, 10) == id {
			return fmt.Sprintf(tariffNamed.In(lang), t.Name)
		}
	}
	return fmt.Sprintf(tariffGone.In(lang), id)
}

// settingChange tells what a field of the form opens a host the admin enters to: <field>:<port> or
// <field>:links (spec.DiffSettingsHosts).
func (o *offer) settingChange(e spec.DiffEntry, lang spec.Lang) string {
	field, opens, _ := strings.Cut(e.Item, ":")
	if opens == "links" {
		return fmt.Sprintf(settingLinks.In(lang), o.settingTitle(field, lang))
	}
	return fmt.Sprintf(settingPort.In(lang), o.settingTitle(field, lang), opens)
}

func secretHostChange(e spec.DiffEntry, lang spec.Lang) string {
	host := e.Old + e.New
	if field, ok := strings.CutPrefix(host, "setting:"); ok {
		return fmt.Sprintf(secretSettingHost.In(lang), e.Item, field)
	}
	return fmt.Sprintf(secretHost.In(lang), e.Item, host)
}
