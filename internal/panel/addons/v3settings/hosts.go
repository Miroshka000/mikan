package v3settings

import (
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/hostname"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// A host the admin enters in a field with x-mikan-egress or x-mikan-links opens to the addon, or to
// the links of the bot's messages, once he approved it (§3.3). What a form opens by its values
// manifest.Settings.OpenedHosts says; here is whether the host may be opened and whether it is new.

// HostsError: the values open hosts to the installation the admin has not approved. Nothing is saved
// until he does, by their names (Proposal.ApprovedHosts).
type HostsError struct {
	// Hosts are those still to approve, each once by the field he entered it in.
	Hosts []manifest.OpenedHost
}

func (e *HostsError) Error() string {
	return fmt.Sprintf("v3settings: %d hosts wait for the admin's approval", len(e.Hosts))
}

// hasHosts: the form has a field whose host opens.
func hasHosts(form *manifest.Settings) bool {
	for _, f := range form.All() {
		if f.Egress || f.Links {
			return true
		}
	}
	return false
}

// closedHost is the code of the problem of a host that may not be opened, "" for one that may. The
// form took it for a DNS name already; the names of the panel and of its nodes are closed where the
// policy of egress is made, as they change after the save.
func closedHost(h manifest.OpenedHost) string {
	if !hostname.Public(h.Host) {
		return ProblemNotPublic
	}
	if _, err := spec.ReachableHost(h.Host); h.Egress && err != nil {
		return ProblemTelegram
	}
	return ""
}

// wayOut is one way a host in the settings opens: a port of egress, or with port 0 the links of the
// bot's messages.
type wayOut struct {
	host string
	port int
}

func waysOut(h manifest.OpenedHost) []wayOut {
	var ways []wayOut
	if h.Links {
		ways = append(ways, wayOut{host: h.Host})
	}
	if h.Egress {
		for _, port := range h.Ports {
			ways = append(ways, wayOut{host: h.Host, port: port})
		}
	}
	return ways
}

// newHosts are the hosts now opens by the form of any of builds that was did not open by the same
// form, each once by its field: what was opened the admin approved as he saved it, or with the
// version whose form came to open it (§4.8).
func newHosts(builds []build, was, now map[string]any) []manifest.OpenedHost {
	var opened []manifest.OpenedHost
	for _, b := range builds {
		form := b.manifest.Settings
		had := map[wayOut]bool{}
		for _, h := range form.OpenedHosts(was) {
			for _, way := range waysOut(h) {
				had[way] = true
			}
		}
		for _, h := range form.OpenedHosts(now) {
			isNew := slices.ContainsFunc(waysOut(h), func(way wayOut) bool { return !had[way] })
			if isNew && !slices.ContainsFunc(opened, func(o manifest.OpenedHost) bool { return o.Field == h.Field && o.Host == h.Host }) {
				opened = append(opened, h)
			}
		}
	}
	return opened
}

// unapproved are those of opened whose name is not among approved.
func unapproved(opened []manifest.OpenedHost, approved []string) []manifest.OpenedHost {
	return slices.DeleteFunc(slices.Clone(opened), func(h manifest.OpenedHost) bool { return slices.Contains(approved, h.Host) })
}

// hostNames are the names of opened in order, each once.
func hostNames(opened []manifest.OpenedHost) []string {
	names := make([]string, len(opened))
	for i, h := range opened {
		names[i] = h.Host
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// hostDanger is the level the admin confirms for a host that opens to those of builds opens says: of
// the whole grant of each, as the host is a way out for all it reads (K4, §4.8).
func hostDanger(builds []build, opens func(b build) bool) (spec.Danger, error) {
	var highest spec.Danger
	for _, b := range builds {
		if !opens(b) {
			continue
		}
		held, err := v3auth.HeldDanger(b.install, b.manifest)
		if err != nil {
			return 0, err
		}
		highest = max(highest, held)
	}
	return highest, nil
}
