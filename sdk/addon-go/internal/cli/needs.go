package cli

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// catalog says since when the parts of a manifest are there, and what of the host they need.
type catalog struct {
	scopes       map[string]contract.Scope
	points       map[string]string
	events       map[string]string
	hostFeatures map[string]contract.HostFeature
}

func contractCatalog() catalog {
	return catalog{contract.Scopes, contract.Points, contract.Events, contract.HostFeatures}
}

// pointOfPath names the point of a path of contributes where the two have other names
// (points.yaml).
var pointOfPath = map[string]string{
	"events.publish":    "events",
	"events.subscribe":  "events",
	"hooks":             "hooks.before",
	"identity":          "accounts.identity",
	"notify.channels":   "notify.channel",
	"payment":           "payment.provider",
	"transform.formats": "subscription.format",
	"transform.policy":  "subscription.transform",
	"transform.servers": "subscription.transform",
	"ui.bundle":         "ui.pages",
}

// minorOf is the N of a version 3.N of the addon API.
func minorOf(version string) (int, error) {
	_, minor, _ := strings.Cut(version, ".")
	return strconv.Atoi(minor)
}

// needed is the highest version of the addon API something has asked for, and what has.
type needed struct {
	version, part string
	minor         int
}

// by has part, which is there since a version, ask for it.
func (n *needed) by(part, since string) error {
	minor, err := minorOf(since)
	if err != nil {
		return fmt.Errorf("%s: since %q: %w", part, since, err)
	}
	if minor > n.minor {
		*n = needed{version: since, part: part, minor: minor}
	}
	return nil
}

// oldestAPI is the lowest version of the addon API that has all m declares, and the part of m that
// needs it. A contribution marked optional asks for none: an older panel leaves it out (§3.4). A
// scope always counts, as a panel refuses one it does not know.
func (c catalog) oldestAPI(m *manifest.Manifest) (version, part string, err error) {
	n := needed{version: contract.AddonAPIVersions[0]}
	for _, ask := range []func(*manifest.Manifest, *needed) error{c.scopesNeed, c.pointsNeed, c.eventsNeed} {
		if err := ask(m, &n); err != nil {
			return "", "", err
		}
	}
	return n.version, n.part, nil
}

func (c catalog) scopesNeed(m *manifest.Manifest, n *needed) error {
	for _, p := range m.Permissions {
		scope, ok := c.scopes[p.Scope]
		if !ok {
			return fmt.Errorf("the addon API has no scope %q, as far as this mikan-addon knows it", p.Scope)
		}
		if err := n.by("scope "+p.Scope, scope.Since); err != nil {
			return err
		}
	}
	return nil
}

func (c catalog) pointsNeed(m *manifest.Manifest, n *needed) error {
	optional := optionalKeys(&m.Contributes)
	for _, path := range m.Contributes.Paths {
		if key, _, _ := strings.Cut(path, "."); optional[key] {
			continue
		}
		point, ok := pointOfPath[path]
		if !ok {
			point = path
		}
		since, ok := c.points[point]
		if !ok {
			return fmt.Errorf("the contract has no point for contributes.%s", path)
		}
		if err := n.by("contributes."+path, since); err != nil {
			return err
		}
	}
	return nil
}

func (c catalog) eventsNeed(m *manifest.Manifest, n *needed) error {
	events := m.Contributes.Events
	if events == nil || events.Optional {
		return nil
	}
	for _, event := range events.Subscribe {
		since, ok := c.events[event]
		if !ok {
			continue // an event of another addon, or a mask
		}
		if err := n.by("event "+event, since); err != nil {
			return err
		}
	}
	return nil
}

// optionalKeys are the keys of contributes the addon does without; of a list, when it does without
// each item.
func optionalKeys(c *manifest.Contributes) map[string]bool {
	return map[string]bool{
		"bot":       c.Bot != nil && c.Bot.Optional,
		"events":    c.Events != nil && c.Events.Optional,
		"hooks":     !slices.ContainsFunc(c.Hooks, func(h manifest.Hook) bool { return !h.Optional }),
		"identity":  c.Identity != nil && c.Identity.Optional,
		"jobs":      !slices.ContainsFunc(c.Jobs, func(j manifest.Job) bool { return !j.Optional }),
		"node":      c.Node != nil && c.Node.Optional,
		"notify":    c.Notify != nil && c.Notify.Optional,
		"routes":    !slices.ContainsFunc(c.Routes, func(r manifest.Route) bool { return !r.Optional }),
		"transform": c.Transform != nil && c.Transform.Optional,
		"ui":        c.UI != nil && c.UI.Optional,
	}
}

// hostNeeds are the capabilities of the host m does not run without, sorted.
func (c catalog) hostNeeds(m *manifest.Manifest) []string {
	parts := []string{"runtime." + m.Runtime.Type}
	optional := optionalKeys(&m.Contributes)
	for _, path := range m.Contributes.Paths {
		if key, _, _ := strings.Cut(path, "."); !optional[key] {
			parts = append(parts, "contributes."+path)
		}
	}
	var needs []string
	for _, name := range slices.Sorted(maps.Keys(c.hostFeatures)) {
		if slices.ContainsFunc(c.hostFeatures[name].NeededFor, func(part string) bool { return slices.Contains(parts, part) }) {
			needs = append(needs, name)
		}
	}
	return needs
}
