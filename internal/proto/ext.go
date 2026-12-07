package proto

import "encoding/json"

const extKey = "mikan"

// Ext is the "mikan" section.
type Ext struct {
	Flow          string          `json:"flow,omitempty" yaml:"flow,omitempty"` // vless: xtls-rprx-vision
	TLS           string          `json:"tls,omitempty" yaml:"tls,omitempty"`   // "node": use the node certificate
	Expert        bool            `json:"expert,omitempty" yaml:"expert,omitempty"`
	Client        ClientOverrides `json:"client,omitzero" yaml:"client,omitempty"`
	ClientFormats *ClientFormats  `json:"client_formats,omitempty" yaml:"client_formats,omitempty"`
	CDN           *CDN            `json:"cdn,omitempty" yaml:"cdn,omitempty"` // apps reach it through a CDN (cdn.go)
	// SNI443: behind the node's SNI router on 443 (sni443.go).
	SNI443 bool `json:"sni443,omitempty" yaml:"sni443,omitempty"`
}

// ClientFormats holds expert per-format client configuration overrides for Clash, sing-box,
// Xray (JSON objects merged onto the generated proxy/outbound) and raw share URI.
type ClientFormats struct {
	Clash   map[string]any `json:"clash,omitempty" yaml:"clash,omitempty"`
	Singbox map[string]any `json:"singbox,omitempty" yaml:"singbox,omitempty"`
	Xray    map[string]any `json:"xray,omitempty" yaml:"xray,omitempty"`
	URI     string         `json:"uri,omitempty" yaml:"uri,omitempty"`
}

// ClientOverrides change what clients get without touching the server side, e.g. a CDN
// address in front of the node.
type ClientOverrides struct {
	Server      string `json:"server,omitempty" yaml:"server,omitempty"`
	Port        int    `json:"port,omitempty" yaml:"port,omitempty"`
	SNI         string `json:"sni,omitempty" yaml:"sni,omitempty"`
	Host        string `json:"host,omitempty" yaml:"host,omitempty"`               // HTTP Host of WebSocket and XHTTP; the server's when empty
	Fingerprint string `json:"fingerprint,omitempty" yaml:"fingerprint,omitempty"` // uTLS profile (Fingerprints); the panel's default when empty
}

func (t Template) Ext() Ext {
	var e Ext
	if raw, ok := t[extKey]; ok {
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &e)
	}
	return e
}
