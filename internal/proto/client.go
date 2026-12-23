package proto

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"mikan/internal/hostname"
)

// What the apps of an inbound get past the node's own settings: their uTLS profile, and
// where they connect when it is not the node itself. Subscriptions turn a template into the
// apps' connections (internal/sub/build); here is what the admin sets of them.

// Fingerprints are the uTLS profiles that mihomo (component/tls/utls.go, v1.19.31), Xray
// and sing-box all accept, so a share link and a Clash profile mimic the same browser.
// mihomo also knows chrome120, firefox120, safari16 and deprecated ones Xray refuses.
var Fingerprints = []string{"chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized"}

// RecommendedFingerprints are the ones of Fingerprints whose hello a browser of today sends
// in every app, or one of those picked at random (random). The others are outdated
// (OutdatedFingerprint): in Xray, sing-box and mihomo they send the hello of a browser of 2015
// to 2022 that only proxies send now (Edge 85, iOS 14, OkHttp on Android 11, 360 Browser 7.5,
// QQ Browser 11.1), or one of no browser at all (randomized). Citrus, the core of the Mikan
// apps, sends Edge 157 and Safari on iOS 26 for edge and ios; the other apps do not.
var RecommendedFingerprints = []string{"chrome", "firefox", "safari", "random"}

// DefaultFingerprint is what clients get when neither the inbound nor the panel picks one.
const DefaultFingerprint = "chrome"

// KnownFingerprint says whether s is one of Fingerprints.
func KnownFingerprint(s string) bool { return slices.Contains(Fingerprints, s) }

// OutdatedFingerprint says whether s is one of Fingerprints that is not recommended
// (RecommendedFingerprints). An own fingerprint is the admin's call and is not judged.
func OutdatedFingerprint(s string) bool {
	return KnownFingerprint(s) && !slices.Contains(RecommendedFingerprints, s)
}

// postQuantumFingerprint is the one of Fingerprints whose hello offers the post-quantum key
// exchange (X25519MLKEM768) in every Xray and sing-box version a client may run: their chrome is
// Chrome 131 and later (uTLS 1.7). firefox and safari offer it only in recent ones (Xray 26.9.9
// sends Firefox 148 and Safari 26.3), older ones send Firefox 120 and Safari 16 without it, and
// the panel cannot tell which an app runs; the others of the list offer none, a random one not
// always.
const postQuantumFingerprint = "chrome"

// RealityFingerprint is the uTLS profile Xray and sing-box dial a REALITY server with, given
// the client's own fp, and whether it replaces fp: fp, or DefaultFingerprint for none, as
// REALITY dials with uTLS or not at all; for a server that lets in only the clients that offer
// the post-quantum key exchange (mlkem: require-x25519mlkem768) chrome in place of another of
// Fingerprints, whose hello the server could turn away. An own fingerprint stays, the admin's
// call. mihomo is told to offer the exchange whatever its fingerprint, and Citrus sends the
// chrome hello itself for a fingerprint without it.
func RealityFingerprint(fp string, mlkem bool) (string, bool) {
	fp = cmp.Or(fp, DefaultFingerprint)
	if mlkem && KnownFingerprint(fp) && fp != postQuantumFingerprint {
		return postQuantumFingerprint, true
	}
	return fp, false
}

// fingerprintPattern is the shape of an own fingerprint the admin types: a uTLS profile
// name of mihomo or Xray that the list leaves out (chrome120, randomizednoalpn, …).
// Nothing else fits, so the value cannot break a link or a profile.
var fingerprintPattern = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

// ValidFingerprint says whether s may be used: one of Fingerprints or an own one of the
// right shape. An own one is the admin's call: an app that does not know it may refuse
// the link (Xray) or connect without uTLS (mihomo).
func ValidFingerprint(s string) bool { return KnownFingerprint(s) || fingerprintPattern.MatchString(s) }

// UsesFingerprint says whether clients of t dial through uTLS, so a fingerprint applies.
func UsesFingerprint(t Template) bool {
	switch t.Type() {
	case "vless", "trojan": // REALITY or the node certificate, never plain
		return Reality(t) || t.Ext().TLS == "node"
	case "anytls", "trusttunnel":
		return true
	}
	return false
}

