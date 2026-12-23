// Package secrets uses what the admin entered as the secrets of the manifest (spec §9.3). The
// panel keeps them: it puts them into a request by inject of the manifest and checks signatures by
// them, and the addon only names them. A secret with delivery: value it gives to the addon too.
package secrets
