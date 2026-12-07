package proto

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"
)

// FieldKind describes the input control for a schema field.
type FieldKind string

const (
	FieldString     FieldKind = "string"
	FieldText       FieldKind = "text" // multiline string (e.g. AnyTLS padding-scheme)
	FieldInt        FieldKind = "int"
	FieldBool       FieldKind = "bool"
	FieldSelect     FieldKind = "select"
	FieldStringList FieldKind = "string_list"
	FieldSecret     FieldKind = "secret"
	FieldObject     FieldKind = "object"
)

// FieldWhen controls conditional visibility of a schema field based on another field's value.
type FieldWhen struct {
	Field    string `json:"field"`
	Equals   string `json:"equals,omitempty"`
	NotEmpty bool   `json:"not_empty,omitempty"`
}

// SchemaField describes one configurable field in a protocol's listener template.
type SchemaField struct {
	Key         string        `json:"key"`
	Kind        FieldKind     `json:"kind"`
	Required    bool          `json:"required,omitempty"`
	Default     any           `json:"default,omitempty"`
	Options     []string      `json:"options,omitempty"`
	Min         *int          `json:"min,omitempty"`
	Max         *int          `json:"max,omitempty"`
	Placeholder string        `json:"placeholder,omitempty"`
	When        *FieldWhen    `json:"when,omitempty"`
	Fields      []SchemaField `json:"fields,omitempty"`
}

// ProtocolSchema describes one listener protocol supported by the panel's schema forms.
type ProtocolSchema struct {
	Type        string        `json:"type"`
	Title       string        `json:"title"`
	Network     string        `json:"network"`
	DefaultPort string        `json:"default_port"`
	Secured     bool          `json:"secured,omitempty"`
	NodeCert    bool          `json:"node_cert,omitempty"`
	Shared      bool          `json:"shared,omitempty"`
	Fields      []SchemaField `json:"fields"`
}

func intPtr(v int) *int { return &v }

var muxOptionField = SchemaField{
	Key:  "mux-option",
	Kind: FieldObject,
	Fields: []SchemaField{
		{Key: "padding", Kind: FieldBool},
		{Key: "max-streams", Kind: FieldInt, Min: intPtr(0)},
		{
			Key:  "brutal",
			Kind: FieldObject,
			Fields: []SchemaField{
				{Key: "enabled", Kind: FieldBool},
				{Key: "up", Kind: FieldString, Placeholder: "100 Mbps"},
				{Key: "down", Kind: FieldString, Placeholder: "100 Mbps"},
			},
		},
	},
}

var realityConfigField = SchemaField{
	Key:  "reality-config",
	Kind: FieldObject,
	When: &FieldWhen{Field: "security", Equals: "reality"},
	Fields: []SchemaField{
		{Key: "dest", Kind: FieldString, Required: true, Default: "www.microsoft.com:443", Placeholder: "www.microsoft.com:443"},
		{Key: "server-names", Kind: FieldStringList, Required: true, Placeholder: "www.microsoft.com"},
		{Key: "private-key", Kind: FieldSecret},
		{Key: "short-id", Kind: FieldStringList, Placeholder: "a1b2c3d4"},
		{Key: "max-time-difference", Kind: FieldInt, Min: intPtr(0), Placeholder: "600000"},
	},
}

var bbrProfileOptions = []string{"", "conservative", "standard", "aggressive"}
var congestionOptions = []string{"", "bbr", "cubic", "new_reno"}

