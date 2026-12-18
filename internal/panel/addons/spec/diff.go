package spec

import (
	"fmt"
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
)

// settingHostPrefix marks a secret's host that is a settings field's, as "setting:crm_host":
// a host name has no colon.
const settingHostPrefix = "setting:"

// DiffEntry is one change. Scope is the permission's on the axes of a permission; Item the
// field class, ref, budget, host, secret, path or part of the runtime; Old and New the values
// compared, as text.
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
// of §4.8: scope, selector, field, limit, contacts window, host, link host, secret with its
// inject, hosts and delivery, contribution, runtime, publisher, and a payment adapter's
// api_hosts and checkout_hosts. Limits compare with the tier's defaults (WithDefaults). An
// inactive contribution or scope is none: opening its phase adds it (§3.4).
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
	d.set(DiffSettings, old.SettingsExtensions, next.SettingsExtensions)
	d.set(DiffLinks, old.LinkHosts, next.LinkHosts)
	d.secrets(old.Secrets, next.Secrets)
	d.set(DiffContribution, old.Contributes, next.Contributes)
	d.runtime(old.Runtime, next.Runtime)
	d.changed(DiffPublisher, "", old.PublisherFP, next.PublisherFP)
	d.set(DiffPaymentAPI, old.Payment.API, next.Payment.API)
	d.set(DiffPaymentCheckout, old.Payment.Checkout, next.Payment.Checkout)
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
	e := DiffEntry{Axis: axis, Scope: scope, Item: item, Old: strconv.FormatInt(old, 10), New: strconv.FormatInt(next, 10)}
	switch {
	case next > old:
		d.Widened = append(d.Widened, e)
	case next < old:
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
	for _, name := range slices.Sorted(maps.Keys(next.Limits)) {
		d.ordered(DiffLimit, next.Scope, name, old.Limits[name], next.Limits[name])
	}
	for _, name := range slices.Sorted(maps.Keys(old.Limits)) {
		if _, kept := next.Limits[name]; !kept {
			d.ordered(DiffLimit, next.Scope, name, old.Limits[name], 0)
		}
	}
	for _, name := range unionKeys(old.Lists, next.Lists) {
		d.members(DiffList, next.Scope, name, idStrings(old.Lists[name]), idStrings(next.Lists[name]))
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

// secrets compares the secrets by name: their hosts, inject and delivery (§9.3).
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
		case e.New == DeliveryValue:
			d.Widened = append(d.Widened, e)
		default:
			d.Narrowed = append(d.Narrowed, e)
		}
	}
}

// runtime compares the runtime: another type or image widens, as does more memory or CPU.
func (d *GrantDiff) runtime(old, next Runtime) {
	d.changed(DiffRuntime, "image", old.Image, next.Image)
	d.changed(DiffRuntime, "type", old.Type, next.Type)
	d.ordered(DiffRuntime, "", "mem_mb", int64(old.MemMB), int64(next.MemMB))
	e := DiffEntry{Axis: DiffRuntime, Item: "cpus", Old: formatCPUs(old.CPUs), New: formatCPUs(next.CPUs)}
	switch {
	case next.CPUs > old.CPUs:
		d.Widened = append(d.Widened, e)
	case next.CPUs < old.CPUs:
		d.Narrowed = append(d.Narrowed, e)
	}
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

func idStrings(ids []int64) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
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

// rangeText is a range as the consent shows it: RUB 100–500.
func rangeText(r PriceRange) string {
	return fmt.Sprintf("%s %d–%d", r.Currency, r.Min, r.Max)
}

func formatCPUs(cpus float64) string {
	return strconv.FormatFloat(cpus, 'f', -1, 64)
}
