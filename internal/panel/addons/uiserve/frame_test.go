package uiserve

import (
	"context"
	"encoding/json"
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
	}
	if _, err := w.pages.FrameURL(context.Background(), testIID, "", "203.0.113.7"); err == nil {
		t.Error("an address of no bundle")
	}
}

// The address on the fallback path is the panel's own, another installation's, bundle's and
// panel's is another, and it is the same after a restart: what the browser keeps of the files
// stays of use. One key serves them all, made once and never read again.
func TestFallbackAddressIsThePanelsOwn(t *testing.T) {
	w := newWorld(t)
	first := w.file("index.html")
	if again := w.file("index.html"); again != first || w.keys.asked != 1 {
		t.Errorf("the second address is %s, not %s; the key asked for %d times", again, first, w.keys.asked)
	}
	w.pages = w.restart()
	if after := w.file("index.html"); after != first {
		t.Errorf("after a restart: %s, not %s", after, first)
	}
	k := func(address string) string { return strings.Split(address, "/")[2] }
	seen := map[string]string{k(first): "subs"}
	for name, address := range map[string]string{
		"another installation": w.frameURL("shop", testBundle, ""),
		"another bundle":       w.frameURL(testIID, "sha256:"+strings.Repeat("7b", 32), ""),
		"another panel":        newWorld(t).file("index.html"),
	} {
		if of := seen[k(address)]; of != "" {
			t.Errorf("%s has the mark of %s", name, of)
		}
		seen[k(address)] = name
	}
}

// A panel started anew knows the addresses it made before, whichever request comes first, and
// requests that come at once agree on one key.
func TestFallbackKeyOutlivesTheProcess(t *testing.T) {
	w := newWorld(t)
	address := w.file("index.html")
	w.pages = w.restart()
	w.panel.SetAddonPages(w.pages)
	if got := w.get(address, "iframe"); got.Code != http.StatusOK {
		t.Errorf("the address of before the restart: %d", got.Code)
	}
	fresh := newWorld(t)
	addresses := make([]string, 8)
	var wg sync.WaitGroup
	for i := range addresses {
		wg.Go(func() { addresses[i], _ = fresh.pages.FrameURL(context.Background(), testIID, testBundle, "") })
	}
	wg.Wait()
	for _, address := range addresses {
		if address != addresses[0] || address == "" {
			t.Fatalf("addresses made at once: %v", addresses)
		}
	}
}

// Without the key no address is made and none is known: the failure is the panel's to log, a
// stranger's request at the path meets an unknown one. A key too short to hide behind is no key.
func TestFallbackWithoutTheKey(t *testing.T) {
	w := newWorld(t)
	address := w.file("index.html")
	short, err := json.Marshal("short")
	if err != nil {
		t.Fatal(err)
	}
	for name, keys := range map[string]*fakeKeys{
		"the settings fail": {err: errors.New("connection refused")},
		"a short key":       {value: string(short)},
		"no JSON":           {value: "x"},
	} {
		w.keys = keys
		w.log.Reset()
		w.pages = w.restart()
		w.panel.SetAddonPages(w.pages)
		if url, err := w.pages.FrameURL(context.Background(), testIID, testBundle, ""); err == nil {
			t.Errorf("%s: address %s", name, url)
		}
		w.unknown(name, w.get(address, "iframe"))
		if w.log.Len() == 0 {
			t.Errorf("%s: nothing logged", name)
		}
	}
	// What has not the form of an address asks for no key.
	w.keys = &fakeKeys{}
	w.pages = w.restart()
	w.panel.SetAddonPages(w.pages)
	for _, path := range []string{"/", "/_a/", "/_a/x", "/_a/x/subs/index.html", "/_a/x/subs/hash/index.html", "/_a/x/UP/" + strings.Repeat("0", 64) + "/index.html"} {
		w.get(path, "iframe")
	}
	if w.keys.asked != 0 {
		t.Errorf("the key asked for %d times", w.keys.asked)
	}
}
