// Package contract is the part of the addon contract (spec/addons) the runtime of the SDK keeps
// to: the lanes and the kinds of the inbox with their limits, the codes of refusals that pass by
// themselves, the versions of the addon API and the names of capabilities, and since when the parts
// of a manifest are there. The tables of the zz_*.go files come from
// go run ./spec/addons/cmd/addongen.
package contract

// Lane is a lane of the inbox (§12.3). InFlight is how many items of an installation it holds at
// once; LeaseMS is the lease of a batch, 0 in a lane whose items have deadlines of their own;
// ExtendMaxMS is the longest a lease lives with its extensions, 0 when it takes none.
type Lane struct {
	InFlight    int
	LeaseMS     int
	ExtendMaxMS int
}

// Scope is a scope of the addon API: the minor that added it, how a registry reviews a manifest
// that asks for it, and what a permission has that does not say it: its Objects, empty for a scope
// without objects, and its Limits, sizes in bytes. A limit without a default is not among them.
type Scope struct {
	Since   string
	Review  Review
	Objects string
	Limits  map[string]int64
}

// Review is a registry's rule for a scope. Registry is auto, manual or never; under auto a
// request with an object of ManualObjects or a class of ManualFields is looked at by hand too.
type Review struct {
	Registry                    string
	ManualObjects, ManualFields []string
}

// HostFeature is a capability of the host: the minor its name belongs to, and what of a manifest
// does not run without it.
type HostFeature struct {
	Since     string
	NeededFor []string
}
