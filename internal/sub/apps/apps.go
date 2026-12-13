// Package apps tells the apps that fetch subscriptions apart by their User-Agent, and says
// what each can use. A subscription gives every app only what it can use: a link it cannot
// use is noise in the app at best; a proxy type an older mihomo core does not know breaks
// the whole Clash profile, and the app then keeps the old one.
package apps

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/proto"
	"mikan/internal/release"
)

// Family is an app's proxy core.
type Family string

const (
	FamilyMihomo  Family = "mihomo"  // Mikan, Kabosu, Koala Clash, SlothClash, FlClash, Clash Verge, Clash Meta for Android, ClashFest…
	FamilyXray    Family = "xray"    // Happ, v2RayTun, INCY, v2rayNG, v2rayN…
	FamilySingBox Family = "singbox" // Hiddify, Karing, NekoBox, sing-box…
	FamilyStash   Family = "stash"
	FamilyOther   Family = "other" // Shadowrocket, Streisand and apps we do not know
)

// Families in the order the admin panel lists them.
var Families = []Family{FamilyMihomo, FamilyXray, FamilySingBox, FamilyStash, FamilyOther}

// App is a subscription client as its User-Agent describes it.
type App struct {
	Family Family
	// Core is the app's mihomo, sing-box or xray core, when the app tells it or its version
	// implies it (Happ's xray: happCore).
	Core Version
	// Fragment: the app's mihomo core takes fragment-opts on a proxy, which stock mihomo
	// has none of: SlothClash from 0.10.1, an app that lists it among its core's features
	// in the User-Agent (ClashFest: "(xdrive; ...; fragment; ...)"), Citrus from
	// citrusFragmentSince by its product token, and mikan's own apps that list it in
	// FeaturesHeader (DetectRequest).
	Fragment bool
	Legacy   bool // Hiddify before 4: sing-box of 2024, before AnyTLS
	// NoAnyTLS and NoTUIC: a share-link app's build lacks a protocol the apps that take links
	// mostly run. MieruLink: the app reads Mieru's own link, which no other app that takes
	// links does; a mihomo app gets Mieru by its core (mihomoSince). QUICLinks: the app reads
	// ShadowQUIC's link and Gecko's obfuscation on a Hysteria2 link, which no other app that
	// takes links does. ShadowQUICALPN: the app reads a custom ALPN in a ShadowQUIC link.
	// SMProxy tells the five by its build and system (smproxyApp).
	NoAnyTLS, NoTUIC, MieruLink, QUICLinks, ShadowQUICALPN bool
	// Whole: the app runs a whole sing-box config, route and DNS too (the official SFA,
	// SFI, SFM, SFT); the others take its outbounds and route by their own settings.
	Whole bool
}

// TakesOwnProfile: the app takes the admin's own Clash profile, rule lists and the rules of
// routing.Services. Stash and apps we do not know get the built-in profile without them; a
// zero App (the admin panel's preview) is mihomo.
func (a App) TakesOwnProfile() bool {
	return a.Family == "" || a.Family == FamilyMihomo
}

// Version is major.minor.patch; zero when unknown.
type Version [3]int

func (v Version) Known() bool { return v != Version{} }

func (v Version) AtLeast(o Version) bool {
	for i := range v {
		if v[i] != o[i] {
			return v[i] > o[i]
		}
	}
	return true
}

var (
	mihomoVersion = regexp.MustCompile(`(?:mihomo|clash[.-]?meta)/v?(\d+)\.(\d+)\.(\d+)`)
	// hiddifyVersion: "HiddifyNext/4.1.1 (android) like ClashMeta v2ray sing-box", or
	// HiddifyNextX with the Xray core on.
	hiddifyVersion = regexp.MustCompile(`hiddifynextx?/v?(\d+)\.(\d+)\.(\d+)`)
	koalaVersion   = regexp.MustCompile(`koala-clash/v?(\d+)\.(\d+)\.(\d+)`)
	// singboxVersion: the core the official sing-box apps, Karing and Husi name.
	singboxVersion = regexp.MustCompile(`sing-box v?(\d+)\.(\d+)\.(\d+)`)
	// happVersion: "Happ/4.7.0/Android/…", the platform after the version where it says it.
	// INCY says "INCY/2.1 Happ": only a User-Agent that begins with Happ's is Happ's.
	happVersion       = regexp.MustCompile(`^happ/v?(\d+)\.(\d+)\.(\d+)(?:/([^/\s]+))?`)
	slothclashVersion = regexp.MustCompile(`slothclash/v?(\d+)\.(\d+)\.(\d+)`)
	// smproxyBuild is SMProxy's User-Agent, "SMProxy/2.0.5/422-Android": its version, the
	// build that grows on every release, and the system (docs.smproxy.io, Request headers).
	smproxyBuild = regexp.MustCompile(`^smproxy/[^/]+/(\d+)-(androidtv|android|ios|macos|tvos|windows|linux|browserchromium|browseredge|browserfirefox)$`)
	// citrusToken is the product token of Citrus, mikan's mihomo fork: "citrus/v1.0.0-beta.3",
	// or "citrus" alone from an app whose core has not run yet.
	citrusToken = regexp.MustCompile(`(?:^|\s)citrus(?:/|\s|$)`)
	// citrusVersion is the Citrus release in the product token; a build off a commit names
	// none ("citrus/dev-b0f91a1659e7").
	citrusVersion = regexp.MustCompile(`(?:^|\s)citrus/v?(\d+\.\d+\.\d+(?:-[0-9a-z.]+)?)`)
	// features are the comments of a User-Agent, "(xdrive; chain; fragment)".
	features = regexp.MustCompile(`\(([^()]*)\)`)
)

