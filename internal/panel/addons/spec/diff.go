package spec

import (
	"cmp"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
)

// DiffAxis is what of a grant a version changes (§4.8).
type DiffAxis string

// The axes of §4.8.
const (
	DiffScope           DiffAxis = "scope"
	DiffObjects         DiffAxis = "objects"
	DiffSegment         DiffAxis = "segment"
	DiffFields          DiffAxis = "fields"
	DiffRefs            DiffAxis = "refs"
	DiffLimit           DiffAxis = "limit"
	DiffList            DiffAxis = "list"
	DiffRange           DiffAxis = "range"
	DiffContacts        DiffAxis = "contacts"
	DiffEgress          DiffAxis = "egress"
	DiffSettings        DiffAxis = "settings"
	DiffSettingsHosts   DiffAxis = "settings.hosts"
	DiffLinks           DiffAxis = "links"
	DiffSecret          DiffAxis = "secret"
	DiffSecretHosts     DiffAxis = "secret.hosts"
	DiffSecretInject    DiffAxis = "secret.inject"
	DiffSecretDelivery  DiffAxis = "secret.delivery"
	DiffContribution    DiffAxis = "contribution"
	DiffRuntime         DiffAxis = "runtime"
	DiffPublisher       DiffAxis = "publisher"
	DiffPaymentAPI      DiffAxis = "payment.api_hosts"
	DiffPaymentCheckout DiffAxis = "payment.checkout_hosts"
	// DiffPaymentCapabilities are what a payment adapter is given (§8.14), the buyer's data among
	// them; §4.8 names only its hosts.
	DiffPaymentCapabilities DiffAxis = "payment.capabilities"
)

// settingHostPrefix marks a secret's host that is a settings field's, as "setting:crm_host":
// a host name has no colon.
const settingHostPrefix = "setting:"

// DiffEntry is one change. Scope is the permission's on the axes of a permission; Item what of
// the axis changed: a budget, a host, a secret, a path, a part of the runtime. Old and New are
// the values compared, or the member that went or came: a field class, a ref, a tariff id, a
// secret's host.
type DiffEntry struct {
	Axis        DiffAxis
	Scope, Item string
	Old, New    string
}

// GrantDiff is how a version's grant differs from the one before (§4.8): what it adds and
// widens waits for consent before the version runs; what it removes and narrows applies by
// itself.
type GrantDiff struct {
	Added, Widened, Removed, Narrowed []DiffEntry
}

// Widens says whether the version needs consent for its rights.
func (d GrantDiff) Widens() bool {
	return len(d.Added) > 0 || len(d.Widened) > 0
}

// String names the change for an error: its axis, scope and item, and the values compared.
func (e DiffEntry) String() string {
	var b strings.Builder
	b.WriteString(string(e.Axis))
	for _, part := range []string{e.Scope, e.Item} {
		if part != "" {
			b.WriteString(" " + part)
		}
	}
	if e.Old != "" || e.New != "" {
		b.WriteString(" " + e.Old + " -> " + e.New)
	}
	return b.String()
}

// Diff compares the grant a version asks with the one the version before asked, on every axis
// of §4.8: scope, selector, field, limit, contacts window, host, a settings field that adds a
// host and where the host opens, link host, secret with its inject, hosts and delivery,
// contribution, runtime, publisher, and a payment adapter's api_hosts and checkout_hosts. A
// contribution compares by its path; what within a path opens data or a way out is an axis of its
// own where the grant carries it: the hosts of bot.links, and a payment adapter's hosts and
// capabilities, which give it the buyer's Telegram ID or e-mail. Limits compare with the tier's
// defaults (WithDefaults). An inactive contribution or scope is none: opening its phase adds it
// (§3.4).
//
// Both grants are as the manifests ask them: the admin's choices (a denied optional scope, a
// lower number, a narrower selector, the segment, lists, ranges and the contacts window) carry
// over to the next version apart from the diff, or an update would lift them.
func Diff(old, next Grant, tier Tier) GrantDiff {
	var d GrantDiff
	d.permissions(old.Permissions, next.Permissions, tier)
	d.grantAxes(old, next)
	return d
}

// grantAxes compares what a grant has besides its permissions.
func (d *GrantDiff) grantAxes(old, next Grant) {
	d.ordered(DiffContacts, "", "", int64(old.ContactsWindowDays), int64(next.ContactsWindowDays))
	d.set(DiffEgress, egressItems(old.Egress), egressItems(next.Egress))
	d.set(DiffSettings, hostExtensions(old.SettingsExtensions), hostExtensions(next.SettingsExtensions))
	d.set(DiffSettingsHosts, settingsItems(old), settingsItems(next))
	d.set(DiffLinks, old.LinkHosts, next.LinkHosts)
	d.secrets(old.Secrets, next.Secrets)
	d.set(DiffContribution, old.Contributes, next.Contributes)
	d.runtime(old.Runtime, next.Runtime)
	d.changed(DiffPublisher, "", old.PublisherFP, next.PublisherFP)
	d.set(DiffPaymentAPI, old.Payment.API, next.Payment.API)
	d.set(DiffPaymentCheckout, old.Payment.Checkout, next.Payment.Checkout)
	d.set(DiffPaymentCapabilities, old.Payment.Capabilities, next.Payment.Capabilities)
}