var protocolSchemas = []ProtocolSchema{
	{
		Type:        "vless",
		Title:       "VLESS",
		Network:     "tcp",
		DefaultPort: "443",
		Secured:     true,
		Fields: []SchemaField{
			{Key: "transport", Kind: FieldSelect, Required: true, Default: "tcp", Options: []string{"tcp", "xhttp", "ws", "grpc"}},
			{Key: "security", Kind: FieldSelect, Required: true, Default: "reality", Options: []string{"reality", "tls"}},
			{Key: "flow", Kind: FieldSelect, Options: []string{"", "xtls-rprx-vision"}, When: &FieldWhen{Field: "transport", Equals: "tcp"}},
			{Key: "ws-path", Kind: FieldString, Placeholder: "/ws", When: &FieldWhen{Field: "transport", Equals: "ws"}},
			{Key: "grpc-service-name", Kind: FieldString, Placeholder: "grpc", When: &FieldWhen{Field: "transport", Equals: "grpc"}},
			{
				Key:  "xhttp-config",
				Kind: FieldObject,
				When: &FieldWhen{Field: "transport", Equals: "xhttp"},
				Fields: []SchemaField{
					{Key: "mode", Kind: FieldSelect, Default: "stream-one", Options: []string{"stream-one", "stream-up", "packet-up"}},
					{Key: "path", Kind: FieldString, Placeholder: "/xhttp"},
				},
			},
			realityConfigField,
			{Key: "decryption", Kind: FieldSecret, Placeholder: "mlkem768x25519plus.native.600s..."},
			muxOptionField,
		},
	},
	{
		Type:        "trojan",
		Title:       "Trojan",
		Network:     "tcp",
		DefaultPort: "443",
		Secured:     true,
		Fields: []SchemaField{
			{Key: "transport", Kind: FieldSelect, Required: true, Default: "tcp", Options: []string{"tcp", "ws", "grpc"}},
			{Key: "security", Kind: FieldSelect, Required: true, Default: "reality", Options: []string{"reality", "tls"}},
			{Key: "ws-path", Kind: FieldString, Placeholder: "/ws", When: &FieldWhen{Field: "transport", Equals: "ws"}},
			{Key: "grpc-service-name", Kind: FieldString, Placeholder: "grpc", When: &FieldWhen{Field: "transport", Equals: "grpc"}},
			realityConfigField,
			muxOptionField,
		},
	},
	{
		Type:        "hysteria2",
		Title:       "Hysteria2",
		Network:     "udp",
		DefaultPort: "443",
		NodeCert:    true,
		Fields: []SchemaField{
			{Key: "obfs", Kind: FieldSelect, Default: "", Options: []string{"", "salamander", "gecko"}},
			{Key: "obfs-password", Kind: FieldSecret, When: &FieldWhen{Field: "obfs", NotEmpty: true}},
			{Key: "obfs-min-packet-size", Kind: FieldInt, Min: intPtr(GeckoMinSize), Max: intPtr(GeckoMaxSize), Placeholder: "512", When: &FieldWhen{Field: "obfs", Equals: "gecko"}},
			{Key: "obfs-max-packet-size", Kind: FieldInt, Min: intPtr(GeckoMinSize), Max: intPtr(GeckoMaxSize), Placeholder: "1200", When: &FieldWhen{Field: "obfs", Equals: "gecko"}},
			{Key: "alpn", Kind: FieldStringList, Default: []string{"h3"}, Placeholder: "h3"},
			{Key: "up", Kind: FieldString, Placeholder: "100 Mbps"},
			{Key: "down", Kind: FieldString, Placeholder: "100 Mbps"},
			{Key: "ignore-client-bandwidth", Kind: FieldBool},
			{Key: "masquerade", Kind: FieldString, Placeholder: "https://example.com"},
			{Key: "max-idle-time", Kind: FieldInt, Min: intPtr(0)},
			{Key: "cwnd", Kind: FieldInt, Min: intPtr(0)},
			{Key: "bbr-profile", Kind: FieldSelect, Options: bbrProfileOptions},
			{Key: "udp-mtu", Kind: FieldInt, Min: intPtr(0)},
			{Key: "initial-stream-receive-window", Kind: FieldInt, Min: intPtr(0)},
			{Key: "max-stream-receive-window", Kind: FieldInt, Min: intPtr(0)},
			{Key: "initial-connection-receive-window", Kind: FieldInt, Min: intPtr(0)},
			{Key: "max-connection-receive-window", Kind: FieldInt, Min: intPtr(0)},
		},
	},
	{
		Type:        "tuic",
		Title:       "TUIC v5",
		Network:     "udp",
		DefaultPort: "8443",
		NodeCert:    true,
		Fields: []SchemaField{
			{Key: "congestion-controller", Kind: FieldSelect, Default: "bbr", Options: congestionOptions},
			{Key: "alpn", Kind: FieldStringList, Default: []string{"h3"}, Placeholder: "h3"},
			{Key: "max-idle-time", Kind: FieldInt, Min: intPtr(0), Default: 15000},
			{Key: "authentication-timeout", Kind: FieldInt, Min: intPtr(0), Default: 1000},
			{Key: "max-udp-relay-packet-size", Kind: FieldInt, Min: intPtr(0)},
			{Key: "cwnd", Kind: FieldInt, Min: intPtr(0)},
			{Key: "bbr-profile", Kind: FieldSelect, Options: bbrProfileOptions},
		},
	},
	{
		Type:        "anytls",
		Title:       "AnyTLS",
		Network:     "tcp",
		DefaultPort: "443",
		NodeCert:    true,
		Fields: []SchemaField{
			{Key: "padding-scheme", Kind: FieldText, Placeholder: "stop=8\n0=30-30\n1=100-400"},
		},
	},
	{
		Type:        "trusttunnel",
		Title:       "TrustTunnel",
		Network:     "tcp",
		DefaultPort: "443",
		NodeCert:    true,
		Fields: []SchemaField{
			{Key: "congestion-controller", Kind: FieldSelect, Default: "bbr", Options: congestionOptions},
			{Key: "cwnd", Kind: FieldInt, Min: intPtr(0)},
			{Key: "bbr-profile", Kind: FieldSelect, Options: bbrProfileOptions},
		},
	},
	{
		Type:        "shadowquic",
		Title:       "ShadowQUIC",
		Network:     "udp",
		DefaultPort: "443",
		Fields: []SchemaField{
			{
				Key:  "jls-upstream",
				Kind: FieldObject,
				Fields: []SchemaField{
					{Key: "addr", Kind: FieldString, Required: true, Default: "www.google.com:443", Placeholder: "www.google.com:443"},
					{Key: "sni", Kind: FieldString, Placeholder: "www.google.com"},
				},
			},
			{Key: "alpn", Kind: FieldStringList, Default: []string{"h3"}, Placeholder: "h3"},
			{Key: "quic-versions", Kind: FieldStringList, Placeholder: "1"},
			{Key: "congestion-controller", Kind: FieldSelect, Default: "bbr", Options: congestionOptions},
			{Key: "up", Kind: FieldString, Placeholder: "100 Mbps"},
			{Key: "down", Kind: FieldString, Placeholder: "100 Mbps"},
			{Key: "ignore-client-bandwidth", Kind: FieldBool},
			{Key: "max-idle-time", Kind: FieldInt, Min: intPtr(0)},
			{Key: "cwnd", Kind: FieldInt, Min: intPtr(0)},
			{Key: "bbr-profile", Kind: FieldSelect, Options: bbrProfileOptions},
			{Key: "max-datagram-frame-size", Kind: FieldInt, Min: intPtr(0)},
			{Key: "recv-window-conn", Kind: FieldInt, Min: intPtr(0)},
			{Key: "recv-window", Kind: FieldInt, Min: intPtr(0)},
			{Key: "disable-mtu-discovery", Kind: FieldBool},
		},
	},
	{
		Type:        "mieru",
		Title:       "Mieru",
		Network:     "tcp",
		DefaultPort: "443",
		Fields: []SchemaField{
			{Key: "transport", Kind: FieldSelect, Default: "TCP", Options: []string{"TCP"}},
		},
	},
	{
		Type:        "shadowsocks",
		Title:       "Shadowsocks 2022",
		Network:     "tcp",
		DefaultPort: "8443",
		Shared:      true,
		Fields: []SchemaField{
			{Key: "cipher", Kind: FieldSelect, Required: true, Default: "2022-blake3-aes-128-gcm", Options: []string{"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305"}},
			{Key: "password", Kind: FieldSecret},
		},
	},
	{
		Type:        "sudoku",
		Title:       "Sudoku",
		Network:     "tcp",
		DefaultPort: "7443",
		Shared:      true,
		Fields: []SchemaField{
			{Key: "key", Kind: FieldSecret},
			{Key: "aead-method", Kind: FieldSelect, Default: "chacha20-poly1305", Options: []string{"chacha20-poly1305", "aes-128-gcm"}},
			{Key: "padding-min", Kind: FieldInt, Default: 2, Min: intPtr(0)},
			{Key: "padding-max", Kind: FieldInt, Default: 7, Min: intPtr(0)},
			{Key: "table-type", Kind: FieldSelect, Default: "prefer_ascii", Options: []string{"prefer_ascii", "prefer_entropy", "up_ascii_down_entropy", "up_entropy_down_ascii"}},
			{Key: "handshake-timeout", Kind: FieldInt, Min: intPtr(0)},
			{Key: "enable-pure-downlink", Kind: FieldBool, Default: true},
			{
				Key:  "httpmask",
				Kind: FieldObject,
				Fields: []SchemaField{
					{Key: "disable", Kind: FieldBool},
					{Key: "mode", Kind: FieldSelect, Options: []string{"", "legacy", "stream", "poll", "auto"}},
					{Key: "path-root", Kind: FieldString, Placeholder: "api"},
				},
			},
		},
	},
	{
		Type:        "snell",
		Title:       "Snell",
		Network:     "tcp",
		DefaultPort: "9443",
		Shared:      true,
		Fields: []SchemaField{
			{Key: "psk", Kind: FieldSecret},
			{Key: "version", Kind: FieldInt, Default: 3, Min: intPtr(1), Max: intPtr(4)},
			{
				Key:  "obfs-opts",
				Kind: FieldObject,
				Fields: []SchemaField{
					{Key: "mode", Kind: FieldSelect, Options: []string{"", "http", "tls"}},
					{Key: "host", Kind: FieldString, Placeholder: "bing.com"},
				},
			},
		},
	},
}

