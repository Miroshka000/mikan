package domain

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/nodeapi"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tlscert"
	"mikan/internal/proto"
)

// What an inbound's template, port and address must pass before they are saved: mikan's
// rules, the names it leads to, and the node's own mihomo.

// clientTarget is what a template says about where clients connect, as one comparable
// value: its client endpoint (ClientEndpoint, the CDN included) and an expert's client
// configs of every format, which may name any server. The fingerprint and the XHTTP
// tuning of mikan.client send nobody elsewhere and are left out.
func clientTarget(t proto.Template) string {
	ext := t.Ext()
	c := ext.Client
	b, _ := json.Marshal(struct {
		Server, SNI, Host string
		Port              int
		CDN               *proto.CDN
		Formats           *proto.ClientFormats
	}{c.Server, c.SNI, c.Host, c.Port, ext.CDN, ext.ClientFormats})
	return string(b)
}

// CheckTemplate parses and checks a template for an inbound of node on port: mikan's
// rules first, then mihomo's own parser on the node, so a broken template never replaces
// a working listener. A node that cannot be reached does not stop it: the node checks
// again when it applies the template.
func (s *Inbounds) CheckTemplate(ctx context.Context, node db.Node, config, port string) (proto.Template, error) {
	t, _, err := s.checkTemplateWithCert(ctx, node, config, port, "", "")
	return t, err
}

func (s *Inbounds) checkTemplateWithCert(ctx context.Context, node db.Node, config, port, certPEM, keyPEM string) (proto.Template, string, error) {
	t, err := proto.Parse(config)
	if err != nil {
		return nil, "", err
	}
	selfSteal, err := SelfStealPort(ctx, s.st.Q, node)
	if err != nil {
		return nil, "", err
	}
	isExpert := node.Mode == NodeModeExpert
	extra, formats := proto.HasExtraKeys(t), t.Ext().ClientFormats != nil
	switch {
	case !isExpert && extra:
		return nil, "", &proto.Error{Code: "config_expert_only", Field: "config"}
	case !isExpert && formats:
		return nil, "", &proto.Error{Code: "config_expert_only", Field: "mikan.client_formats"}
	case extra || formats:
		proto.SetExpert(t, true)
		config = proto.Marshal(t)
	case t.Ext().Expert:
		// The marker goes with what only expert mode takes: a template that holds none of it
		// any more (cleared, or of a node that left expert mode) is saved without it.
		proto.SetExpert(t, false)
		config = proto.Marshal(t)
	}
	if err := proto.Validate(t, proto.Options{SelfStealPort: selfSteal, AllowExtraKeys: isExpert}); err != nil {
		return nil, "", err
	}
	// Checked here, not in proto.Validate: nodes keep applying templates saved before.
	if fp := t.Ext().Client.Fingerprint; fp != "" && !proto.ValidFingerprint(fp) {
		return nil, "", &proto.Error{Code: "config_fingerprint", Field: "mikan.client.fingerprint", Detail: fp}
	}
	// mihomo's ws client ignores reality-opts and Xray has no REALITY over WebSocket: the
	// client would do plain TLS to the masking site.
	if t["ws-path"] != nil && t["reality-config"] != nil {
		return nil, "", &proto.Error{Code: "config_ws_reality", Field: "ws-path"}
	}
	if err := s.checkDestResolves(ctx, t); err != nil {
		return nil, "", err
	}
	if err := s.dryRunCert(ctx, node, t, port, selfSteal, certPEM, keyPEM); err != nil {
		return nil, "", err
	}
	return t, config, nil
}

