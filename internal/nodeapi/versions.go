package nodeapi

import "mikan/internal/release"

// The first node releases with what the panel gives only to a node that runs it. Every gate
// of the panel on a node's version is here, read by VersionHas and VersionLacks.
const (
	// SSUsersSince: Shadowsocks-2022 with a key per user.
	SSUsersSince = "0.5.1.1-rc.11"
	// CustomPageSince: the admin's own front page (DesiredState.FrontHTML).
	CustomPageSince = "0.5.2.1-rc.10"
	// SiteFilesSince: the addresses of a site of several files (DesiredState.FrontFiles).
	SiteFilesSince = "0.5.2.1-rc.11"
	// ByKeySince: the SNI router tells REALITY inbounds that share a name apart by key
	// (SNIRouter.ByKey).
	ByKeySince = "0.5.2.1-rc.12"
	// SelfStealSince: the node serves its own site on loopback (DesiredState.SelfStealServe).
	SelfStealSince = "0.5.2.1-rc.16"
	// RelayIPv6Since: the relay listens over IPv6 as well.
	RelayIPv6Since = "0.5.2.1-rc.16"
	// TransitRulesSince: the node's routing rules take the traffic other nodes relay through
	// it (RoutingRule.Transit).
	TransitRulesSince = "0.5.3.2-rc.2"
	// ExtXHTTPSince: an external proxy of the server's routing over VLESS XHTTP
	// (ExtSettings.Network "xhttp"); an older node refuses it as a value it does not know.
	ExtXHTTPSince = "0.5.4.0-rc.3"
)

// VersionHas says whether a node that reported version v has what came with release first:
// a build with no release number (a developer's) has it all, a node that has not reported
// yet is not counted on.
func VersionHas(v, first string) bool {
	return v != "" && (!release.Valid(v) || release.AtLeast(v, first))
}

// VersionLacks says whether a node that reported version v is known to be older than release
// first: a node that has not reported yet is not, nor a build with no release number.
func VersionLacks(v, first string) bool {
	return v != "" && release.Valid(v) && !release.AtLeast(v, first)
}
