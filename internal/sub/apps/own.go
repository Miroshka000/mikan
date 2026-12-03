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

// DetectRequest is Detect of a request's User-Agent and X-Device-Os, where a build of mikan's
// own apps that names itself in OwnHeader runs Citrus: its core counts as no older than the
// mihomo every Citrus release is built on, whatever the User-Agent says. Kabosu fetches as
// "kabosu://", with no core, and MikanApp sends a bare "mihomo Mikan/1.5.0" when it does not
// know its core's tag: without this both went without what only a known core gets (Gecko, XHTTP
// uploading with GET, Mieru, Sudoku, TrustTunnel, ShadowQUIC). Only the builds that send the
// header are taken for Citrus: an older one may still run a stock mihomo. Fragment stays as the
// User-Agent says: Citrus has no fragment-opts.
func DetectRequest(h http.Header) App {
	a := Detect(h.Get("User-Agent"), h.Get("X-Device-Os"))
	if _, own := ParseOwn(h.Get(OwnHeader)); own && a.Family == FamilyMihomo && !a.Core.AtLeast(citrusBase) {
		a.Core = citrusBase
	}
	return a
}
