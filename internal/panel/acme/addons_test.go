package acme

import (
	"crypto/tls"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"mikan/internal/acmechallenge"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tlscert"
)

// The addons' domain has a certificate of its own, as the subscription domain has: none
// while the domain is unset, the admin's own one for that domain only, kept apart from the
// panel's and the subscription domain's in tls/addons, made ready ahead of a change (Stage)
// and dropped when the domain goes.
func TestAddonsDomainCertificate(t *testing.T) {
	ctx := t.Context()
	t.Setenv("MIKAN_ACME_DIRECTORY", "http://127.0.0.1:1/directory") // the CA is unreachable here
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	set := settings.New(st.Q)
	for key, value := range map[string]string{settings.KeyDomain: "vpn.example.com", settings.KeySubDomain: "sub.example.com"} {
		if err := settings.Set(ctx, set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	log := slog.New(slog.DiscardHandler)
	holder := &tlscert.Holder{}
	m := NewExtra(dir, AddonsDomain, holder, set, acmechallenge.New("127.0.0.1:0"), log, time.Now)
	m.Load(ctx)
	if s := m.Status(); s.Kind != "off" {
		t.Fatalf("no domain: %+v", s)
	}
	if _, err := holder.Get(&tls.ClientHelloInfo{}); err == nil {
		t.Fatal("a certificate without a domain")
	}

	if err := settings.Set(ctx, set, settings.KeyAddonsDomain, "addons.example.com"); err != nil {
		t.Fatal(err)
	}
	if id, err := m.identifier(ctx); err != nil || id != "addons.example.com" {
		t.Fatalf("the name ordered for: %q %v", id, err)
	}
	subCert, subKey := ownCert(t, "sub.example.com", time.Now().Add(90*24*time.Hour))
	if err := m.SetCustom(ctx, subCert, subKey); !errors.Is(err, tlscert.ErrWrongHost) {
		t.Fatalf("the subscription domain's certificate for the addons' domain: %v", err)
	}
	certPEM, keyPEM := ownCert(t, "addons.example.com", time.Now().Add(90*24*time.Hour))
	if err := m.SetCustom(ctx, certPEM, keyPEM); err != nil {
		t.Fatal(err)
	}
	c, err := holder.Get(&tls.ClientHelloInfo{})
	if err != nil || c.Leaf.DNSNames[0] != "addons.example.com" || m.Status().Kind != "custom" {
		t.Fatalf("own certificate: %v %+v", err, m.Status())
	}
	if !tlscert.HasCustom(filepath.Join(dir, "tls", "addons", "custom")) {
		t.Fatal("the own certificate is not kept in tls/addons")
	}
	// The panel's and the subscription domain's stores are untouched.
	panel := New(dir, &tlscert.Holder{}, nil, set, log, time.Now)
	panel.Load(ctx)
	sub := NewExtra(dir, SubDomain, &tlscert.Holder{}, set, acmechallenge.New("127.0.0.1:0"), log, time.Now)
	sub.Load(ctx)
	if panel.Status().Kind == "custom" || sub.Status().Kind == "custom" {
		t.Fatalf("the addons' certificate leaked: panel %+v, subscriptions %+v", panel.Status(), sub.Status())
	}
	// A name the own certificate covers needs no order before the change.
	if s := m.Stage(ctx, "addons.example.com", time.Second); !s.OK {
		t.Fatalf("staged with the own certificate: %+v", s)
	}

	// The panel's own name is no addons' domain: nothing is ordered for it here, its
	// certificate is the panel's.
	if err := settings.Set(ctx, set, settings.KeyAddonsDomain, "VPN.example.com"); err != nil {
		t.Fatal(err)
	}
	if id, err := m.identifier(ctx); err != nil || id != "" {
		t.Fatalf("the panel's domain ordered for as the addons': %q %v", id, err)
	}

	if err := settings.Set(ctx, set, settings.KeyAddonsDomain, ""); err != nil {
		t.Fatal(err)
	}
	m.Load(ctx)
	if _, err := holder.Get(&tls.ClientHelloInfo{}); err == nil || m.Status().Kind != "off" {
		t.Fatalf("the domain removed: %+v", m.Status())
	}
}
