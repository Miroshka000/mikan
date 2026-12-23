package egresspolicy

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
	"mikan/internal/hostname"
	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// list is what a slot of a grant with the settings saved opens to an installation. It is made once for
// the four it hangs on: to match the patterns of a form takes tens of milliseconds at worst.
type list struct {
	manifest, tier, values string
	left                   sql.NullInt32 // of the budget, by the admin

	limit int64 // of a day, in bytes
	// asked are the rules of the manifest, entered those of the settings.
	asked, entered []egress.Rule
	faults         faults
}

// listOf is the list of the slot of row, by its manifest m, nil for one this panel does not read.
func listOf(row db.ListAddonEgressGrantsRow, m *manifest.Manifest) list {
	l := list{manifest: row.ManifestSha256, tier: row.Tier, values: row.SavedValues, left: row.EgressMibPerDay, faults: faults{}}
	about := "the list of " + row.Iid
	if m == nil {
		l.faults[about] = "this panel does not read the manifest: nothing is open"
		return l
	}
	checked, refused := v3auth.CheckInstalled(m, spec.Tier(row.Tier))
	if refused != nil {
		l.faults[about] = "this panel does not take the manifest any more, nothing is open: " + refused.Error()
		return l
	}
	l.limit = egresslog.Limit(checked.Grant, spec.Tier(row.Tier), row.EgressMibPerDay)
	for _, r := range checked.Grant.Egress {
		l.asked = append(l.asked, egress.Rule{Host: r.Host, Ports: r.Ports})
	}
	for _, host := range checked.Grant.Payment.API {
		l.asked = append(l.asked, egress.Rule{Host: host})
	}
	values, err := v3store.FormValues([]byte(row.SavedValues))
	if err != nil {
		l.faults[about] = fmt.Sprintf("the settings do not read, their hosts are closed: %v", err)
		return l
	}
	for _, h := range m.Settings.OpenedHosts(m.Settings.Fitting(values)) {
		if !h.Egress {
			continue
		}
		if err := mayOpen(h.Host); err != nil {
			l.faults[hostOf(row.Iid, h.Host)] = err.Error()
			continue
		}
		l.entered = append(l.entered, egress.Rule{Host: h.Host, Ports: h.Ports})
	}
	return l
}

// hostOf is what a fault of a host of the settings is about.
func hostOf(iid, host string) string { return "the host " + host + " in the settings of " + iid }

// mayOpen holds a host of the settings to the rules of a save (v3settings).
func mayOpen(host string) error {
	if !hostname.Public(host) {
		return errors.New("it is a name of a private or special-use zone")
	}
	_, err := spec.ReachableHost(host)
	return err
}

// rules are those of the list with what closed leaves of the hosts of the settings.
func (l list) rules(iid string, closed egress.Closed, f faults) []egress.Rule {
	rules := slices.Clone(l.asked)
	for _, r := range l.entered {
		if slices.Contains(closed.Panel, r.Host) || slices.Contains(closed.Nodes, r.Host) {
			f[hostOf(iid, r.Host)] = "it is a name of the panel or of a node, which no addon goes to"
			continue
		}
		rules = append(rules, r)
	}
	return rules
}
