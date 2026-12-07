package proto

// The mikan section of a template holds mikan's own settings, which never reach the core.
// Ext reads it, Validate refuses a key Ext has no field for, and setExt writes one key of
// it: the names below are the one spelling of its keys for all three.
const extKey = "mikan"

const (
	extFlow          = "flow"
	extTLS           = "tls"
	extExpert        = "expert"
	extClient        = "client"
	extClientFormats = "client_formats"
	extCDN           = "cdn"
	extSNI443        = "sni443"

	clientServer      = "server"
	clientPort        = "port"
	clientSNI         = "sni"
	clientHost        = "host"
	clientFingerprint = "fingerprint"
	// clientXHTTP holds the apps' own XHTTP settings (xhttp.go), outside ClientOverrides.
	clientXHTTP = "xhttp"

	formatsClash   = "clash"
	formatsSingbox = "singbox"
	formatsXray    = "xray"
	formatsURI     = "uri"

	cdnHeader  = "header"
	cdnTrusted = "trusted"
)

// Ext is the "mikan" section.
type Ext struct {
	Flow          string // vless: xtls-rprx-vision
	TLS           string // "node": use the node certificate
	Expert        bool
	Client        ClientOverrides
	ClientFormats *ClientFormats
	CDN           *CDN // apps reach it through a CDN (cdn.go)
	// SNI443: behind the node's SNI router on 443 (sni443.go).
	SNI443 bool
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
	Server      string
	Port        int
	SNI         string
	Host        string // HTTP Host of WebSocket and XHTTP; the server's when empty
	Fingerprint string // uTLS profile (Fingerprints); the panel's default when empty
}

// Ext reads the mikan section by its keys as they are spelled, with no trip through JSON (it
// is read many times for every subscription): a value of another type than its field's
// leaves the field empty, a port that is no whole number too, and a client_formats or cdn
// set to anything but null is there, if empty. The maps and lists it gives are its own.
func (t Template) Ext() Ext {
	var e Ext
	sec, _ := t[extKey].(map[string]any)
	for k, v := range sec {
		e.take(k, v)
	}
	return e
}

// take reads key k of the mikan section, value v, into its field; false for a key Ext has
// no field for.
func (e *Ext) take(k string, v any) bool {
	switch k {
	case extFlow:
		e.Flow, _ = v.(string)
	case extTLS:
		e.TLS, _ = v.(string)
	case extExpert:
		e.Expert, _ = v.(bool)
	case extSNI443:
		e.SNI443, _ = v.(bool)
	case extClient:
		e.Client = clientOf(v)
	case extClientFormats:
		e.ClientFormats = formatsOf(v)
	case extCDN:
		e.CDN = cdnOf(v)
	default:
		return false
	}
	return true
}

func clientOf(v any) ClientOverrides {
	m, _ := v.(map[string]any)
	var c ClientOverrides
	c.Server, _ = m[clientServer].(string)
	c.Port, _ = toInt(m[clientPort])
	c.SNI, _ = m[clientSNI].(string)
	c.Host, _ = m[clientHost].(string)
	c.Fingerprint, _ = m[clientFingerprint].(string)
	return c
}

func formatsOf(v any) *ClientFormats {
	if v == nil {
		return nil
	}
	m, _ := v.(map[string]any)
	f := &ClientFormats{Clash: objectOf(m[formatsClash]), Singbox: objectOf(m[formatsSingbox]), Xray: objectOf(m[formatsXray])}
	f.URI, _ = m[formatsURI].(string)
	return f
}

// objectOf is a copy of v when it is a map, its whole numbers as integers (a template the
// panel stored from JSON may hold 8.388608e+06), nil when v is no map.
func objectOf(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return integers(DeepCopy(m)).(map[string]any)
	}
	return nil
}

func cdnOf(v any) *CDN {
	if v == nil {
		return nil
	}
	m, _ := v.(map[string]any)
	c := &CDN{Trusted: stringsOf(m[cdnTrusted])}
	c.Header, _ = m[cdnHeader].(string)
	return c
}

// stringsOf is v as a list of strings, an item of another type "": nil when v is no list.
func stringsOf(v any) []string {
	switch x := v.(type) {
	case []string:
		return append([]string{}, x...)
	case []any:
		out := make([]string, len(x))
		for i, e := range x {
			out[i], _ = e.(string)
		}
		return out
	}
	return nil
}

// setExt writes v at path in t's mikan section: one of its keys, or a key of its client part
// (extClient, clientSNI). A v of nil, "", 0 or false takes the key out, and with it each map
// it leaves empty, the section too; a key that is not there, or is under a value that is no
// map, leaves t as it is. Any other v is written, a value on the way that is no map giving
// way to a map. The other keys stay as they are.
func setExt(t Template, v any, path ...string) {
	path = append([]string{extKey}, path...)
	switch v {
	case nil, "", 0, false:
		unsetIn(t, path)
		return
	}
	m := map[string]any(t)
	for _, k := range path[:len(path)-1] {
		next, ok := m[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[k] = next
		}
		m = next
	}
	m[path[len(path)-1]] = v
}

// unsetIn takes the key at path out of m, and the maps on the way that it leaves empty.
func unsetIn(m map[string]any, path []string) {
	k := path[0]
	if len(path) > 1 {
		inner, ok := m[k].(map[string]any)
		if !ok {
			return
		}
		if unsetIn(inner, path[1:]); len(inner) > 0 {
			return
		}
	}
	delete(m, k)
}
