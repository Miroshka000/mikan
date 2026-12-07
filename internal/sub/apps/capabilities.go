package apps

// The first releases of the apps' cores with what a subscription gives only to a core that
// has it. Every gate on a core's version is here, read through App's methods, so a release
// is looked up and moved in one place and not in the renderer that reads it.

// mihomoSince is the first mihomo release with a proxy type. The ones not in the core
// of 2024 (needKnown) go only to a core known to have them: an unknown type fails the
// profile.
var mihomoSince = map[string]struct {
	since     Version
	needKnown bool
}{
	"anytls":      {Version{1, 19, 3}, false},
	"mieru":       {Version{1, 19, 0}, true},
	"sudoku":      {Version{1, 19, 17}, true},
	"trusttunnel": {Version{1, 19, 21}, true},
	"shadowquic":  {Version{1, 19, 29}, true},
}

// xhttpSince is the first mihomo with the XHTTP transport.
var xhttpSince = Version{1, 19, 22}

// encryptionSince is the first mihomo with VLESS Encryption.
var encryptionSince = Version{1, 19, 13}

// geckoSince is the first mihomo with Hysteria2's Gecko obfuscation. Xray and sing-box
// got it later than the apps on them can be told apart, so only mihomo apps that name
// their core get a Gecko inbound.
var geckoSince = Version{1, 19, 26}

// getUplinkSince is the first mihomo client that uploads over XHTTP with GET.
var getUplinkSince = Version{1, 19, 32}

// ruleSince is the first mihomo with a rule type younger than the cores still around.
var ruleSince = map[string]Version{"DOMAIN-REGEX": {1, 18, 2}, "IP-ASN": {1, 18, 2}, "SRC-GEOIP": {1, 18, 4}, "DOMAIN-WILDCARD": {1, 19, 12}}

// MRSSince is the first mihomo with binary rule lists (.mrs).
var MRSSince = Version{1, 18, 7}

// RuAppsWildcardSince is the first mihomo that reads the list of Russian apps by wildcard
// (routing.DirectSets).
var RuAppsWildcardSince = Version{1, 19, 12}

// NewestMihomo is the mihomo the nodes run (go.mod), the newest an app may have: the admin
// panel's preview is made for it.
var NewestMihomo = Version{1, 19, 32}

// citrusBase is the oldest mihomo a Citrus release is built on: v0.0.0 and v1.0.0-beta.1
// came off 1.19.32. Citrus puts its own version after "clash.meta/" too, which reads as a
// mihomo older than every gate.
var citrusBase = Version{1, 19, 32}

// citrusFragmentSince is the first Citrus release whose VLESS, Trojan and AnyTLS take
// fragment-opts. An older Citrus skips the key, as stock mihomo does.
const citrusFragmentSince = "1.0.0-beta.4"

// slothclashFragmentSince is the first SlothClash whose core takes fragment-opts.
var slothclashFragmentSince = Version{0, 10, 1}

// finalmaskSince is the first xray with the fragment mask of a TCP connection
// (streamSettings.finalmask.tcp). The releases from 26.1 know finalmask but not this mask,
// and refuse the whole config that has it, as they refuse an unknown key nowhere else.
var finalmaskSince = Version{26, 7, 11}

// singBoxConfigSince is the first sing-box with the shape of the whole config the panel
// writes.
var singBoxConfigSince = Version{1, 12, 0}

// MihomoHas says whether the app's core is a mihomo known to be release v or newer. A zero
// App (the admin panel's preview) is mihomo, as in TakesOwnProfile; App.Core of another
// family is that core's version.
func (a App) MihomoHas(v Version) bool {
	return (a.Family == "" || a.Family == FamilyMihomo) && a.Core.Known() && a.Core.AtLeast(v)
}

// TakesRule says whether the app's core parses a rule of type typ: a rule it does not know
// fails the whole profile, so a younger type (ruleSince) goes only to a mihomo app that names
// a core with it.
func (a App) TakesRule(typ string) bool {
	since, young := ruleSince[typ]
	return !young || a.MihomoHas(since)
}

// TakesFragmentMask says whether the app's xray is known to take the fragment mask
// (finalmaskSince). An app that does not tell its core gets the freedom outbound, which
// every xray from 1.8 takes until it is removed.
func (a App) TakesFragmentMask() bool {
	return a.Family == FamilyXray && a.Core.Known() && a.Core.AtLeast(finalmaskSince)
}

// RunsSingBoxConfig says whether the app runs the whole sing-box config the panel writes:
// an official sing-box app (Whole) on a core with its shape.
func (a App) RunsSingBoxConfig() bool {
	return a.Whole && a.Core.AtLeast(singBoxConfigSince)
}
