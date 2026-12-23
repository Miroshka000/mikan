package apps_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/subpage"
	"mikan/internal/proto"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/serve"
)

var update = flag.Bool("update", false, "rewrite the documentation's list of compatible apps")

// appsDoc is the documentation's list of compatible apps, which the site's table of them reads
// (site/src/components/AppsTable.astro).
const appsDoc = "../../../site/src/data/apps.json"

// docList is appsDoc's content.
type docList struct {
	Comment string   `json:"$comment"`
	Apps    []docApp `json:"apps"`
}

// docApp is an app of the list: the catalog's entry, what the panel's code gives it (format to
// happ) and what the app does (apps.Doc).
type docApp struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Family    string   `json:"family"`
	Generic   bool     `json:"generic"`
	Words     []string `json:"words"`
	Prefixes  []string `json:"prefixes"`
	Platforms []string `json:"platforms"` // where the subscription page offers it
	// Format is what the panel answers it with by its User-Agent; FormatOff what it does with the
	// Xray configs for Happ and INCY off, when that is another. Whole are the prefixes of the
	// official sing-box apps that get the whole sing-box config with a core new enough.
	Format    string   `json:"format"`
	FormatOff string   `json:"format_off,omitempty"`
	Whole     []string `json:"whole,omitempty"`
	// Refused: the built-in protection answers it with a notice in place of the servers.
	Refused bool `json:"refused"`
	// Announce is how many lines of the announcement it gets, 0 when it shows none.
	Announce int `json:"announce"`
	// Happ are the headers of Happ's it gets beside the profile.
	Happ []string `json:"happ,omitempty"`
	// Bypass: it offers to keep the apps of the list the panel names out of the VPN.
	Bypass        bool     `json:"bypass,omitempty"`
	Move          bool     `json:"move,omitempty"` // it moves the subscription to the address the panel names (apps.Doc)
	MoveSince     string   `json:"move_since,omitempty"`
	Variant       string   `json:"variant,omitempty"`
	Term          bool     `json:"term"`
	Support       bool     `json:"support"`
	HWID          string   `json:"hwid,omitempty"`
	HWIDSince     string   `json:"hwid_since,omitempty"`
	Brand         string   `json:"brand,omitempty"`
	Features      []string `json:"features,omitempty"`
	Fragment      string   `json:"fragment,omitempty"`
	FragmentSince string   `json:"fragment_since,omitempty"`
	Sources       []string `json:"sources,omitempty"`
}

// The documentation's list of compatible apps is the catalog's: an app added to the catalog, a
// format or a header the panel gives an app another way, or a platform of the subscription page
// changes it, and the site's copy must follow.
func TestAppsDoc(t *testing.T) {
	got := appsDocJSON(t)
	if *update {
		if err := os.WriteFile(appsDoc, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(appsDoc)
	if err != nil {
		t.Fatalf("%v (go test ./internal/sub/apps -run TestAppsDoc -update writes it)", err)
	}
	// A checkout on Windows may turn the file's line ends into CRLF.
	if want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")); !bytes.Equal(got, want) {
		t.Errorf("%s does not follow the catalog: go test ./internal/sub/apps -run TestAppsDoc -update writes it. It should be:\n%s", appsDoc, got)
	}
}

// Docs speak of the catalog's apps, every one in its order, in the words the site knows.
func TestDocsFollowCatalog(t *testing.T) {
	ids := func(n int, id func(int) string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = id(i)
		}
		return out
	}
	catalog := ids(len(apps.Catalog), func(i int) string { return apps.Catalog[i].ID })
	if docs := ids(len(apps.Docs), func(i int) string { return apps.Docs[i].ID }); !slices.Equal(docs, catalog) {
		t.Fatalf("Docs are of %q, the catalog has %q", docs, catalog)
	}
	for _, d := range apps.Docs {
		if !oneOf(d.HWID, apps.HWIDAlways, apps.HWIDDefault, apps.HWIDOptIn, apps.HWIDSetting) || d.HWIDSince != "" && d.HWID == "" {
			t.Errorf("%s: HWID %q since %q", d.ID, d.HWID, d.HWIDSince)
		}
		if !oneOf(d.Brand, apps.BrandMobile, apps.BrandDesktop) {
			t.Errorf("%s: Brand %q", d.ID, d.Brand)
		}
		if !oneOf(d.Fragment, apps.FragmentClash, apps.FragmentOwn, apps.FragmentXray, apps.FragmentSingBox) || d.FragmentSince != "" && d.Fragment == "" {
			t.Errorf("%s: Fragment %q since %q", d.ID, d.Fragment, d.FragmentSince)
		}
		for _, f := range d.Features {
			if !oneOf(f, apps.FeatureGroups, apps.FeatureConn, apps.FeatureFragment, apps.FeatureSections) {
				t.Errorf("%s: a feature the panel does not know: %q", d.ID, f)
			}
		}
		for _, s := range d.Sources {
			if !strings.HasPrefix(s, "https://") {
				t.Errorf("%s: a source that is no https link: %q", d.ID, s)
			}
		}
	}
}

// The notice an app that sends no device ID gets names apps to install instead (apps.HWID): each
// must be one that sends the ID.
func TestHWIDAppsSendTheID(t *testing.T) {
	for _, id := range apps.HWID {
		if i := slices.IndexFunc(apps.Docs, func(d apps.Doc) bool { return d.ID == id }); i < 0 || apps.Docs[i].HWID == "" {
			t.Errorf("the no-device-ID notice sends subscribers to %s, which Docs do not say sends the ID", id)
		}
	}
}