// Schema returns the schema of every supported protocol type, in display order.
func Schema() []ProtocolSchema {
	out := make([]ProtocolSchema, len(protocolSchemas))
	copy(out, protocolSchemas)
	return out
}

// SchemaOf returns the schema of protocol type typ.
func SchemaOf(typ string) (ProtocolSchema, bool) {
	for _, s := range protocolSchemas {
		if s.Type == typ {
			return s, true
		}
	}
	return ProtocolSchema{}, false
}

// SchemaFieldsOf extracts structured schema fields from a template for UI forms.
func SchemaFieldsOf(t Template) map[string]any {
	typ := t.Type()
	s, ok := SchemaOf(typ)
	if !ok {
		return nil
	}
	out := map[string]any{}
	for _, f := range s.Fields {
		switch f.Key {
		case "transport":
			if typ == "vless" || typ == "trojan" {
				out["transport"] = Transport(t)
			} else if v, exists := t[f.Key]; exists {
				out[f.Key] = DeepCopy(v)
			}
		case "security":
			if t.Ext().TLS == "node" {
				out["security"] = "tls"
			} else {
				out["security"] = "reality"
			}
		case "flow":
			if flow := t.Ext().Flow; flow != "" {
				out["flow"] = flow
			}
		default:
			if v, exists := t[f.Key]; exists {
				out[f.Key] = DeepCopy(v)
			}
		}
	}
	return out
}

