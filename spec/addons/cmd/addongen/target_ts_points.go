package main

import (
	"fmt"
	"maps"
	"slices"

	addonspec "mikan/spec/addons"
)

// suspendCode is the error whose values are the reasons a grant is suspended (§4.9).
const suspendCode = "grant_suspended"

// writeTSReasons writes the reasons of a suspended grant and of the inactive list with what
// each means, for the admin's card and the consent window.
func writeTSReasons(w *tsWriter, c *addonspec.Contract) error {
	e, ok := c.Errors.Errors.Get(suspendCode)
	if !ok || len(e.Values.Keys) == 0 {
		return fmt.Errorf("errors.yaml: %s has no values", suspendCode)
	}
	w.vocabulary("ADDON_SUSPEND_REASONS", "AddonSuspendReason", "Why a grant is suspended: errors[0].value of grant_suspended (§4.9).", e.Values.Keys)
	texts, err := tsTexts(c.Points.InactiveReasons)
	if err != nil {
		return fmt.Errorf("points.yaml inactive_reasons: %w", err)
	}
	w.line("")
	w.line("/** What each reason of the inactive list means (§3.4). */")
	w.line("export const ADDON_INACTIVE_REASON_TEXTS: Readonly<Record<AddonInactiveReason, AddonText>> = %s;", texts)
	return nil
}

// writeTSPoints writes the extension points and the point of each contributes path.
func writeTSPoints(w *tsWriter, c *addonspec.Contract) error {
	w.line("")
	w.line("/** Extension points in the order of points.yaml (§8.0). */")
	w.line("export const ADDON_POINTS = {")
	for _, name := range c.Points.Points.Keys {
		if err := writeTSPoint(w, name, c.Points.Points.Items[name]); err != nil {
			return fmt.Errorf("point %s: %w", name, err)
		}
	}
	w.line("} as const satisfies Readonly<Record<string, AddonPoint>>;")
	w.line("")
	w.line("/** The point, and its part, of each path of contributes in the manifest (§3.4). */")
	w.line("export const ADDON_CONTRIBUTIONS = {")
	paths := tsContributions(c.Points.Points)
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		w.line("  %s: %s,", tsKey(path), paths[path])
	}
	w.line("} as const satisfies Readonly<Record<string, AddonContribution>>;")
	return nil
}

func writeTSPoint(w *tsWriter, name string, p addonspec.Point) error {
	title, err := tsText(p.Title)
	if err != nil {
		return fmt.Errorf("title: %w", err)
	}
	phase := fmt.Sprint(p.Phase.Single)
	if p.Phase.Parts != nil {
		parts := make([]string, 0, len(p.Phase.Parts))
		for _, k := range slices.Sorted(maps.Keys(p.Phase.Parts)) {
			parts = append(parts, fmt.Sprintf("%s: %d", tsKey(k), p.Phase.Parts[k]))
		}
		phase = tsObject(parts)
	}
	danger := "null"
	if p.Danger.Base != pointDangerFromScopes {
		danger = tsString(p.Danger.Base)
	}
	w.line("  %s: {", tsKey(name))
	w.line("    title: %s,", title)
	w.line("    phase: %s,", phase)
	w.line("    tiers: %s,", tsStrings(p.Tiers))
	w.line("    danger: %s,", danger)
	w.line("    devMode: %t,", p.DevMode)
	w.line("    internal: %t,", p.Internal)
	w.line("  },")
	return nil
}

// tsContributions are the contributes paths of points.yaml, each with its point and part.
func tsContributions(points addonspec.Ordered[addonspec.Point]) map[string]string {
	out := map[string]string{}
	for _, name := range points.Keys {
		p := points.Items[name]
		if p.Contributes != nil {
			out[*p.Contributes] = fmt.Sprintf("{ point: %s, part: null }", tsString(name))
		}
		for _, part := range p.Parts.Keys {
			if path := p.Parts.Items[part].Contributes; path != nil {
				out[*path] = fmt.Sprintf("{ point: %s, part: %s }", tsString(name), tsString(part))
			}
		}
	}
	return out
}

// tsTexts writes texts by name in the file's order.
func tsTexts(texts addonspec.Ordered[addonspec.Text]) (string, error) {
	parts := make([]string, 0, len(texts.Keys))
	for _, name := range texts.Keys {
		text, err := tsText(texts.Items[name])
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		parts = append(parts, tsKey(name)+": "+text)
	}
	return tsObject(parts), nil
}
