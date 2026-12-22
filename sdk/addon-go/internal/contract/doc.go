// Package contract is the part of the addon contract (spec/addons) the runtime of the SDK keeps
// to: the lanes and the kinds of the inbox with their limits, the codes of refusals that pass by
// themselves, the versions of the addon API and the names of capabilities. The tables of
// zz_runtime.go come from go run ./spec/addons/cmd/addongen.
package contract

// Lane is a lane of the inbox (§12.3). InFlight is how many items of an installation it holds at
// once; LeaseMS is the lease of a batch, 0 in a lane whose items have deadlines of their own;
// ExtendMaxMS is the longest a lease lives with its extensions, 0 when it takes none.
type Lane struct {
	InFlight    int
	LeaseMS     int
	ExtendMaxMS int
}
