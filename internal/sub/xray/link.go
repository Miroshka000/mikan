// Package xray renders subscriptions for the apps on the Xray core (Happ, INCY, v2RayTun,
// v2rayNG…) and for every app that takes share links: the links themselves, and the
// routing Happ and INCY take beside them.
package xray

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
)

// Links are the share links of ps that app reads, one a line, and their proxies.
// Protocols only Clash profiles carry have none, nor does a ShadowQUIC server on
// an ALPN other than h3 alone for an app that does not read it (ShadowQUICALPN).
// model.ErrNoProxies when no proxy has a link.
func Links(ps []model.Proxy, app apps.App) (string, []model.Proxy, error) {
	lines := make([]string, 0, len(ps))
	in := make([]model.Proxy, 0, len(ps))
	for _, p := range ps {
		if link := linkFor(p, app); link != "" {
			lines = append(lines, link)
			in = append(in, p)
		}
	}
	if len(lines) == 0 {
		return "", nil, model.ErrNoProxies
	}
	return strings.Join(lines, "\n"), in, nil
}

// LinkNotes are what the links of ps write their own way, for the admin panel's preview: the
// fingerprint they replace for a REALITY server that lets in only the post-quantum key
// exchange (fingerprint_mlkem, proto.RealityFingerprint). An own link (RawFormats.URI) is as
// the admin wrote it.
func LinkNotes(ps []model.Proxy) []model.Note {
	var out []model.Note
	for _, p := range ps {
		if p.RawFormats != nil && p.RawFormats.URI != "" {
			continue
		}
		if _, replaced := p.TLS.RealityFingerprint(); replaced {
			out = append(out, note(p.Name, "fingerprint_mlkem"))
		}
	}
	return out
}

// Stub is the links of placeholder servers named after why there are no others, a line
// each, in order: the app shows them where the servers would be.
func Stub(names ...string) string {
	lines := make([]string, len(names))
	for i, name := range names {
		lines[i] = "vless://00000000-0000-0000-0000-000000000000@127.0.0.1:1?encryption=none&type=tcp#" + url.PathEscape(name)
	}
	return strings.Join(lines, "\n")
}

// Encode is a subscription of links as the apps fetch it: the base64 of the lines.
func Encode(links string) []byte {
	return []byte(base64.StdEncoding.EncodeToString([]byte(links)))
}

// linkFor is p's share link for app, "" for a protocol with no link an app reads: only Clash
// profiles carry those. Mieru's link is its own simple one, which goes where apps.App.Supports
// lets Mieru through: to SMProxy of the apps that take links (apps.App.MieruLink), and to a
// mihomo app that asks for links. ShadowQUIC's is SMProxy's own (apps.App.QUICLinks), and so
// is Gecko on a Hysteria2 link; a ShadowQUIC listener on an ALPN other than h3 alone has one
// only for an app that reads it (apps.App.ShadowQUICALPN).
func linkFor(p model.Proxy, app apps.App) string {
	if p.RawFormats != nil && p.RawFormats.URI != "" {
		return renderCustomURI(p.RawFormats.URI, p)
	}
	q := url.Values{}
	if p.TLS != nil {
		security(q, p)
	}
	if p.Transport != nil {
		transport(q, p.Transport)
	}
	addr := net.JoinHostPort(p.Server, strconv.Itoa(p.Port))
	name := url.PathEscape(p.Name)
	switch p.Type {
	case "vless":
		return vlessLink(p, q, addr, name)
	case "trojan":
		return "trojan://" + url.PathEscape(p.Password) + "@" + addr + "?" + q.Encode() + "#" + name
	case "hysteria2":
		return hysteria2Link(p, q, addr, name)
	case "tuic":
		return tuicLink(p, q, addr, name)
	case "anytls":
		return anyTLSLink(p, q, addr, name)
	case "shadowsocks":
		// SIP002 for 2022 methods: "method:key" percent-encoded, not base64.
		return "ss://" + url.UserPassword(p.Cipher, p.Password).String() + "@" + addr + "#" + name
	case "mieru":
		return mieruLink(p, q, name)
	case "shadowquic":
		return shadowQUICLink(p, addr, name, app)
	}
	return ""
}

