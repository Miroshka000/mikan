package tlscert

import (
	"crypto/tls"
	"testing"
)

// A panel with a domain serves the addons' domain its own certificate once it has one; until
// then the panel's only when that is valid for the name as well (a wildcard), else none. Any
// other name still gets nothing, and the panel's and the subscriptions' names keep theirs.
func TestStrictSNIServesTheAddonsDomain(t *testing.T) {
	b, panel, _ := strictPanel(t)
	b.Addons = &Holder{}
	b.SetAddonsName(" Addons.Example.com. ")
	if b.AddonsName() != "addons.example.com" {
		t.Fatalf("the addons' domain is kept as SNI names come: %q", b.AddonsName())
	}
	if served(t, b, "addons.example.com", outside) != nil {
		t.Fatal("the addons' domain without a certificate gets the panel's, which names another domain")
	}
	addons := selfSignedFor(t, "addons.example.com")
	b.Addons.Set(addons)
	if served(t, b, "ADDONS.example.com.", outside) != addons {
		t.Fatal("the addons' domain gets its own certificate")
	}
	if served(t, b, "panel.example.com", outside) != panel {
		t.Fatal("the panel's domain keeps its certificate")
	}
	sub := selfSignedFor(t, "sub.example.com")
	b.Sub.Set(sub)
	if served(t, b, "sub.example.com", outside) != sub {
		t.Fatal("the subscription domain keeps its certificate")
	}
	for _, name := range []string{"", "evil.example", "203.0.113.8", "pages.example.com", "example.com"} {
		if served(t, b, name, outside) != nil {
			t.Errorf("%q: a stranger gets a certificate", name)
		}
	}
	b.SetAddonsName("")
	if served(t, b, "addons.example.com", outside) != nil {
		t.Fatal("the addons' domain gone: its name gets nothing")
	}
}

// Until the addons' domain has a certificate, a wildcard of the panel's covers it.
func TestStrictSNIAddonsDomainOnAWildcard(t *testing.T) {
	b, _, _ := strictPanel(t)
	wildcard := selfSignedFor(t, "*.example.com")
	b.Panel.Set(wildcard)
	b.SetAddonsName("addons.example.com")
	if served(t, b, "addons.example.com", outside) != wildcard {
		t.Fatal("a wildcard of the panel's covers the addons' domain")
	}
}

// A panel at its address serves the addons' domain its own certificate once it has one and
// the panel's before, as it does the subscription domain.
func TestBySNIAddonsDomain(t *testing.T) {
	panel, addons := selfSignedFor(t, "203.0.113.7"), selfSignedFor(t, "addons.example.com")
	b := &BySNI{Panel: &Holder{}, Sub: &Holder{}, Addons: &Holder{}}
	b.Panel.Set(panel)
	get := func(name string) *tls.Certificate {
		t.Helper()
		c, err := b.Get(&tls.ClientHelloInfo{ServerName: name})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	b.SetAddonsName("addons.example.com")
	if get("addons.example.com") != panel {
		t.Fatal("the domain without a certificate of its own gets the panel's")
	}
	b.Addons.Set(addons)
	if get("Addons.Example.com.") != addons || get("") != panel || get("other.example.com") != panel {
		t.Fatal("certificates by name")
	}
	b.SetAddonsName("")
	if get("addons.example.com") != panel {
		t.Fatal("no addons' domain: the panel's for everyone")
	}
}

// A domain moved without its certificate made ready (saved without waiting, or written to the
// database) keeps the certificate of the name before in its holder until its manager settles:
// that one is never served to the new name, which it would not do for and which would learn the
// old name from it. The new name gets a wildcard of the panel's that covers it, else none, as
// before it had a certificate at all; at a panel without a domain, the panel's.
func TestAMovedDomainGetsNoCertificateOfTheNameBefore(t *testing.T) {
	b, panel, _ := strictPanel(t)
	b.Addons = &Holder{}
	b.Addons.Set(selfSignedFor(t, "a.example.com"))
	b.SetAddonsName("b.example.com")
	if c := served(t, b, "b.example.com", outside); c != nil {
		t.Fatalf("the addons' domain moved: served %v", c.Leaf.DNSNames)
	}
	b.Sub.Set(selfSignedFor(t, "old-sub.example.com"))
	if c := served(t, b, "sub.example.com", outside); c != nil {
		t.Fatalf("the subscription domain moved: served %v", c.Leaf.DNSNames)
	}
	wildcard := selfSignedFor(t, "*.example.com")
	b.Panel.Set(wildcard)
	if served(t, b, "b.example.com", outside) != wildcard || served(t, b, "sub.example.com", outside) != wildcard {
		t.Fatal("a wildcard of the panel's covers the new names")
	}
	b.Panel.Set(panel)
	b.SetPanelName("")
	if served(t, b, "b.example.com", outside) != panel || served(t, b, "sub.example.com", outside) != panel {
		t.Fatal("a panel without a domain serves its own certificate to the new names")
	}
	b.Addons.Set(selfSignedFor(t, "b.example.com"))
	if c := served(t, b, "B.example.com.", outside); c == nil || c.Leaf.DNSNames[0] != "b.example.com" {
		t.Fatal("the new name's own certificate, once it has one")
	}
}

// IsAddons tells the requests to the addons' domain, whatever the case and the final dot.
func TestIsAddons(t *testing.T) {
	b := &BySNI{Panel: &Holder{}, Sub: &Holder{}}
	if b.IsAddons("") || b.IsAddons("addons.example.com") {
		t.Fatal("no addons' domain: no host is it")
	}
	b.SetAddonsName("addons.example.com")
	for host, want := range map[string]bool{"addons.example.com": true, "ADDONS.example.com.": true, "": false, "panel.example.com": false, "x.addons.example.com": false} {
		if got := b.IsAddons(host); got != want {
			t.Errorf("%q: %v, want %v", host, got, want)
		}
	}
}
