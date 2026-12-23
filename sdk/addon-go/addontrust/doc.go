// Package addontrust reads and checks what trust v3 of mikan addons signs (spec §2.3): the
// strict JSON every signed document is parsed by, the keys of publishers and catalogs with
// their fingerprints, and Ed25519 signatures in the context of a kind of document. The panel
// and the SDK's tools share it, and the host runs the same vectors in Rust
// (testdata/addons-v3), so the admin never approves bytes the host would read otherwise.
//
// The contexts and the form of keys in zz_generated.go come from spec/addons/trust.yaml
// through go run ./spec/addons/cmd/addongen.
package addontrust