// BuildFromSchema creates a fresh Template for protocol type typ with the given schema fields.
// When fillSecrets is true, empty required secrets/paths/targets are filled with defaults.
func BuildFromSchema(typ string, fields map[string]any, fillSecrets bool) (Template, error) {
	if _, ok := SchemaOf(typ); !ok {
		return nil, &Error{Code: "config_type", Field: "type", Detail: typ}
	}
	t := Template{"type": typ}
	if err := ApplySchemaFields(t, fields, fillSecrets); err != nil {
		return nil, err
	}
	return t, nil
}

// ApplySchemaFields applies structured schema fields to t, preserving mikan settings that are
// edited elsewhere (client, cdn, sni443) and any untouched xhttp-config tuning keys.
func ApplySchemaFields(t Template, fields map[string]any, fillSecrets bool) error {
	typ := t.Type()
	s, ok := SchemaOf(typ)
	if !ok {
		return &Error{Code: "config_type", Field: "type", Detail: typ}
	}
	if fields == nil {
		fields = map[string]any{}
	}
	if typ == "vless" || typ == "trojan" {
		if err := applySecuredTransport(t, typ, fields, fillSecrets); err != nil {
			return err
		}
	}
	for _, f := range s.Fields {
		switch f.Key {
		case "transport", "security", "flow", "ws-path", "grpc-service-name", "xhttp-config", "reality-config":
			if typ == "vless" || typ == "trojan" {
				continue
			}
		}
		v, provided := fields[f.Key]
		if !provided {
			if fillSecrets {
				if def, hasDef := defaultFieldValue(typ, f, fields); hasDef {
					t[f.Key] = def
				}
			}
			continue
		}
		cleaned, keep := cleanFieldValue(f, v)
		if !keep {
			delete(t, f.Key)
			continue
		}
		t[f.Key] = cleaned
	}
	if fillSecrets {
		if err := fillTypeSecrets(t, fields); err != nil {
			return err
		}
	}
	return nil
}

