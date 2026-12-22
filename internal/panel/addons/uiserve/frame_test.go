package uiserve

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// The admin panel frames the pages on the addons' domain while it is open at the panel's own
// domain and the addons' has a certificate browsers trust (§8.6), on the port the panel has
// for it; at the panel's IP address, at a former name, or without such a domain it frames them
// on the fallback path.
func TestFrameURLFollowsTheAdminsHost(t *testing.T) {
	w := newWorld(t)
	hash := strings.TrimPrefix(testBundle, "sha256:")
	fallback := regexp.MustCompile(`^/_a/[A-Za-z0-9_-]{43}/subs/` + hash + `/index\.html$`)
	for _, c := range []struct{ name, addons, panel, host, want string }{
		{"no addons' domain", "", "panel.example.com", "panel.example.com:2053", ""},
		{"a panel at its address alone", "addons.example.com", "", "203.0.113.7:2053", ""},
		{"a panel at its address alone, no host", "addons.example.com", "", "", ""},
		{"at the panel's domain", "addons.example.com", "panel.example.com", "panel.example.com:2053", "https://addons.example.com:2053"},
		{"on the port of https", "addons.example.com", "panel.example.com", "panel.example.com", "https://addons.example.com"},
		{"the domain spelled otherwise", "addons.example.com", "panel.example.com", "Panel.Example.com.:8443", "https://addons.example.com:8443"},
		{"at the panel's IP address", "addons.example.com", "panel.example.com", "203.0.113.7:2053", ""},
		{"at its IPv6 address", "addons.example.com", "panel.example.com", "[2001:db8::7]:2053", ""},
		{"at a former name", "addons.example.com", "panel.example.com", "old.example.com:2053", ""},
		{"at the addons' domain", "addons.example.com", "panel.example.com", "addons.example.com:2053", ""},
		{"a port that is none", "addons.example.com", "panel.example.com", "panel.example.com:1/x", ""},
	} {
		w.origins.addons, w.origins.panel = c.addons, c.panel
		got := w.frameURL(testIID, testBundle, c.host)
		if c.want == "" && !fallback.MatchString(got) || c.want != "" && got != c.want+"/ui/subs/"+hash+"/index.html" {
			t.Errorf("%s: %s", c.name, got)
		}
		// What the settings tell holds for an admin panel at the panel's domain, wherever this one is.
		if ready := c.addons != "" && c.panel != ""; w.pages.OnDomain() != ready {
			t.Errorf("%s: the pages are on the addons' domain: %v", c.name, !ready)
		}
	}
	if _, err := w.pages.FrameURL(context.Background(), testIID, "", "203.0.113.7"); err == nil {
		t.Error("an address of no bundle")
	}
}

// The address on the fallback path is the panel's own, another installation's, bundle's and
// panel's is another, and it is the same after a restart: what the browser keeps of the files
// stays of use. One key serves them all, read once.
func TestFallbackAddressIsThePanelsOwn(t *testing.T) {
	w := newWorld(t)
	first := w.file("index.html")
	if again := w.file("index.html"); again != first || w.secrets.asked.Load() != 1 {
		t.Errorf("the second address is %s, not %s; the key asked for %d times", again, first, w.secrets.asked.Load())
	}
	w.pages = w.restart()
	if after := w.file("index.html"); after != first {
		t.Errorf("after a restart: %s, not %s", after, first)
	}
	k := func(address string) string { return strings.Split(address, "/")[2] }
	other := newWorld(t)
	other.secrets.value = strings.Repeat("o", 52)
	seen := map[string]string{k(first): "subs"}
	for name, address := range map[string]string{
		"another installation": w.frameURL("shop", testBundle, ""),
		"another bundle":       w.frameURL(testIID, "sha256:"+strings.Repeat("7b", 32), ""),
		"another panel":        other.file("index.html"),
	} {
		if of := seen[k(address)]; of != "" {
			t.Errorf("%s has the mark of %s", name, of)
		}
		seen[k(address)] = name
	}
}

// A panel started anew knows the addresses it made before, whichever request comes first,
// several at once included.
func TestFallbackKeyOutlivesTheProcess(t *testing.T) {
	w := newWorld(t)
	address := w.file("index.html")
	w.pages = w.restart()
	w.panel.SetAddonPages(w.pages)
	if got := w.get(address, "iframe"); got.Code != http.StatusOK {
		t.Errorf("the address of before the restart: %d", got.Code)
	}
	fresh := w.restart()
	addresses := make([]string, 8)
	var wg sync.WaitGroup
	for i := range addresses {
		wg.Go(func() { addresses[i], _ = fresh.FrameURL(context.Background(), testIID, testBundle, "") })
	}
	wg.Wait()
	for _, made := range addresses {
		if made != address {
			t.Fatalf("addresses made at once: %v, want %s", addresses, address)
		}
	}
}

// Without the key no address is made and none is known: the failure is the panel's to log, a
// stranger's request at the path meets an unknown one, and the key is asked for again.
func TestFallbackWithoutTheKey(t *testing.T) {
	w := newWorld(t)
	address := w.file("index.html")
	w.secrets.err = errors.New("connection refused")
	w.pages = w.restart()
	w.panel.SetAddonPages(w.pages)
	if url, err := w.pages.FrameURL(context.Background(), testIID, testBundle, ""); !errors.Is(err, w.secrets.err) {
		t.Errorf("address %q, %v", url, err)
	}
	w.unknown("an address of the panel's", w.get(address, "iframe"))
	if !strings.Contains(w.log.String(), "connection refused") {
		t.Errorf("logged: %q", w.log.String())
	}
	w.secrets.err = nil
	if got := w.get(address, "iframe"); got.Code != http.StatusOK {
		t.Errorf("once the key is read: %d", got.Code)
	}
	// What has not the form of an address asks for no key.
	w.secrets.asked.Store(0)
	w.pages = w.restart()
	w.panel.SetAddonPages(w.pages)
	for _, path := range []string{"/", "/_a/", "/_a/x", "/_a/x/subs/index.html", "/_a/x/subs/hash/index.html", "/_a/x/UP/" + strings.Repeat("0", 64) + "/index.html"} {
		w.get(path, "iframe")
	}
	if asked := w.secrets.asked.Load(); asked != 0 {
		t.Errorf("the key asked for %d times", asked)
	}
}
