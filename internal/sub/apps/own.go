package apps

import (
	"net/http"
	"regexp"
	"strings"
)

// OwnHeader is what mikan's own apps, MikanApp on Android and Kabosu on the desktop, send with
// every request to the panel, a subscription's fetch too: "<app>/<version>", the app by its
// catalog id ("mikan/1.5.0", "kabosu/0.3.0"). The endpoints of the apps (/<token>/app/) answer
// only a request that carries it: a browser cannot send it from another site without asking
// the panel first, and the panel never lets it.
const OwnHeader = "X-Mikan-App"

// FeaturesHeader lists, comma-separated, what mikan's own app takes from the panel: the
// extensions it shows (server groups, the sections of the servers, the connections' version:
// serve's "groups", "sections" and "conn") and what its core can do.
const FeaturesHeader = "X-Mikan-Features"

// FeatureFragment in FeaturesHeader: the app's Citrus takes fragment-opts (Citrus 1.0.0-beta.4
// and newer), so its Clash profile gets the TLS hello split.
const FeatureFragment = "fragment"

// Own is mikan's own app as OwnHeader names it.
type Own struct {
	ID      string // the catalog id: "mikan" or "kabosu"
	Version string // the app's version as it gave it, lowercase
}

// String is the header's value as the panel keeps it: "mikan/1.5.0".
func (o Own) String() string { return o.ID + "/" + o.Version }

// ownValue is "<app>/<version>": a version begins with a digit and holds at most 32 of
// letters, digits, ".", "+" and "-".
var ownValue = regexp.MustCompile(`^(mikan|kabosu)/([0-9][0-9a-z.+-]{0,31})$`)

// ParseOwn reads OwnHeader's value, in any case: false for anything but one of mikan's apps
// with a version.
func ParseOwn(v string) (Own, bool) {
	m := ownValue.FindStringSubmatch(strings.ToLower(strings.TrimSpace(v)))
	if m == nil {
		return Own{}, false
	}
	return Own{ID: m[1], Version: m[2]}, true
}

// WantsFeature says whether the app lists f in FeaturesHeader: case and spaces do not matter,
// and the header may be repeated.
func WantsFeature(h http.Header, f string) bool {
	for _, v := range h.Values(FeaturesHeader) {
		for _, x := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(x), f) {
				return true
			}
		}
	}
	return false
}

// DetectRequest is Detect of a request's User-Agent and X-Device-Os, where a build of mikan's
// own apps that names itself in OwnHeader runs Citrus: its core counts as no older than the
// mihomo every Citrus release is built on, whatever the User-Agent says. Kabosu fetches as
// "kabosu://", with no core, and MikanApp sends a bare "mihomo Mikan/1.5.0" when it does not
// know its core's tag: without this both went without what only a known core gets (Gecko, XHTTP
// uploading with GET, Mieru, Sudoku, TrustTunnel, ShadowQUIC). Only the builds that send the
// header are taken for Citrus: an older one may still run a stock mihomo. Neither User-Agent
// tells the Citrus release, so the TLS hello split (Fragment) goes to a build that lists
// FeatureFragment.
func DetectRequest(h http.Header) App {
	a := Detect(h.Get("User-Agent"), h.Get("X-Device-Os"))
	if _, own := ParseOwn(h.Get(OwnHeader)); !own || a.Family != FamilyMihomo {
		return a
	}
	if !a.Core.AtLeast(citrusBase) {
		a.Core = citrusBase
	}
	if WantsFeature(h, FeatureFragment) {
		a.Fragment = true
	}
	return a
}