// set compares the items of a set: a new one is added, a gone one removed.
func (d *GrantDiff) set(axis DiffAxis, old, next []string) {
	for _, v := range next {
		if !slices.Contains(old, v) {
			d.Added = append(d.Added, DiffEntry{Axis: axis, Item: v})
		}
	}
	for _, v := range old {
		if !slices.Contains(next, v) {
			d.Removed = append(d.Removed, DiffEntry{Axis: axis, Item: v})
		}
	}
}

// members compares the values of a part of a kept item: a new one widens it, a gone one
// narrows it.
func (d *GrantDiff) members(axis DiffAxis, scope, item string, old, next []string) {
	for _, v := range next {
		if !slices.Contains(old, v) {
			d.Widened = append(d.Widened, DiffEntry{Axis: axis, Scope: scope, Item: item, New: v})
		}
	}
	for _, v := range old {
		if !slices.Contains(next, v) {
			d.Narrowed = append(d.Narrowed, DiffEntry{Axis: axis, Scope: scope, Item: item, Old: v})
		}
	}
}

// ordered compares two numbers: a larger one widens.
func (d *GrantDiff) ordered(axis DiffAxis, scope, item string, old, next int64) {
	rank(d, DiffEntry{Axis: axis, Scope: scope, Item: item, Old: strconv.FormatInt(old, 10), New: strconv.FormatInt(next, 10)}, old, next)
}

// rank puts e among the widened when next is above old and among the narrowed when below.
func rank[T cmp.Ordered](d *GrantDiff, e DiffEntry, old, next T) {
	switch cmp.Compare(next, old) {
	case 1:
		d.Widened = append(d.Widened, e)
	case -1:
		d.Narrowed = append(d.Narrowed, e)
	}
}

// changed compares what has no order: any change widens.
func (d *GrantDiff) changed(axis DiffAxis, item, old, next string) {
	if old != next {
		d.Widened = append(d.Widened, DiffEntry{Axis: axis, Item: item, Old: old, New: next})
	}
}

// permissions compares the scopes: a new one is added, a gone one removed, and a kept one
// compared by its permission with the tier's defaults.
func (d *GrantDiff) permissions(old, next []Permission, tier Tier) {
	for _, p := range next {
		i := slices.IndexFunc(old, func(o Permission) bool { return o.Scope == p.Scope })
		if i < 0 {
			d.Added = append(d.Added, DiffEntry{Axis: DiffScope, Scope: p.Scope})
			continue
		}
		d.permission(WithDefaults(old[i], tier), WithDefaults(p, tier))
	}
	for _, p := range old {
		if !slices.ContainsFunc(next, func(n Permission) bool { return n.Scope == p.Scope }) {
			d.Removed = append(d.Removed, DiffEntry{Axis: DiffScope, Scope: p.Scope})
		}
	}
}

// permission compares one scope's permission of two versions.
func (d *GrantDiff) permission(old, next Permission) {
	d.objects(old, next)
	d.members(DiffFields, next.Scope, "", fieldNames(old.Fields), fieldNames(next.Fields))
	d.members(DiffRefs, next.Scope, "", old.Refs, next.Refs)
	for _, name := range unionKeys(old.Limits, next.Limits) {
		d.ordered(DiffLimit, next.Scope, name, old.Limits[name], next.Limits[name])
	}
	for _, name := range unionKeys(old.Lists, next.Lists) {
		d.members(DiffList, next.Scope, name, numberStrings(old.Lists[name]), numberStrings(next.Lists[name]))
	}
	for _, name := range unionKeys(old.Ranges, next.Ranges) {
		d.ranges(next.Scope, name, old.Ranges[name], next.Ranges[name])
	}
}

// objects compares the selectors as they count, the scope's default for none, and a segment
// by its predicate; a selector of another kind is a widening as much as a wider one.
func (d *GrantDiff) objects(old, next Permission) {
	scope := Scopes[next.Scope]
	o, n := objectsOf(scope, old), objectsOf(scope, next)
	e := DiffEntry{Axis: DiffObjects, Scope: next.Scope, Old: string(o), New: string(n)}
	switch {
	case o != n && slices.Contains(coveredBy[n], o):
		d.Narrowed = append(d.Narrowed, e)
	case o != n:
		d.Widened = append(d.Widened, e)
	case n == SelectorSegment:
		d.segment(next.Scope, old.Segment, next.Segment)
	}
}

// segment compares the predicates of a kept segment: one that reaches beyond the old one
// widens, even if it also leaves some of it out.
func (d *GrantDiff) segment(scope string, old, next Segment) {
	e := DiffEntry{Axis: DiffSegment, Scope: scope}
	switch {
	case !next.within(old):
		d.Widened = append(d.Widened, e)
	case !old.within(next):
		d.Narrowed = append(d.Narrowed, e)
	}
}