func applySecuredTransport(t Template, typ string, fields map[string]any, fillSecrets bool) error {
	tr, _ := fields["transport"].(string)
	if tr == "" {
		tr = Transport(t)
	}
	if typ == "trojan" && tr == "xhttp" {
		return fail("config_key", "xhttp-config")
	}
	switch tr {
	case "tcp":
		delete(t, "ws-path")
		delete(t, "grpc-service-name")
		delete(t, "xhttp-config")
		if typ == "vless" {
			if flow, ok := fields["flow"].(string); ok {
				setExtField(t, "flow", flow)
			}
		} else {
			setExtField(t, "flow", "")
		}
	case "ws":
		delete(t, "grpc-service-name")
		delete(t, "xhttp-config")
		setExtField(t, "flow", "")
		// The path is what makes the transport WebSocket (Transport): an edit that picks it
		// without one gets a path as a new inbound does, not a template left on TCP.
		p, _ := fields["ws-path"].(string)
		if p == "" {
			if cur, _ := t["ws-path"].(string); cur != "" {
				p = cur
			} else {
				p = "/" + randomHex(5)
			}
		}
		t["ws-path"] = p
	case "grpc":
		delete(t, "ws-path")
		delete(t, "xhttp-config")
		setExtField(t, "flow", "")
		g, _ := fields["grpc-service-name"].(string)
		if g == "" {
			if cur, _ := t["grpc-service-name"].(string); cur != "" {
				g = cur
			} else {
				g = randomHex(4)
			}
		}
		t["grpc-service-name"] = g
	case "xhttp":
		delete(t, "ws-path")
		delete(t, "grpc-service-name")
		setExtField(t, "flow", "")
		xc := t.section("xhttp-config")
		if xc == nil {
			xc = map[string]any{}
		} else {
			xc = DeepCopy(xc).(map[string]any)
		}
		if raw, ok := fields["xhttp-config"].(map[string]any); ok {
			if mode, has := raw["mode"].(string); has {
				if mode == "" {
					delete(xc, "mode")
				} else {
					xc["mode"] = mode
				}
			}
			if path, has := raw["path"].(string); has {
				if path == "" {
					delete(xc, "path")
				} else {
					xc["path"] = path
				}
			}
		}
		if fillSecrets {
			if str(xc["mode"]) == "" {
				xc["mode"] = "stream-one"
			}
			if str(xc["path"]) == "" {
				xc["path"] = "/" + randomHex(5)
			}
		}
		t["xhttp-config"] = xc
	default:
		return fail("config_key", "transport")
	}

	sec, _ := fields["security"].(string)
	if sec == "" {
		if t.Ext().TLS == "node" {
			sec = "tls"
		} else {
			sec = "reality"
		}
	}
	switch sec {
	case "tls":
		delete(t, "reality-config")
		setExtField(t, "tls", "node")
	case "reality":
		setExtField(t, "tls", "")
		rc, _ := RealityOf(t)
		if raw, ok := fields[realitySection].(map[string]any); ok {
			setRealityFields(&rc, raw)
		}
		if fillSecrets {
			if err := fillRealitySecrets(&rc); err != nil {
				return err
			}
		}
		t[realitySection] = rc.Section()
	default:
		return fail("config_tls", "security")
	}
	return nil
}

// setRealityFields writes the form's REALITY fields over r: a field the form sends empty
// goes, and so does a value of another form the template had under its key.
func setRealityFields(r *RealityConfig, raw map[string]any) {
	if r.Extra == nil {
		r.Extra = map[string]any{}
	}
	for key, field := range map[string]*string{realityDest: &r.Dest, realityPrivateKey: &r.PrivateKey} {
		if v, has := raw[key]; has {
			*field = str(v)
			delete(r.Extra, key)
		}
	}
	for key, field := range map[string]*[]string{realityServerNames: &r.ServerNames, realityShortIDs: &r.ShortIDs} {
		if v, has := raw[key]; has {
			*field = cleanStringList(v)
			delete(r.Extra, key)
		}
	}
	if v, has := raw[realityMaxTimeDiff]; has {
		if n, ok := toInt(v); ok && n > 0 {
			r.Extra[realityMaxTimeDiff] = n
		} else {
			delete(r.Extra, realityMaxTimeDiff)
		}
	}
}

