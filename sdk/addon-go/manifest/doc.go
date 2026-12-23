// Package manifest reads mikan.addon.json, the manifest of an addon of protocol 3 (spec §3),
// as the panel does: the panel, the SDK and the CLI share it, so what an author checks before
// signing is what the panel checks at the install.
//
// Parse is the way in. It takes the bytes of the file and either gives a Manifest that keeps
// every rule of the file, of its schema and of this package, or an *Error with the JSON pointer
// of the field at fault and the code the panel answers with. What it leaves to its caller is
// what depends on more than the file: the signature (package addontrust), the trust tier, the
// scopes and their budgets, the phases of the contribution points, the features of the panel
// and the host.
//
// The schema is spec/addons/manifest.schema.json. go run ./spec/addons/cmd/addongen writes its
// constraints into zz_generated.go as the rules Parse checks by, and stops at a keyword the
// rules cannot hold, so the package has no copy of the schema kept by hand. The vectors in
// testdata/addons-v3/manifests break each constraint once, for this package and for the
// validators of the marketplace alike.
//
// Settings is the form an addon asks the admin to fill in. Check goes over what the admin enters
// and gives what is wrong with it, the hosts the values open and the objects of the panel they name;
// ValidateValues, OpenedHosts and ObjectRefs give one of the three. Fitting is what is left of the
// values under the form of another version. NormalizeHost gives the one form in which mikan compares hosts.
package manifest