// vlessLink is p's VLESS link; q already has its TLS and transport settings.
func vlessLink(p model.Proxy, q url.Values, addr, name string) string {
	q.Set("encryption", "none")
	if p.Encryption != "" {
		q.Set("encryption", p.Encryption)
	}
	if p.Flow != "" {
		q.Set("flow", p.Flow)
	}
	return "vless://" + p.UUID + "@" + addr + "?" + q.Encode() + "#" + name
}

// hysteria2Link is p's Hysteria2 link; q already has its TLS and transport settings.
func hysteria2Link(p model.Proxy, q url.Values, addr, name string) string {
	if p.Ports != "" {
		q.Set("mport", p.Ports)
	}
	if o := p.Obfs; o != nil {
		q.Set("obfs", o.Type)
		q.Set("obfs-password", o.Password)
	}
	return "hysteria2://" + url.PathEscape(p.Password) + "@" + addr + "/?" + q.Encode() + "#" + name
}

// tuicLink is p's TUIC link; q already has its TLS and transport settings.
func tuicLink(p model.Proxy, q url.Values, addr, name string) string {
	// TUIC relays UDP packet by packet ("native"), not over a stream.
	q.Set("congestion_control", p.Congestion)
	if len(p.ALPN) > 0 {
		q.Set("alpn", p.ALPN[0])
	}
	q.Set("udp_relay_mode", "native")
	return "tuic://" + p.UUID + ":" + url.PathEscape(p.Password) + "@" + addr + "?" + q.Encode() + "#" + name
}

// anyTLSLink is p's AnyTLS link; q already has its TLS and transport settings.
func anyTLSLink(p model.Proxy, q url.Values, addr, name string) string {
	// The scheme has no TLS settings of its own: the name and the pin only.
	q.Del("security")
	q.Del("fp")
	return "anytls://" + url.PathEscape(p.Password) + "@" + addr + "/?" + q.Encode() + "#" + name
}

// mieruLink is Mieru's simple link, as its own client writes it (mieru export config simple): the
// port and its transport go in the query, TCP alone as the panel's Mieru runs, and the
// link must name a profile. All the client needs of the server is in it; the rest, such
// as multiplexing, is the client's own choice.
func mieruLink(p model.Proxy, q url.Values, name string) string {
	q.Set("profile", p.Name)
	q.Set("port", strconv.Itoa(p.Port))
	q.Set("protocol", "TCP")
	return "mierus://" + url.UserPassword(p.Username, p.Password).String() + "@" + authorityHost(p.Server) + "?" + q.Encode() + "#" + name
}

// shadowQUICLink is SMProxy's ShadowQUIC link (docs.smproxy.io, Link formats):
// user and password, the JLS site's name as sni, and ALPN when it is not h3 alone.
// Apps without ShadowQUICALPN cannot read such a listener's link. UDP uses
// datagrams as in the Clash profile; unrelated TLS parameters are not included.
func shadowQUICLink(p model.Proxy, addr, name string, app apps.App) string {
	own := len(p.ALPN) > 0 && !slices.Equal(p.ALPN, []string{"h3"})
	if own && !app.ShadowQUICALPN {
		return ""
	}
	q := url.Values{}
	if own {
		q.Set("alpn", strings.Join(p.ALPN, ","))
	}
	if p.TLS != nil && p.TLS.SNI != "" {
		q.Set("sni", p.TLS.SNI)
	}
	return "shadowquic://" + url.UserPassword(p.Username, p.Password).String() + "@" + addr + "?" + q.Encode() + "#" + name
}

// authorityHost is server as a link's authority takes it: an IPv6 address in brackets, as
// net.JoinHostPort writes it before a port.
func authorityHost(server string) string {
	if strings.Contains(server, ":") {
		return "[" + server + "]"
	}
	return server
}

