package apps

import (
	"net/http"
	"strings"
	"testing"

	"mikan/internal/proto"
)

// X-Mikan-App names one of mikan's own apps and its version, in any case and with spaces around;
// anything else is no own app.
func TestParseOwn(t *testing.T) {
	longest := "1" + strings.Repeat("0", 31) // 32 letters
	for v, want := range map[string]Own{
		"mikan/1.5.0":         {ID: "mikan", Version: "1.5.0"},
		"kabosu/0.3.0":        {ID: "kabosu", Version: "0.3.0"},
		"Kabosu/0.3.0-Beta.1": {ID: "kabosu", Version: "0.3.0-beta.1"},
		"  MIKAN/1.5.0+B7\t":  {ID: "mikan", Version: "1.5.0+b7"},
		"mikan/2":             {ID: "mikan", Version: "2"},
		"kabosu/" + longest:   {ID: "kabosu", Version: longest},
	} {
		if got, ok := ParseOwn(v); !ok || got != want {
			t.Errorf("%q: %+v %v, want %+v", v, got, ok, want)
		}
	}
	for _, v := range []string{
		"", "mikan", "mikan/", "/1.5.0", "mikan/v1", "mikan/v1.5.0", "mikan/.1", "mikan/-1",
		"happ/1.5.0", "mikanx/1.5.0", "mihomo/1.19.32", "kabosu/" + longest + "0",
		"mikan/1.5.0 kabosu/0.3.0", "mikan/1.5.0 (android)", "mikan /1.5.0", "mikan/1.5 0", "mikan/1.5.0;", "mikan/1_5", "mikan\\1.5.0",
	} {
		if got, ok := ParseOwn(v); ok {
			t.Errorf("%q is no own app: %+v", v, got)
		}
	}
	if s := (Own{ID: "mikan", Version: "1.5.0"}).String(); s != "mikan/1.5.0" {
		t.Errorf("String: %q", s)
	}
}

// A build of mikan's own apps that sends X-Mikan-App runs Citrus: its core counts as 1.19.32
// at least whatever its User-Agent says, so Kabosu ("kabosu://", no core) and MikanApp with a
// bare "mihomo Mikan/x" get Gecko, XHTTP uploading with GET and the types only a known core
// gets. Without the header, with a value that is no own app's, or for an app of another
// family, the User-Agent alone decides, as before; a newer core it names stays.
func TestDetectRequestOwnApp(t *testing.T) {
	citrus := Version{1, 19, 32}
	for _, c := range []struct {
		ua, own, os string
		want        App
	}{
		{"kabosu://", "kabosu/0.3.0", "", App{Family: FamilyMihomo, Core: citrus}},
		{"mihomo Mikan/1.5.0", "mikan/1.5.0", "", App{Family: FamilyMihomo, Core: citrus}},
		{"mihomo/1.19.20 Mikan/1.5.0", "mikan/1.5.0", "", App{Family: FamilyMihomo, Core: citrus}},
		{"mihomo/1.19.34 Mikan/1.5.0", "mikan/1.5.0", "", App{Family: FamilyMihomo, Core: Version{1, 19, 34}}},
		{"mihomo/1.19.32 Kabosu/0.3.0", "MIKAN/1.5.0 ", "", App{Family: FamilyMihomo, Core: citrus}},
		// The word in the User-Agent's features counts too (TestDetectRequestFragment).
		{"mihomo Mikan/1.5.0 (fragment)", "mikan/1.5.0", "", App{Family: FamilyMihomo, Core: citrus, Fragment: true}},

		{"kabosu://", "", "", App{Family: FamilyMihomo}},
		{"mihomo Mikan/1.5.0", "", "", App{Family: FamilyMihomo}},
		{"mihomo Mikan/1.5.0", "happ/1.0.0", "", App{Family: FamilyMihomo}},
		{"mihomo Mikan/1.5.0", "mikan", "", App{Family: FamilyMihomo}},
		{"mihomo/1.19.20 Mikan/1.5.0", "", "", App{Family: FamilyMihomo, Core: Version{1, 19, 20}}},
		{"Happ/4.7.0", "mikan/1.5.0", "Android", App{Family: FamilyXray, Core: Version{26, 9, 9}}},
		{"SFA (sing-box 1.14.2; language en_US)", "kabosu/0.3.0", "", App{Family: FamilySingBox, Core: Version{1, 14, 2}, Whole: true}},
		{"Stash/2.8.0", "kabosu/0.3.0", "", App{Family: FamilyStash}},
	} {
		h := http.Header{}
		h.Set("User-Agent", c.ua)
		if c.own != "" {
			h.Set(OwnHeader, c.own)
		}
		if c.os != "" {
			h.Set("X-Device-Os", c.os)
		}
		if got := DetectRequest(h); got != c.want {
			t.Errorf("%q with %q: %+v, want %+v", c.ua, c.own, got, c.want)
		}
	}

	own := http.Header{}
	own.Set("User-Agent", "kabosu://")
	own.Set(OwnHeader, "kabosu/0.3.0")
	app, stock := DetectRequest(own), DetectApp("kabosu://")
	for _, n := range []proto.Needs{
		{Type: "hysteria2", Gecko: true}, {Type: "vless", Transport: "xhttp", GetUplink: true}, {Type: "vless", Transport: "xhttp", Encryption: true},
		{Type: "sudoku"}, {Type: "mieru"}, {Type: "trusttunnel"}, {Type: "shadowquic"},
	} {
		if !app.Supports(n) {
			t.Errorf("Kabosu with the header must get %+v", n)
		}
	}
	for _, n := range []proto.Needs{{Type: "hysteria2", Gecko: true}, {Type: "vless", Transport: "xhttp", GetUplink: true}, {Type: "sudoku"}} {
		if stock.Supports(n) {
			t.Errorf("Kabosu without the header names no core: %+v is not for it", n)
		}
	}
}

