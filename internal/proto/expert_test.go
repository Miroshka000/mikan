package proto_test

import (
	"testing"

	"mikan/internal/proto"
)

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