// SetFingerprint writes the inbound's own fingerprint into mikan.client; "" removes it,
// so the panel's default applies again.
func SetFingerprint(t Template, fp string) error {
	if fp != "" && !ValidFingerprint(fp) {
		return fail("config_fingerprint", extKey+".client.fingerprint")
	}
	setExt(t, fp, extClient, clientFingerprint)
	return nil
}

// ClientSNI says whether clients of t send a TLS name the admin may change: the node
// certificate's protocols. A REALITY client sends the target's name, which the node
// checks against server-names, so another name would not get through.
func ClientSNI(t Template) bool {
	return !Reality(t) && (rules[t.Type()].cert || t.Ext().TLS == "node")
}

// SetClientEndpoint writes where clients connect when it is not the node itself, e.g. a
// TCP proxy (nginx stream, HAProxy) in front of an inbound on 127.0.0.1, or a CDN. An
// empty server, SNI or host, or port 0, removes that override: the node's address, the
// inbound's port, the usual TLS name and the server's HTTP host apply again.
func SetClientEndpoint(t Template, server string, port int, sni, host string) error {
	switch {
	case server != "" && !hostname.Valid(server):
		return fail("config_client_server", extKey+".client.server")
	case port < 0 || port > 65535:
		return fail("config_client_port", extKey+".client.port")
	case sni != "" && (!hostname.Name(sni) || !ClientSNI(t)):
		return fail("config_client_sni", extKey+".client.sni")
	case host != "" && (!hostname.Name(host) || !ClientHost(t)):
		return fail("config_client_host", extKey+".client.host")
	}
	setExt(t, server, extClient, clientServer)
	setExt(t, port, extClient, clientPort)
	setExt(t, sni, extClient, clientSNI)
	setExt(t, host, extClient, clientHost)
	return nil
}

// ClientHost says whether clients of t send an HTTP Host the admin may change: VLESS and
// Trojan over WebSocket or XHTTP.
func ClientHost(t Template) bool {
	switch t.Type() {
	case "vless", "trojan":
		tr := Transport(t)
		return tr == "ws" || tr == "xhttp"
	}
	return false
}

func validateClientFormats(cf *ClientFormats) error {
	if cf == nil {
		return nil
	}
	if cf.URI != "" && (strings.ContainsAny(cf.URI, "\r\n")) {
		return fail("config_client_formats", extKey+".client_formats.uri")
	}
	return nil
}

// SetExpert marks whether extra non-managed listener keys are allowed on t when stored.
func SetExpert(t Template, on bool) {
	setExt(t, on, extExpert)
}

// SetClientFormats writes or clears mikan.client_formats on t.
func SetClientFormats(t Template, cf *ClientFormats) error {
	if err := validateClientFormats(cf); err != nil {
		return err
	}
	if cf == nil || (len(cf.Clash) == 0 && len(cf.Singbox) == 0 && len(cf.Xray) == 0 && cf.URI == "") {
		setExt(t, nil, extClientFormats)
		return nil
	}
	m := map[string]any{}
	if len(cf.Clash) > 0 {
		m[formatsClash] = integers(DeepCopy(cf.Clash))
	}
	if len(cf.Singbox) > 0 {
		m[formatsSingbox] = integers(DeepCopy(cf.Singbox))
	}
	if len(cf.Xray) > 0 {
		m[formatsXray] = integers(DeepCopy(cf.Xray))
	}
	if cf.URI != "" {
		m[formatsURI] = cf.URI
	}
	setExt(t, m, extClientFormats)
	return nil
}

// integers is v, a decoded value the caller has a copy of its own of, with its whole float64
// numbers made integers in place: JSON gives every number as float64, and YAML writes one
// from a million on with an exponent (8.388608e+06), which is no integer to an app.
func integers(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = integers(e)
		}
	case []any:
		for i, e := range x {
			x[i] = integers(e)
		}
	case float64:
		if n, ok := toInt(x); ok {
			return n
		}
	}
	return v
}