// happCore is the xray release Happ bundles, by its version on a platform (os, lowercase):
// the release notes of happ-android and happ-desktop. Unknown where they do not say, or the
// version does not tell the build: on iOS, and on macOS, whose desktop and App Store builds
// share version numbers.
func happCore(app Version, os string) Version {
	switch os {
	case "android":
		if app.AtLeast(Version{4, 7, 0}) {
			return Version{26, 9, 9}
		}
	case "windows", "linux":
		if app.AtLeast(Version{4, 5, 2}) {
			return Version{26, 9, 9}
		}
	}
	return Version{}
}

// listsFeature says whether ua names the core feature f in one of its comments.
func listsFeature(ua, f string) bool {
	for _, m := range features.FindAllStringSubmatch(ua, -1) {
		for _, t := range strings.Split(m[1], ";") {
			if strings.TrimSpace(t) == f {
				return true
			}
		}
	}
	return false
}

func versionOf(m []string) Version {
	var v Version
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v
}

// koalaCore is the mihomo release Koala Clash bundled at build time.
func koalaCore(app Version) Version {
	switch {
	case app.AtLeast(Version{1, 4, 0}):
		return Version{1, 19, 30}
	case app.AtLeast(Version{1, 2, 0}):
		return Version{1, 19, 23}
	case app.AtLeast(Version{1, 1, 0}):
		return Version{1, 19, 21}
	case app.AtLeast(Version{1, 0, 0}):
		return Version{1, 19, 20}
	}
	return Version{}
}

// DetectApp reads the app from its User-Agent by the words of the Catalog, a family at a
// time: Stash, sing-box, mihomo, xray. sing-box apps come before mihomo: Hiddify says "like
// ClashMeta" to get Clash profiles from other panels.
func DetectApp(userAgent string) App {
	return Detect(userAgent, "")
}

// Detect is DetectApp with the device's system the app tells apart (X-Device-Os), for an
// app whose User-Agent may leave it out: Happ's core differs by platform.
func Detect(userAgent, deviceOS string) App {
	ua := strings.ToLower(userAgent)
	switch {
	case names(FamilyStash, ua):
		return App{Family: FamilyStash}
	case names(FamilySingBox, ua):
		if byID["hiddify"].matches(ua) {
			// Hiddify 4 (2026) runs a sing-box 1.13 fork; the 2.x of 2024 had no AnyTLS. One
			// that does not say its version is taken for the old one.
			m := hiddifyVersion.FindStringSubmatch(ua)
			return App{Family: FamilySingBox, Legacy: m == nil || versionOf(m)[0] < 4}
		}
		// "SFA (sing-box 1.14.2; language en_US)": the official apps are the prefixes of the
		// generic sing-box entry.
		a := App{Family: FamilySingBox, Whole: slices.ContainsFunc(byID["singbox"].Prefixes, func(p string) bool {
			return strings.HasPrefix(ua, p)
		})}
		if m := singboxVersion.FindStringSubmatch(ua); m != nil {
			a.Core = versionOf(m)
		}
		return a
	case names(FamilyMihomo, ua):
		return mihomoApp(ua)
	case names(FamilyXray, ua):
		a := App{Family: FamilyXray}
		if m := happVersion.FindStringSubmatch(ua); m != nil {
			os := m[4]
			if os == "" {
				os = deviceOS
			}
			a.Core = happCore(versionOf(m), strings.ToLower(strings.TrimSpace(os)))
		}
		return a
	}
	if byID["smproxy"].matches(ua) {
		return smproxyApp(ua)
	}
	return App{Family: FamilyOther}
}

// smproxyFirst are SMProxy's first builds with AnyTLS, with TUIC, and with ShadowQUIC and
// Hysteria2's Gecko (quic), by system. Published build thresholds:
// https://docs.smproxy.io/en/dev-docs/link-formats/#shadowquic-and-hysteria-2-gecko
// A system's build grows on every release; Android TV counts as Android.
// ALPN is a separate capability. Zero means no build of that system has it yet.
var smproxyFirst = map[string]struct{ anytls, tuic, quic, alpn int }{
	"android":   {557, 469, 660, 662},
	"androidtv": {557, 469, 660, 662},
	"ios":       {421, 346, 511, 513},
	"macos":     {421, 346, 511, 513},
	"tvos":      {421, 346, 511, 513},
	"windows":   {310, 240, 432, 435},
	"linux":     {310, 240, 432, 435},
}