// X-Mikan-Features is a comma-separated list: case and spaces do not matter, and the header
// may be repeated.
func TestWantsFeature(t *testing.T) {
	for _, c := range []struct {
		values []string
		want   bool
	}{
		{nil, false},
		{[]string{"groups"}, true},
		{[]string{"Groups"}, true},
		{[]string{"news, groups"}, true},
		{[]string{"news", " groups "}, true},
		{[]string{"groupsx"}, false},
		{[]string{"news"}, false},
	} {
		h := http.Header{}
		for _, v := range c.values {
			h.Add(FeaturesHeader, v)
		}
		if got := WantsFeature(h, "groups"); got != c.want {
			t.Errorf("%q: got %v, want %v", c.values, got, c.want)
		}
	}
}

// Neither Kabosu nor MikanApp tells its Citrus release in the User-Agent: a build whose Citrus
// takes fragment-opts lists "fragment" in X-Mikan-Features and gets the TLS hello split. The
// word counts only with X-Mikan-App and for the mihomo family.
func TestDetectRequestFragment(t *testing.T) {
	for _, c := range []struct {
		ua, own, features string
		want              bool
	}{
		{"kabosu://", "kabosu/0.3.0", "groups, conn, fragment", true},
		{"mihomo Mikan/1.5.0", "mikan/1.5.0", " Fragment ", true},
		{"mihomo/1.19.34 Mikan/1.5.0", "mikan/1.5.0", "groups, conn, fragment", true},
		{"kabosu://", "kabosu/0.3.0", "groups, conn", false},
		{"mihomo Mikan/1.5.0", "mikan/1.5.0", "fragments", false},
		{"mihomo Mikan/1.5.0", "", "fragment", false},
		{"mihomo Mikan/1.5.0", "happ/1.0.0", "fragment", false},
		{"Happ/4.7.0/Android/1", "mikan/1.5.0", "fragment", false},
		{"SFA (sing-box 1.14.2; language en_US)", "kabosu/0.3.0", "fragment", false},
	} {
		h := http.Header{}
		h.Set("User-Agent", c.ua)
		if c.own != "" {
			h.Set(OwnHeader, c.own)
		}
		h.Set(FeaturesHeader, c.features)
		if got := DetectRequest(h).Fragment; got != c.want {
			t.Errorf("%q, %q, %q: Fragment %v, want %v", c.ua, c.own, c.features, got, c.want)
		}
	}
}