// ranges compares a range budget by currency: a new currency or a range reaching out of the
// old one widens.
func (d *GrantDiff) ranges(scope, name string, old, next []PriceRange) {
	for _, r := range next {
		e := DiffEntry{Axis: DiffRange, Scope: scope, Item: name, New: rangeText(r)}
		i := slices.IndexFunc(old, func(o PriceRange) bool { return o.Currency == r.Currency })
		switch {
		case i < 0:
			d.Widened = append(d.Widened, e)
		case r.Min < old[i].Min || r.Max > old[i].Max:
			e.Old = rangeText(old[i])
			d.Widened = append(d.Widened, e)
		case r != old[i]:
			e.Old = rangeText(old[i])
			d.Narrowed = append(d.Narrowed, e)
		}
	}
	for _, r := range old {
		if !slices.ContainsFunc(next, func(n PriceRange) bool { return n.Currency == r.Currency }) {
			d.Narrowed = append(d.Narrowed, DiffEntry{Axis: DiffRange, Scope: scope, Item: name, Old: rangeText(r)})
		}
	}
}

// secrets compares the secrets by name: their hosts, inject and delivery (§9.3). Only a
// delivery back to ref narrows: any other lets the addon see the secret or sign with it (K3),
// and one the panel does not know yet counts as such.
func (d *GrantDiff) secrets(old, next []Secret) {
	d.set(DiffSecret, secretNames(old), secretNames(next))
	for _, s := range next {
		i := slices.IndexFunc(old, func(o Secret) bool { return o.Name == s.Name })
		if i < 0 {
			continue
		}
		o := old[i]
		d.members(DiffSecretHosts, "", s.Name, secretHosts(o), secretHosts(s))
		d.changed(DiffSecretInject, s.Name, o.Inject, s.Inject)
		e := DiffEntry{Axis: DiffSecretDelivery, Item: s.Name, Old: o.delivery(), New: s.delivery()}
		switch {
		case e.Old == e.New:
		case e.New == DeliveryRef:
			d.Narrowed = append(d.Narrowed, e)
		default:
			d.Widened = append(d.Widened, e)
		}
	}
}

// runtime compares the runtime: another type or image widens, as does more memory or CPU.
func (d *GrantDiff) runtime(old, next Runtime) {
	d.changed(DiffRuntime, "image", old.Image, next.Image)
	d.changed(DiffRuntime, "type", old.Type, next.Type)
	d.ordered(DiffRuntime, "", "mem_mb", int64(old.MemMB), int64(next.MemMB))
	rank(d, DiffEntry{Axis: DiffRuntime, Item: "cpus", Old: formatCPUs(old.CPUs), New: formatCPUs(next.CPUs)}, old.CPUs, next.CPUs)
}

// hostExtensions are those of the settings extensions that add a host the admin enters, to
// egress or to the hosts of links: the others, such as x-mikan-ref, widen nothing (K4, §4.8).
func hostExtensions(exts []string) []string {
	return slices.DeleteFunc(slices.Clone(exts), func(e string) bool { return e != ExtensionEgress && e != ExtensionLinks })
}

// settingsItems are the fields of the form whose hosts open (Grant.SettingsPorts): field:port for
// each port of egress, field:links for links. A field that opens more takes the host the admin has
// entered along, so each of them widens on its own.
func settingsItems(g Grant) []string {
	var out []string
	for _, field := range slices.Sorted(maps.Keys(g.SettingsPorts)) {
		for _, port := range numberStrings(g.SettingsPorts[field]) {
			out = append(out, field+":"+port)
		}
	}
	for _, field := range g.SettingsLinks {
		out = append(out, field+":links")
	}
	return out
}

// egressItems are the host:port pairs of egress rules; a rule without ports is its host.
func egressItems(rules []EgressRule) []string {
	var out []string
	for _, r := range rules {
		if len(r.Ports) == 0 {
			out = append(out, r.Host)
		}
		for _, port := range r.Ports {
			out = append(out, net.JoinHostPort(r.Host, strconv.Itoa(port)))
		}
	}
	return out
}

func secretNames(ss []Secret) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.Name
	}
	return out
}

// secretHosts are a secret's hosts with its settings fields as setting:<field>.
func secretHosts(s Secret) []string {
	out := slices.Clone(s.Hosts)
	for _, f := range s.HostSettings {
		out = append(out, settingHostPrefix+f)
	}
	return out
}

func fieldNames(fs []FieldClass) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = string(f)
	}
	return out
}

// numberStrings write numbers in decimal: tariff ids, ports.
func numberStrings[T int | int64](ns []T) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = strconv.FormatInt(int64(n), 10)
	}
	return out
}

func unionKeys[V any](a, b map[string]V) []string {
	keys := slices.Collect(maps.Keys(a))
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// rangeText is a range as the consent shows it: RUB 100–500 for 10000 to 50000 kopecks.
func rangeText(r PriceRange) string {
	return r.Currency + " " + formatMoney(r.Min, r.Currency) + "–" + formatMoney(r.Max, r.Currency)
}

func formatCPUs(cpus float64) string {
	return strconv.FormatFloat(cpus, 'f', -1, 64)
}
