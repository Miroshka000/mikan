package proto_test

import (
	"errors"
	"testing"

	"mikan/internal/proto"
)

// Expert mode lets a template carry keys beyond its type's list, but not the ones that would
// take its users past the node's REJECT rules and egress guard, read files on the server,
// dial addresses nothing checked or bind a UDP port the panel gave another listener.
func TestExpertKeepsGuardedKeysOut(t *testing.T) {
	guarded := map[string]any{
		"proxy": "DIRECT", "rule": "open", "routing-mark": 255, "egress-guard": false,
		"proxy-protocol": true, "proxy-protocol-trusted": []any{"0.0.0.0/0"},
		"trusted-proxy-header": "X-Forwarded-For", "trusted-proxies": []any{"0.0.0.0/0"},
		"fallback-page": "tls/node.key", "ech-key": "tls/node.key", "client-auth-cert": "/etc/passwd",
		"xdrive-config": map[string]any{"service": "local"},
		"fallbacks":     []any{map[string]any{"dest": "127.0.0.1:22"}}, "fallback": "127.0.0.1:22",
		"shadow-tls": map[string]any{"enable": true}, "res-tls": map[string]any{"enable": true},
		"jls-config": map[string]any{"enable": true}, "realm-opts": map[string]any{"enable": true},
		"udp": true, "kcp-tun": map[string]any{"enable": true},
	}
	for key, val := range guarded {
		tpl, err := proto.Parse("type: anytls\nmikan:\n  expert: true\n")
		if err != nil {
			t.Fatal(err)
		}
		tpl[key] = val
		if proto.HasExtraKeys(tpl) {
			t.Errorf("%s counts as a key expert mode takes", key)
		}
		for _, o := range []proto.Options{{}, {AllowExtraKeys: true}} {
			var pe *proto.Error
			if err := proto.Validate(tpl, o); !errors.As(err, &pe) || pe.Code != "config_key" || pe.Field != key {
				t.Errorf("%s with %+v: %v", key, o, err)
			}
		}
	}
	// A key the core only tunes still passes in expert mode.
	tpl, err := proto.Parse("type: anytls\nalpn: [h2]\nmikan:\n  expert: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if !proto.HasExtraKeys(tpl) {
		t.Fatal("alpn on anytls is an expert key")
	}
	if err := proto.Validate(tpl, proto.Options{}); err != nil {
		t.Fatalf("expert alpn: %v", err)
	}
}

func TestExpertExtraKeysAndClientFormats(t *testing.T) {
	raw := `
type: anytls
tfo: true
mikan:
  expert: true
  client_formats:
    clash:
      tfo: true
    singbox:
      tcp_fast_open: true
    xray:
      mux:
        enabled: false
    uri: "anytls://{password}@{server}:{port}?sni={sni}#{name}"
`
	tpl, err := proto.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.HasExtraKeys(tpl) {
		t.Fatal("expected HasExtraKeys(tpl) == true")
	}
	if err := proto.Validate(tpl, proto.Options{}); err != nil {
		t.Fatalf("expected valid template with mikan.expert=true, got %v", err)
	}

	// Removing mikan.expert without Options.AllowExtraKeys rejects extra keys.
	proto.SetExpert(tpl, false)
	if err := proto.Validate(tpl, proto.Options{}); err == nil {
		t.Fatal("expected Validate error for extra key when expert is false")
	}
	if err := proto.Validate(tpl, proto.Options{AllowExtraKeys: true}); err != nil {
		t.Fatalf("expected Validate success with AllowExtraKeys=true, got %v", err)
	}

	// ClientFormats URI cannot span multiple lines.
	if err := proto.SetClientFormats(tpl, &proto.ClientFormats{URI: "vless://a\nb"}); err == nil {
		t.Fatal("expected error for multiline URI")
	}
}