// smproxyApp: SMProxy takes the links of every protocol, AnyTLS, TUIC, ShadowQUIC and Gecko
// from the builds that run them, Mieru's on every system of smproxyFirst (ua lowercase): the
// documents name no first build with it, and a build without it skips the link and keeps the
// rest. A build before ShadowQUIC and Gecko would show an error on such a server, as its
// documents say of an obfuscation it does not know, so they wait for the build. One that
// does not say its build and system, or a system with none of them (its browser extension),
// is taken for a build without them.
func smproxyApp(ua string) App {
	without := App{Family: FamilyOther, NoAnyTLS: true, NoTUIC: true}
	m := smproxyBuild.FindStringSubmatch(ua)
	if m == nil {
		return without
	}
	first, ok := smproxyFirst[m[2]]
	if !ok {
		return without
	}
	build, _ := strconv.Atoi(m[1])
	return App{Family: FamilyOther, NoAnyTLS: build < first.anytls, NoTUIC: build < first.tuic, MieruLink: true,
		QUICLinks: first.quic > 0 && build >= first.quic, ShadowQUICALPN: first.alpn > 0 && build >= first.alpn}
}

// mihomoApp reads a mihomo app's core and features from its User-Agent (lowercase).
func mihomoApp(ua string) App {
	a := App{Family: FamilyMihomo, Fragment: listsFeature(ua, "fragment")}
	if m := mihomoVersion.FindStringSubmatch(ua); m != nil {
		a.Core = versionOf(m)
	} else if m := koalaVersion.FindStringSubmatch(ua); m != nil {
		a.Core = koalaCore(versionOf(m))
	}
	if citrusToken.MatchString(ua) && !a.Core.AtLeast(citrusBase) {
		a.Core = citrusBase
	}
	if m := citrusVersion.FindStringSubmatch(ua); m != nil && release.AtLeast(m[1], citrusFragmentSince) {
		a.Fragment = true
	}
	if m := slothclashVersion.FindStringSubmatch(ua); m != nil && versionOf(m).AtLeast(slothclashFragmentSince) {
		a.Fragment = true
	}
	return a
}

// Supports says whether the app can use an inbound.
func (a App) Supports(n proto.Needs) bool {
	switch a.Family {
	case FamilyMihomo:
		known := a.Core.Known()
		if t, ok := mihomoSince[n.Type]; ok && (known && !a.Core.AtLeast(t.since) || !known && t.needKnown) {
			return false
		}
		if known && (n.Transport == "xhttp" && !a.Core.AtLeast(xhttpSince) || n.Encryption && !a.Core.AtLeast(encryptionSince)) {
			return false
		}
		// An older core fails the whole profile on an obfs it does not know.
		if n.Gecko && !(known && a.Core.AtLeast(geckoSince)) {
			return false
		}
		// Uploading with GET came in 1.19.32; an older client sends POST and the CDN
		// in front, the reason for GET, drops it.
		if n.GetUplink && !(known && a.Core.AtLeast(getUplinkSince)) {
			return false
		}
		return true
	case FamilyXray: // no TUIC, AnyTLS or the mihomo-only types in Xray
		if n.Gecko {
			return false
		}
		switch n.Type {
		case "vless", "trojan", "hysteria2", "shadowsocks":
			return true
		}
	case FamilySingBox: // no XHTTP, VLESS Encryption or Gecko in sing-box
		if n.Transport == "xhttp" || n.Encryption || n.Gecko {
			return false
		}
		switch n.Type {
		case "vless", "trojan", "hysteria2", "tuic", "shadowsocks":
			return true
		case "anytls":
			return !a.Legacy
		}
	case FamilyStash:
		if n.Gecko || n.GetUplink {
			return false
		}
		switch n.Type {
		case "vless", "trojan", "hysteria2", "tuic", "anytls", "shadowsocks", "snell":
			return true
		}
	default: // what a share link can carry
		if n.Gecko && !a.QUICLinks {
			return false
		}
		switch n.Type {
		case "vless", "trojan", "hysteria2", "shadowsocks":
			return true
		case "tuic":
			return !a.NoTUIC
		case "anytls":
			return !a.NoAnyTLS
		case "mieru":
			return a.MieruLink
		case "shadowquic":
			return a.QUICLinks
		}
	}
	return false
}

// For lists who gets an inbound, for the admin panel: the families, and SMProxy ("smproxy",
// its catalog id) where it alone of the apps of no family does. The panel calls that family
// "Shadowrocket and others", which would not be so of Mieru, ShadowQUIC and Gecko
// (App.MieruLink, App.QUICLinks).
func For(n proto.Needs) []string {
	out := []string{}
	for _, f := range Families {
		// A mihomo core of today: what the families can do at best. The apps of no family
		// count as most of them are, with no MieruLink or QUICLinks.
		if (App{Family: f, Core: Version{99}}).Supports(n) {
			out = append(out, string(f))
		}
	}
	// SMProxy as its newest builds are: every protocol of smproxyFirst and Mieru's link.
	if !slices.Contains(out, string(FamilyOther)) && (App{Family: FamilyOther, MieruLink: true, QUICLinks: true}).Supports(n) {
		out = append(out, "smproxy")
	}
	return out
}