// oneOf says whether v is "" or one of vs.
func oneOf(v string, vs ...string) bool { return v == "" || slices.Contains(vs, v) }

// appsDocJSON is appsDoc as the catalog, the panel's code and Docs make it.
func appsDocJSON(t *testing.T) []byte {
	t.Helper()
	list := docList{Comment: "The documentation's list of compatible apps (subscriptions/compatible-apps). Made by go test ./internal/sub/apps -run TestAppsDoc -update of the catalog and Docs (internal/sub/apps: catalog.go, docs.go), the panel's answers and the subscription page's apps: change those, not this file."}
	shelves := pagePlatforms()
	builtin, err := apps.NewResponder(apps.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	for i, k := range apps.Catalog {
		ua := http.Header{}
		ua.Set("User-Agent", sample(k))
		a := docApp{ID: k.ID, Name: k.Name, Family: string(k.Family), Generic: k.Generic, Words: nonNil(k.Words), Prefixes: nonNil(k.Prefixes),
			Platforms: nonNil(shelves[k.ID]), Format: serve.Resolve(ua, "", apps.Decision{}, true), Refused: builtin.Decide(ua).Responds() == apps.RespondStub}
		if off := serve.Resolve(ua, "", apps.Decision{}, false); off != a.Format {
			a.FormatOff = off
		}
		for _, p := range k.Prefixes {
			if apps.DetectApp(p + newSingBox).RunsSingBoxConfig() {
				a.Whole = append(a.Whole, p)
			}
		}
		answer := answerTo(ua)
		d := apps.Docs[i]
		if d.Announce {
			a.Announce = announceLines(t, answer)
		}
		for _, h := range []string{"routing", "providerid", "hide-settings", "socks-auth-mode", "http-auth-mode"} {
			if answer.Get(h) != "" {
				a.Happ = append(a.Happ, h)
			}
		}
		a.Variant, a.Term, a.Support, a.HWID, a.HWIDSince, a.Brand = d.Variant, d.Term, d.Support, d.HWID, d.HWIDSince, d.Brand
		a.Features, a.Fragment, a.FragmentSince, a.Bypass, a.Sources = d.Features, d.Fragment, d.FragmentSince, d.Bypass, d.Sources
		a.Move, a.MoveSince = d.Move, d.MoveSince
		list.Apps = append(list.Apps, a)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(list); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// newSingBox follows a User-Agent of the official sing-box apps with a core newer than every
// one the panel tells apart.
const newSingBox = " (sing-box 99.0.0)"

// sample is a User-Agent of the catalog's entry k: its first word or prefix, which alone names
// the entry (TestEveryWordAgreesWithDetectApp).
func sample(k apps.Known) string {
	return slices.Concat(k.Words, k.Prefixes)[0] + "/1.0"
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// pagePlatforms are the platforms the subscription page offers each built-in app on, by app.
func pagePlatforms() map[string][]string {
	c := subpage.Presets()
	out := map[string][]string{}
	for _, shelf := range []struct {
		platform string
		apps     []subpage.CatalogApp
	}{{"ios", c.IOS}, {"android", c.Android}, {"windows", c.Windows}, {"macos", c.MacOS}, {"linux", c.Linux}} {
		for _, a := range shelf.apps {
			out[a.ID] = append(out[a.ID], shelf.platform)
		}
	}
	return out
}

// answerTo is the headers of the panel's answer to a fetch with the headers h, of a subscription
// with every header an app gets by its User-Agent alone: an announcement of more lines than any
// app takes, and Happ's routing and provider. No server goes out, so the answer is the notice in
// place of the servers, after those headers are set.
func answerTo(h http.Header) http.Header {
	r := httptest.NewRequest(http.MethodGet, "/token", nil)
	r.Header = h.Clone()
	w := httptest.NewRecorder()
	serve.New(answerSource{}, time.Now, func(*http.Request) string { return "" }).Serve(w, r, "token")
	return w.Header()
}

// announceLines is how many lines of the announcement the answer h carries.
func announceLines(t *testing.T, h http.Header) int {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(h.Get("Announce"), "base64:"))
	if err != nil || len(raw) == 0 {
		t.Fatalf("Announce %q: %v", h.Get("Announce"), err)
	}
	return strings.Count(string(raw), "\n") + 1
}

type answerSource struct{}

func (answerSource) Subscription(context.Context, string) (serve.Subscription, error) {
	return answerSub{}, nil
}

// answerSub is a subscription with no servers, of the config answerTo describes. A method serve
// asks of a subscription later than these is the embedded nil one's: the list's test still
// builds, and fails on the first call to it.
type answerSub struct{ serve.Subscription }

func (answerSub) Config() serve.Config {
	return serve.Config{Announce: "1\n2\n3\n4\n5\n6\n7\n8\n9", Happ: serve.Happ{Routing: "happ://routing/off", ProviderID: "provider", HideSettings: true}}
}

func (answerSub) User(context.Context) (serve.User, error) {
	return serve.User{Token: "token", State: serve.StateActive}, nil
}

func (answerSub) Bound(context.Context) (int64, error)                   { return 0, nil }
func (answerSub) Bot(context.Context) string                             { return "" }
func (answerSub) Keys(context.Context, serve.Device) (proto.Slot, error) { return proto.Slot{}, nil }
func (answerSub) Inbounds(context.Context) ([]model.Inbound, error)      { return nil, nil }
func (answerSub) Fetched(context.Context, string)                        {}
func (answerSub) Groups(context.Context) (serve.AppGroups, error)        { return serve.AppGroups{}, nil }
func (answerSub) Record(context.Context, serve.LogEntry)                 {}