// fillRealitySecrets gives a REALITY inbound what it lacks: a target, the name clients send
// for it, a key and a short ID.
func fillRealitySecrets(r *RealityConfig) error {
	if r.Dest == "" {
		r.Dest = "www.microsoft.com:443"
	}
	if len(r.Names()) == 0 {
		if host := strings.Split(r.Dest, ":")[0]; host != "" {
			r.ServerNames = []string{host}
		}
	}
	if r.PrivateKey == "" {
		k, err := genX25519()
		if err != nil {
			return err
		}
		r.PrivateKey = k
	}
	if r.ClientShortID() == "" {
		r.ShortIDs = []string{randomHex(4)}
	}
	return nil
}

func fillTypeSecrets(t Template, fields map[string]any) error {
	switch t.Type() {
	case "hysteria2":
		if obfs := t.str("obfs"); obfs != "" && t.str("obfs-password") == "" {
			t["obfs-password"] = randomHex(12)
		}
		if t.str("obfs") == "" {
			delete(t, "obfs")
			delete(t, "obfs-password")
			delete(t, "obfs-min-packet-size")
			delete(t, "obfs-max-packet-size")
		}
	case "shadowsocks":
		cipher := t.str("cipher")
		if cipher == "" {
			cipher = "2022-blake3-aes-128-gcm"
			t["cipher"] = cipher
		}
		if t.str("password") == "" {
			size, ok := ssCiphers[cipher]
			if !ok {
				size = 16
			}
			b := make([]byte, size)
			if _, err := rand.Read(b); err != nil {
				return err
			}
			t["password"] = base64.StdEncoding.EncodeToString(b)
		}
	case "sudoku":
		if t.str("key") == "" {
			t["key"] = randomHex(16)
		}
	case "snell":
		if t.str("psk") == "" {
			t["psk"] = randomHex(16)
		}
		if _, set := t["version"]; !set {
			t["version"] = snellVersion
		}
	case "shadowquic":
		if t.section("jls-upstream") == nil {
			t["jls-upstream"] = map[string]any{"addr": "www.google.com:443", "sni": "www.google.com"}
		}
	case "mieru":
		if t.str("transport") == "" {
			t["transport"] = "TCP"
		}
	}
	return nil
}

func defaultFieldValue(typ string, f SchemaField, fields map[string]any) (any, bool) {
	if f.Default == nil {
		return nil, false
	}
	if f.When != nil && !matchesWhen(f.When, fields) {
		return nil, false
	}
	if s, ok := f.Default.(string); ok && s == "" {
		return nil, false
	}
	if list, ok := f.Default.([]string); ok {
		return toAnyList(list), true
	}
	return f.Default, true
}

func matchesWhen(w *FieldWhen, fields map[string]any) bool {
	val, _ := fields[w.Field].(string)
	if w.NotEmpty {
		return val != ""
	}
	return val == w.Equals
}

func cleanFieldValue(f SchemaField, v any) (any, bool) {
	if v == nil {
		return nil, false
	}
	switch f.Kind {
	case FieldString, FieldText, FieldSelect, FieldSecret:
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, false
		}
		return s, true
	case FieldInt:
		n, ok := toInt(v)
		if !ok || (n == 0 && (f.Min == nil || *f.Min != 0)) {
			return nil, false
		}
		return n, true
	case FieldBool:
		b, ok := v.(bool)
		if !ok {
			return nil, false
		}
		if def, hasDef := f.Default.(bool); hasDef && def {
			if b {
				return nil, false
			}
			return false, true
		}
		if !b {
			return nil, false
		}
		return true, true
	case FieldStringList:
		list := cleanStringList(v)
		if len(list) == 0 {
			return nil, false
		}
		return toAnyList(list), true
	case FieldObject:
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		out := map[string]any{}
		for _, sub := range f.Fields {
			if sv, exists := m[sub.Key]; exists {
				if cleaned, keep := cleanFieldValue(sub, sv); keep {
					out[sub.Key] = cleaned
				}
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, true
	}
	return v, true
}

func cleanStringList(v any) []string {
	var raw []string
	switch x := v.(type) {
	case []string:
		raw = x
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok {
				raw = append(raw, s)
			}
		}
	case string:
		for _, part := range strings.Split(x, ",") {
			raw = append(raw, part)
		}
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func toAnyList(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

func setExtField(t Template, key, val string) {
	ext, _ := t[extKey].(map[string]any)
	if ext == nil {
		if val == "" {
			return
		}
		ext = map[string]any{}
		t[extKey] = ext
	}
	if val == "" {
		delete(ext, key)
	} else {
		ext[key] = val
	}
	if len(ext) == 0 {
		delete(t, extKey)
	}
}

func genX25519() (string, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(k.Bytes()), nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
