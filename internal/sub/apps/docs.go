package apps

// The documentation's list of compatible apps (the page subscriptions/compatible-apps, made of
// site/src/data/apps.json) says of every app of the Catalog what the panel gives it and what the
// app does with mikan's answer. What the panel gives it is read off the panel's code by the test
// that writes the list (TestAppsDoc). What the app does is written here, as the app's own
// documents or source say (Doc.Sources), or as mikan's code says of mikan's own apps: a claim
// with neither behind it stays out, and the list says nothing rather than something unsure.

// How an app sends the device ID (X-Hwid).
const (
	HWIDAlways  = "always"  // with every fetch
	HWIDDefault = "default" // unless the user turns it off
	HWIDOptIn   = "opt_in"  // once the user turns it on
	HWIDSetting = "setting" // as a setting of the app's says, whose default its documents do not tell
)

// The branding headers an app reads (serve.OperatorHeaders sends both sets to every app).
const (
	BrandMobile  = "X-Brand-*"
	BrandDesktop = "X-Brand-Desktop-*"
)

// How an app gets the TLS hello split (build.Profile.Fragment).
const (
	FragmentClash   = "clash"   // fragment-opts in its Clash profile: its core takes them (App.Fragment)
	FragmentOwn     = "own"     // fragment-opts once it lists FeatureFragment (DetectRequest)
	FragmentXray    = "xray"    // in its Xray configs (TakesFragmentMask)
	FragmentSingBox = "singbox" // in the whole sing-box config of the official apps (RunsSingBoxConfig)
)

// Doc is what the documentation says a known app does with a subscription of mikan. A false or
// empty field is what neither the app's documents nor mikan's code tell, not a thing the app is
// known not to do.
type Doc struct {
	ID string // the Catalog's
	// Variant is the app the rest is said of when the entry stands for more than one: a fork
	// ("FlClashX" of FlClash) or one of the apps that share the entry's words.
	Variant  string
	Term     bool // shows the term and the traffic (Subscription-Userinfo)
	Support  bool // shows the support link (Support-Url)
	Announce bool // shows the announcement (Announce); how many lines it gets is the panel's to say
	// HWID is how it sends the device ID: HWIDAlways, HWIDDefault, HWIDOptIn or HWIDSetting.
	HWID string
	// HWIDSince is the app's first release that sends the device ID, when the ones before did not.
	HWIDSince string
	// Brand is the set of branding headers it reads: BrandMobile or BrandDesktop.
	Brand string
	// Features are the words it lists in FeaturesHeader.
	Features []string
	// Fragment is how it gets the TLS hello split: FragmentClash, FragmentOwn, FragmentXray or
	// FragmentSingBox.
	Fragment string
	// FragmentSince is the app's first release that gets the split, when the ones before did not.
	FragmentSince string
	// Bypass: it offers the user to keep the apps of the list the panel names out of the VPN
	// (serve.PresetHeader).
	Bypass bool
	// Move: it moves the subscription to the address the panel names, and to the spare one
	// when its own stops answering (serve.MoveHeader, serve.FallbackHeader).
	Move bool
	// MoveSince is the app's first release that moves, when the ones before did not.
	MoveSince string
	// Sources are where the app's documents or source say what it does.
	Sources []string
}

// Docs are the Catalog's apps, in its order.
var Docs = []Doc{
	{ID: "mikan", Term: true, Support: true, Announce: true, HWID: HWIDAlways, Brand: BrandMobile, Features: []string{FeatureGroups, FeatureConn, FeatureSections}, Fragment: FragmentOwn,
		Bypass: true, Move: true, Sources: []string{"https://github.com/getmikan/MikanApp"}},
	{ID: "kabosu", Term: true, Support: true, Announce: true, HWID: HWIDDefault, Brand: BrandDesktop, Features: []string{FeatureGroups, FeatureConn, FeatureSections}, Fragment: FragmentOwn,
		Move: true, Sources: []string{"https://github.com/getmikan/Kabosu"}},
	{ID: "koala", Term: true, Support: true, Announce: true, HWID: HWIDAlways,
		Sources: []string{"https://github.com/coolcoala/koala-clash/blob/main/src/main/config/profile.ts"}},
	{ID: "clashfest", Term: true, Support: true, Announce: true, HWID: HWIDAlways, Brand: BrandMobile, Fragment: FragmentClash,
		Bypass: true, Move: true, MoveSince: "1.5.0", Sources: []string{"https://github.com/Nemu-x/ClashFest/blob/feat/init-clashfest/docs/supported-headers.md"}},
	{ID: "slothclash", Term: true, Support: true, HWID: HWIDDefault, Brand: BrandDesktop, Fragment: FragmentClash, FragmentSince: "0.10.1",
		Sources: []string{"https://github.com/Nemu-x/SlothClash"}},
	{ID: "flclash", Variant: "FlClashX", HWID: HWIDAlways, Sources: []string{"https://github.com/pluralplay/FlClashX"}},
	{ID: "verge"},
	{ID: "clashmeta"},
	{ID: "clashxmeta"},
	{ID: "cfw"},
	{ID: "cfa"},
	{ID: "clashx"},
	{ID: "mihomo"},

	{ID: "happ", Term: true, Support: true, Announce: true, HWID: HWIDDefault, Fragment: FragmentXray,
		Sources: []string{"https://www.happ.su/main/dev-docs/app-management"}},
	{ID: "incy", Term: true, Support: true, Announce: true, HWID: HWIDSetting, Fragment: FragmentXray,
		Sources: []string{"https://docs.incy.cc/en/subscription-format/", "https://docs.incy.cc/en/hwid/"}},
	{ID: "v2raytun", Term: true, Announce: true, HWID: HWIDAlways, HWIDSince: "2.3.5",
		Sources: []string{"https://docs.v2raytun.com/overview/supported-headers", "https://docs.v2raytun.com/overview/device-limit"}},
	{ID: "v2rayng"},
	{ID: "v2rayn"},
	{ID: "xray"},

	{ID: "hiddify", Term: true, Support: true, HWID: HWIDDefault, HWIDSince: "6.0.0",
		Sources: []string{"https://github.com/hiddify/hiddify-app/blob/main/lib/features/profile/data/profile_parser.dart", "https://github.com/hiddify/hiddify-app/blob/main/lib/features/profile/data/subscription_identity.dart"}},
	{ID: "karing", HWID: HWIDOptIn, Sources: []string{"https://github.com/KaringX/karing"}},
	{ID: "nekobox", Variant: "Throne", HWID: HWIDOptIn, Sources: []string{"https://github.com/throneproj/Throne"}},
	{ID: "husi"},
	{ID: "singbox", Fragment: FragmentSingBox},

	{ID: "stash"},

	{ID: "streisand"},
	{ID: "shadowrocket"},
	{ID: "foxray"},
	// Its lines: up to five (serve's linesApps).
	// SMProxy feature metadata is available from Android 665, Apple Full 518 / Lite 20,
	// Windows/Linux 438 and browser extension 0.1.13 (docs.smproxy.io, Subscription metadata).
	{ID: "smproxy", Term: true, Support: true, HWID: HWIDAlways, Announce: true, Features: []string{FeatureGroups, FeatureConn, FeatureSections},
		Sources: []string{
			"https://docs.smproxy.io/en/dev-docs/link-formats/",
			"https://docs.smproxy.io/en/dev-docs/subscription-metadata/",
			"https://docs.smproxy.io/en/dev-docs/request-headers-client-server/",
		}},
}