// checkDestResolves refuses a REALITY target, or ShadowQUIC's site of disguise, whose name
// leads to this host or its network: proto.Validate reads the text, and every DNS name
// looks public. The node dials the target for every probe of the port, past the rules that
// fence its users in, so such a name would publish an internal service to the internet.
// Both families are looked at, and a name the panel cannot look up is refused as well: one
// that resolves only where the node is (an internal zone, the cloud's metadata name) is
// exactly what must not pass. The node checks again when it dials (Citrus public-dest, from
// v1.0.0-beta.4).
func (s *Inbounds) checkDestResolves(ctx context.Context, t proto.Template) error {
	if s.resolve == nil {
		return nil
	}
	dest, _ := presets.Dest(t)
	if err := s.checkResolves(ctx, dest, "reality-config.dest", "reality_dest_private"); err != nil {
		return err
	}
	if up, ok := t["jls-upstream"].(map[string]any); ok {
		addr, _ := up["addr"].(string)
		return s.checkResolves(ctx, addr, "jls-upstream.addr", "jls_upstream_private")
	}
	return nil
}

// checkResolves is checkDestResolves for one host:port; private is the code of a refusal.
func (s *Inbounds) checkResolves(ctx context.Context, hostPort, field, private string) error {
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil || host == "" {
		return nil
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil // a literal address: proto.Validate has judged it
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := s.resolve(ctx, host)
	if err != nil || len(addrs) == 0 {
		return &proto.Error{Code: "dest_unresolved", Field: field, Detail: host}
	}
	for _, a := range addrs {
		if !netaddr.IsPublic(a) {
			return &proto.Error{Code: private, Field: field, Detail: host}
		}
	}
	return nil
}

// tryOnNode runs a saved template through the node's mihomo on another port.
func (s *Inbounds) tryOnNode(ctx context.Context, node db.Node, config, port string) error {
	return s.tryOnNodeCert(ctx, node, config, port, "", "")
}

func (s *Inbounds) tryOnNodeCert(ctx context.Context, node db.Node, config, port, certPEM, keyPEM string) error {
	t, err := proto.Parse(config)
	if err != nil {
		return err
	}
	selfSteal, err := SelfStealPort(ctx, s.st.Q, node)
	if err != nil {
		return err
	}
	return s.dryRunCert(ctx, node, t, port, selfSteal, certPEM, keyPEM)
}

func (s *Inbounds) dryRun(ctx context.Context, node db.Node, t proto.Template, port string, selfSteal int) error {
	return s.dryRunCert(ctx, node, t, port, selfSteal, "", "")
}

func (s *Inbounds) dryRunCert(ctx context.Context, node db.Node, t proto.Template, port string, selfSteal int, certPEM, keyPEM string) error {
	if s.dry == nil {
		return nil
	}
	err := s.dry.Validate(ctx, node.ID, nodeapi.ValidateRequest{
		Inbound:       nodeapi.Inbound{Name: "validate", Port: port, Config: t.JSON(), TLSCertPEM: certPEM, TLSKeyPEM: keyPEM},
		SelfStealPort: selfSteal,
	})
	if errors.Is(err, nodeapi.ErrUnavailable) {
		return nil
	}
	return err
}

func validateInboundCert(certPEM, keyPEM string, now time.Time) (string, string, error) {
	certPEM = strings.TrimSpace(certPEM)
	keyPEM = strings.TrimSpace(keyPEM)
	if certPEM == "" && keyPEM == "" {
		return "", "", nil
	}
	if certPEM == "" {
		return "", "", &proto.Error{Code: tlscert.ErrCertPEM.Error(), Field: "cert_pem"}
	}
	if keyPEM == "" {
		return "", "", &proto.Error{Code: tlscert.ErrKeyPEM.Error(), Field: "key_pem"}
	}
	if _, err := tlscert.ParseCustom([]byte(certPEM), []byte(keyPEM), now); err != nil {
		field := "cert_pem"
		if errors.Is(err, tlscert.ErrKeyPEM) || errors.Is(err, tlscert.ErrKeyMismatch) || errors.Is(err, tlscert.ErrKeyWeak) {
			field = "key_pem"
		}
		return "", "", &proto.Error{Code: err.Error(), Field: field}
	}
	return certPEM, keyPEM, nil
}

// ownSite says whether dest, a REALITY site as the admin gave it, is one of the node's own
// names (on the panel's own node the panel's domain and the subscriptions' domain, on a
// remote one its domain, on any port), and gives what it stands for: the node's own site on
// loopback (SelfStealDest), asked for by that name. "My own domain" typed as a site means
// the site this server shows. Taken as written, the name leads to the server's own address:
// on 443 that is the node itself, whose certificate is for another name ("the certificate
// does not suit the name"), and behind the shared 443 it is the very inbound that asks,
// without end.
func (s *Inbounds) ownSite(ctx context.Context, node db.Node, dest string) (target, name string, own bool, err error) {
	host, _, splitErr := net.SplitHostPort(strings.TrimSpace(dest))
	if splitErr != nil || host == "" {
		return "", "", false, nil
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	names, err := s.ownNames(ctx, node)
	if err != nil || !slices.Contains(names, host) {
		return "", "", false, err
	}
	port, err := SelfStealPort(ctx, s.st.Q, node)
	if err != nil || port == 0 {
		return "", "", false, err
	}
	return SelfStealDest(port), host, true, nil
}

// ownNames are the names node shows its own site under, lowercase: the panel's domain and
// the subscriptions' domain on the panel's own node, the node's domain on a remote one that
// serves its own site (OwnName).
func (s *Inbounds) ownNames(ctx context.Context, node db.Node) ([]string, error) {
	if node.Address != "" {
		if name := OwnName(node); name != "" {
			return []string{name}, nil
		}
		return nil, nil
	}
	set := settings.New(s.st.Q)
	var out []string
	for _, key := range []string{settings.KeyDomain, settings.KeySubDomain} {
		n, err := set.String(ctx, key)
		if err != nil {
			return nil, err
		}
		if n = strings.ToLower(strings.TrimSuffix(n, ".")); n != "" {
			out = append(out, n)
		}
	}
	return out, nil
}

// MaxHopPorts is the widest Hysteria2 hopping range a new port may be. Since Citrus
// v1.0.0-beta.4 one QUIC server takes the whole range, but every port of it is still a socket
// and a goroutine that reads it: 1000 ports are about 1000 of each and 5-8 MiB. A node not yet
// updated to that core runs a QUIC server of its own on every port, five goroutines and about
// 120 KB each, so 20000-30000 held over a gigabyte of its memory. A hundred ports is enough to
// hop; a wider range saved before keeps working (ParsePort).
const MaxHopPorts = 1000

// HopPorts is how many ports spec takes: 1 for a port, every port of a range, 0 when spec
// is neither.
func HopPorts(spec string) int {
	lo, hi, ok := ParsePort(spec)
	if !ok {
		return 0
	}
	return hi - lo + 1
}

// checkNewPort accepts a port, or a hopping range of at most MaxHopPorts, for an inbound
// made, copied or given another port.
func checkNewPort(spec string) error {
	switch n := HopPorts(spec); {
	case n == 0:
		return ErrBadPort
	case n > MaxHopPorts:
		return ErrPortRangeWide
	}
	return nil
}

// ParseListen reads the address an inbound listens on: "" (or 0.0.0.0, ::) for every
// address, else one IPv4 or IPv6 address, e.g. 127.0.0.1 behind nginx on the same server.
func ParseListen(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" || a.IsMulticast() {
		return "", ErrBadListen
	}
	if a.IsUnspecified() {
		return "", nil
	}
	return a.Unmap().String(), nil
}

// ListenPinsPort: an inbound on an address of its own sits behind a TCP proxy (nginx
// stream, HAProxy) that forwards to its port, so the port must not move on its own. Two
// inbounds of a node still may not share a port number on different addresses: one rule
// for every check, and a bind on every address takes the port on all of them.
func ListenPinsPort(listen string) bool { return listen != "" }

// ListenPinsSNI: the same proxy may pick the backend by the site's name (nginx stream,
// HAProxy), and the panel cannot tell, so a new site would lose the inbound's clients.
func ListenPinsSNI(listen string) bool { return listen != "" }