func security(q url.Values, p model.Proxy) {
	t := p.TLS
	if r := t.Reality; r != nil {
		// As in the configs: chrome for a server that requires the post-quantum key exchange.
		fp, _ := t.RealityFingerprint()
		for k, v := range map[string]string{"security": "reality", "sni": t.SNI, "fp": fp, "pbk": r.PublicKey, "sid": r.ShortID} {
			q.Set(k, v)
		}
		return
	}
	switch p.Type {
	case "vless", "trojan", "anytls":
		q.Set("security", "tls")
		q.Set("fp", t.Fingerprint)
		if len(p.ALPN) > 0 {
			q.Set("alpn", strings.Join(p.ALPN, ","))
		}
	}
	if t.SNI != "" {
		q.Set("sni", t.SNI)
	}
	if t.Pin == "" {
		return
	}
	// A self-signed certificate is pinned where the app reads one: Hysteria2's pinSHA256,
	// Xray's pcs (pinnedPeerCertSha256), next to the insecure flag they need to take a
	// certificate without a CA at all. The TUIC scheme has no pin of its own: SMProxy reads
	// pinSHA256 there and takes no allow_insecure without it, the other apps the flag alone.
	switch p.Type {
	case "hysteria2":
		q.Set("insecure", "1")
		q.Set("pinSHA256", t.Pin)
	case "tuic":
		q.Set("allow_insecure", "1")
		q.Set("pinSHA256", t.Pin)
	default:
		q.Set("allowInsecure", "1")
		q.Set("insecure", "1")
		q.Set("pcs", t.Pin)
	}
}

func transport(q url.Values, tr *model.Transport) {
	switch tr.Network {
	case "xhttp":
		mode := ""
		if tr.XHTTP != nil {
			mode = tr.XHTTP.Mode
		}
		for k, v := range map[string]string{"path": tr.Path, "mode": mode, "host": tr.Host} {
			if v != "" {
				q.Set(k, v)
			}
		}
		if extra := xhttpExtra(tr.XHTTP); len(extra) > 0 {
			b, _ := json.Marshal(extra)
			q.Set("extra", string(b))
		}
		q.Set("type", "xhttp")
	case "grpc":
		q.Set("type", "grpc")
		q.Set("serviceName", tr.Service)
		q.Set("mode", "gun")
	case "ws":
		q.Set("type", "ws")
		q.Set("path", tr.Path)
		if tr.Host != "" {
			q.Set("host", tr.Host)
		}
	default:
		q.Set("type", "tcp")
	}
}

// xhttpExtra is the "extra" of an XHTTP transport, under Xray's names: the padding, session
// and uplink settings, which must match on both ends, and the app's connection reuse
// (xmux). The share link and the JSON profile carry the same one.
func xhttpExtra(x *model.XHTTP) map[string]any {
	extra := map[string]any{}
	if x == nil {
		return extra
	}
	for _, s := range x.Settings {
		extra[s.Xray] = s.Value
	}
	if x.Reuse != nil {
		xmux := map[string]any{}
		for _, s := range x.Reuse {
			xmux[s.Xray] = s.Value
		}
		extra["xmux"] = xmux
	}
	return extra
}

// renderCustomURI fills an expert's own share link. {server} is the host as a link's
// authority takes it (authorityHost), as in ours. {raw_name} goes in without its control
// characters: the links are a line each, and a line break in a name would add a link of its
// own.
func renderCustomURI(tmpl string, p model.Proxy) string {
	sni := ""
	if p.TLS != nil {
		sni = p.TLS.SNI
	}
	r := strings.NewReplacer(
		"{server}", authorityHost(p.Server),
		"{port}", strconv.Itoa(p.Port),
		"{uuid}", p.UUID,
		"{username}", url.PathEscape(p.Username),
		"{password}", url.PathEscape(p.Password),
		"{sni}", url.QueryEscape(sni),
		"{name}", url.PathEscape(p.Name),
		"{raw_name}", model.WithoutControls(p.Name),
	)
	return r.Replace(tmpl)
}
