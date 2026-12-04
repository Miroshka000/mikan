package domain

import (
	"context"
	"crypto/x509"
	"errors"
	"testing"
	"time"

	"mikan/internal/nodetls"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/proto"
)

func TestValidNodeMode(t *testing.T) {
	for _, m := range []string{NodeModeAuto, NodeModeManual, NodeModeExpert} {
		if !ValidNodeMode(m) {
			t.Errorf("expected ValidNodeMode(%q) == true", m)
		}
	}
	for _, m := range []string{"", "auto ", "custom", "wizard"} {
		if ValidNodeMode(m) {
			t.Errorf("expected ValidNodeMode(%q) == false", m)
		}
	}
}

func TestSeedSkipsDefaultsInManualMode(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, mode := range []string{NodeModeManual, NodeModeExpert} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			st, err := storetest.Open(ctx, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if err := settings.Set(ctx, settings.New(st.Q), settings.KeyDefaultNodeMode, mode); err != nil {
				t.Fatal(err)
			}
			if err := Seed(ctx, st, now); err != nil {
				t.Fatal(err)
			}
			n, err := st.Q.GetNode(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			if n.Mode != mode {
				t.Fatalf("node 1 mode = %q, want %q", n.Mode, mode)
			}
			ins, err := st.Q.ListNodeInbounds(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(ins) != 0 {
				t.Fatalf("expected 0 default inbounds in %s mode, got %d", mode, len(ins))
			}
		})
	}
}

func TestAddNodeAndSwitchModes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, now)

	if _, _, err := AddNode(ctx, st, panel, NodeInput{Name: "Bad", Host: "198.51.100.10", Mode: "unknown"}, now); !errors.Is(err, ErrBadNodeMode) {
		t.Fatalf("AddNode bad mode: got %v, want ErrBadNodeMode", err)
	}

	node, _, err := AddNode(ctx, st, panel, NodeInput{Name: "ManualNode", Host: "198.51.100.11", Mode: NodeModeManual}, now)
	if err != nil {
		t.Fatal(err)
	}
	if node.Mode != NodeModeManual {
		t.Fatalf("new node mode = %q, want %q", node.Mode, NodeModeManual)
	}
	ins, err := st.Q.ListNodeInbounds(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ins) != 0 {
		t.Fatalf("expected 0 inbounds for manual node, got %d", len(ins))
	}
	if missing := MissingDefaultPresets(ins); len(missing) != len(MissingDefaultPresets(nil)) {
		t.Fatalf("MissingDefaultPresets = %v, want all %d defaults", missing, len(MissingDefaultPresets(nil)))
	}

	// Switch to auto and seed missing defaults.
	updated, err := UpdateNode(ctx, st, node.ID, NodePatch{Mode: ptr(NodeModeAuto)}, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if updated.Mode != NodeModeAuto {
		t.Fatalf("updated mode = %q, want auto", updated.Mode)
	}
	created, err := s.SeedDefaults(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != len(MissingDefaultPresets(nil)) {
		t.Fatalf("SeedDefaults created %d, want %d", len(created), len(MissingDefaultPresets(nil)))
	}
	again, err := s.SeedDefaults(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("second SeedDefaults created %d, want 0", len(again))
	}

	// Custom inbound should survive ClearDefaultInbounds.
	custom, err := s.Create(ctx, NewInbound{NodeID: node.ID, Type: "anytls", DisplayName: "KeepMe"})
	if err != nil {
		t.Fatal(err)
	}
	removed, err := s.ClearDefaultInbounds(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if removed != len(MissingDefaultPresets(nil)) {
		t.Fatalf("ClearDefaultInbounds removed %d, want %d", removed, len(MissingDefaultPresets(nil)))
	}
	left, err := st.Q.ListNodeInbounds(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].ID != custom.ID {
		t.Fatalf("expected only custom inbound left, got %+v", left)
	}
}

func TestCreateAndUpdateInboundFromSchema(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	_, s := inbounds(t, &now, nil)
	ctx := context.Background()

	created, err := s.Create(ctx, NewInbound{
		NodeID:      1,
		Type:        "shadowquic",
		DisplayName: "SQ Custom",
		Fields: map[string]any{
			"up":   "50 Mbps",
			"alpn": []string{"h3"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.DisplayName != "SQ Custom" || ProxyName(created) != "SQ Custom" {
		t.Fatalf("display name = %q (%q), want SQ Custom", created.DisplayName, ProxyName(created))
	}
	tpl, err := proto.Parse(created.Config)
	if err != nil {
		t.Fatal(err)
	}
	fields := proto.SchemaFieldsOf(tpl)
	if fields["up"] != "50 Mbps" {
		t.Fatalf("up = %v, want 50 Mbps", fields["up"])
	}

	_, after, err := s.Update(ctx, created.ID, InboundPatch{
		SchemaFields: map[string]any{
			"down": "120 Mbps",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tplAfter, err := proto.Parse(after.Config)
	if err != nil {
		t.Fatal(err)
	}
	afterFields := proto.SchemaFieldsOf(tplAfter)
	if afterFields["up"] != "50 Mbps" || afterFields["down"] != "120 Mbps" {
		t.Fatalf("after fields = %+v", afterFields)
	}
}

func TestExpertCertFormatsAndNodeProfiles(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, now)
	pair, err := nodetls.Generate("custom.example.com", x509.ExtKeyUsageServerAuth, now)
	if err != nil {
		t.Fatal(err)
	}

	// Custom cert on non-expert node is rejected.
	if _, err := s.Create(ctx, NewInbound{NodeID: 1, Type: "anytls", CertPEM: pair.CertPEM, KeyPEM: pair.KeyPEM}); err == nil {
		t.Fatal("expected error for custom cert on auto node")
	}

	// Expert node accepts custom cert + raw client_formats + extra listener key.
	exp, _, err := AddNode(ctx, st, panel, NodeInput{Name: "Exp", Host: "198.51.100.40", Mode: NodeModeExpert}, now)
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.Create(ctx, NewInbound{
		NodeID:        exp.ID,
		Type:          "anytls",
		DisplayName:   "ExpertAny",
		CertPEM:       pair.CertPEM,
		KeyPEM:        pair.KeyPEM,
		ClientFormats: &proto.ClientFormats{Clash: map[string]any{"tfo": true}, URI: "anytls://{password}@{server}:{port}#{name}"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.CertPem == "" || created.KeyPem == "" {
		t.Fatal("expected custom cert/key saved on inbound")
	}

	// Apply node profile across target nodes.
	items, err := EncodeProfileItems([]ProfileItem{
		{Type: "shadowquic", DisplayName: "ProfSQ", Fields: map[string]any{"up": "40 Mbps"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	prof, err := st.Q.CreateNodeProfile(ctx, db.CreateNodeProfileParams{
		Name:      "Default Bundle",
		Items:     items,
		CreatedAt: now.Unix(),
		UpdatedAt: now.Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ApplyNodeProfile(ctx, st, s, prof.ID, []int64{1, exp.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Created != 1 || res[1].Created != 1 {
		t.Fatalf("unexpected apply results: %+v", res)
	}
}
