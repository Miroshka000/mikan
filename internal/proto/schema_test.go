package proto

import (
	"slices"
	"testing"
)

func TestSchemaCoversAllRules(t *testing.T) {
	schemas := Schema()
	if len(schemas) != len(rules) {
		t.Fatalf("Schema has %d types, rules has %d", len(schemas), len(rules))
	}
	seen := map[string]bool{}
	for _, s := range schemas {
		if seen[s.Type] {
			t.Fatalf("duplicate schema type %q", s.Type)
		}
		seen[s.Type] = true
		r, ok := rules[s.Type]
		if !ok {
			t.Fatalf("schema type %q missing from rules", s.Type)
		}
		if s.Network != r.network {
			t.Fatalf("%s network %q != %q", s.Type, s.Network, r.network)
		}
		// Every type must build a valid template with fillSecrets=true.
		tpl, err := BuildFromSchema(s.Type, nil, true)
		if err != nil {
			t.Fatalf("BuildFromSchema(%s): %v", s.Type, err)
		}
		if err := Validate(tpl, Options{}); err != nil {
			t.Fatalf("Validate(%s): %v\nYAML:\n%s", s.Type, err, Marshal(tpl))
		}
		// Round-trip extracted fields back into ApplySchemaFields.
		extracted := SchemaFieldsOf(tpl)
		if len(extracted) == 0 && s.Type != "anytls" {
			t.Fatalf("SchemaFieldsOf(%s) returned empty map", s.Type)
		}
		if err := ApplySchemaFields(tpl, extracted, false); err != nil {
			t.Fatalf("ApplySchemaFields(%s): %v", s.Type, err)
		}
		if err := Validate(tpl, Options{}); err != nil {
			t.Fatalf("Validate after round-trip(%s): %v", s.Type, err)
		}
	}
	for k := range rules {
		if !seen[k] {
			t.Fatalf("rule %q missing from Schema()", k)
		}
	}
}

func TestBuildFromSchemaVLESSTransportsAndSecurity(t *testing.T) {
	for _, tr := range []string{"tcp", "xhttp", "ws", "grpc"} {
		for _, sec := range []string{"reality", "tls"} {
			fields := map[string]any{"transport": tr, "security": sec}
			if tr == "tcp" {
				fields["flow"] = "xtls-rprx-vision"
			}
			tpl, err := BuildFromSchema("vless", fields, true)
			if err != nil {
				t.Fatalf("vless %s/%s: %v", tr, sec, err)
			}
			if err := Validate(tpl, Options{}); err != nil {
				t.Fatalf("validate vless %s/%s: %v", tr, sec, err)
			}
			if got := Transport(tpl); got != tr {
				t.Fatalf("Transport = %q, want %q", got, tr)
			}
			if (sec == "tls") != (tpl.Ext().TLS == "node") {
				t.Fatalf("security %s mismatch: ext=%+v", sec, tpl.Ext())
			}
		}
	}
}

func TestApplySchemaPreservesMikanClientSettings(t *testing.T) {
	tpl, err := BuildFromSchema("vless", map[string]any{"transport": "ws", "security": "tls", "ws-path": "/old"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetClientEndpoint(tpl, "cdn.example.com", 443, "cdn.example.com", "cdn.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := ApplySchemaFields(tpl, map[string]any{"transport": "ws", "security": "tls", "ws-path": "/new"}, false); err != nil {
		t.Fatal(err)
	}
	if tpl.str("ws-path") != "/new" {
		t.Fatalf("ws-path = %q, want /new", tpl.str("ws-path"))
	}
	if tpl.Ext().Client.Server != "cdn.example.com" {
		t.Fatalf("client server lost: %+v", tpl.Ext().Client)
	}
}

func TestSudokuEnablePureDownlinkFalseKept(t *testing.T) {
	tpl, err := BuildFromSchema("sudoku", map[string]any{"enable-pure-downlink": false}, true)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := tpl["enable-pure-downlink"].(bool); !ok || v {
		t.Fatalf("expected enable-pure-downlink=false, got %v (%T)", tpl["enable-pure-downlink"], tpl["enable-pure-downlink"])
	}
	// Allowed keys check: no unexpected key
	s, _ := SchemaOf("sudoku")
	keys := make([]string, len(s.Fields))
	for i, f := range s.Fields {
		keys[i] = f.Key
	}
	if !slices.Contains(keys, "enable-pure-downlink") {
		t.Fatal("missing enable-pure-downlink in sudoku schema")
	}
}

// An edit that moves VLESS to WebSocket or gRPC without a path gets one, as a new inbound
// does: without it the template stayed on TCP and the save looked done.
func TestEditToWSOrGRPCGetsAPath(t *testing.T) {
	for _, tr := range []string{"ws", "grpc"} {
		tpl, err := BuildFromSchema("vless", map[string]any{"transport": "tcp", "security": "tls"}, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := ApplySchemaFields(tpl, map[string]any{"transport": tr, "security": "tls"}, false); err != nil {
			t.Fatal(err)
		}
		if got := Transport(tpl); got != tr {
			t.Errorf("%s: transport %q, template %v", tr, got, tpl)
		}
		if err := Validate(tpl, Options{}); err != nil {
			t.Errorf("%s: %v", tr, err)
		}
	}
}
