package geo

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"mikan/internal/nodeapi"
)

var testSites = []testList{
	{"GOOGLE", []siteDomain{
		{kind: domainSuffix, value: "google.com"},
		{kind: domainFull, value: "www.gstatic.com"},
		{kind: domainPlain, value: "googlevideo"},
		{kind: domainRegex, value: `^ads\d+\.example\.com$`},
		{kind: domainSuffix, value: "google.cn", attrs: []string{"CN"}},
	}},
	{"category-ads-all", []siteDomain{{kind: domainSuffix, value: "ads.example"}}},
	{"geolocation-!cn", []siteDomain{{kind: domainSuffix, value: "abroad.example"}}},
	{"Bad Name", []siteDomain{{kind: domainSuffix, value: "bad.example"}}},
	{"google", []siteDomain{{kind: domainSuffix, value: "second.example"}}},
	// Last: a base without it is refused (TestGeositeRefusesBrokenFiles).
	{"cn", []siteDomain{{kind: domainSuffix, value: "example.cn"}}},
}

func writeBase(t *testing.T, name string, raw []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The panel reads geosite.dat as the core does: each list by its name in any case (the first
// of a name), its domains by their type, a category's attributes held by every domain that
// counts. A rule may name the lists the nodes' checks take.
func TestGeosite(t *testing.T) {
	b, err := openBase(nodeapi.GeoSite, writeBase(t, "geosite.dat", geositeFile(testSites...)))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"category-ads-all", "cn", "geolocation-!cn", "google"}; !reflect.DeepEqual(b.names, want) {
		t.Fatalf("names %v, want %v", b.names, want)
	}
	for _, c := range []struct {
		name, host string
		want       bool
	}{
		{"google", "google.com", true},
		{"google", "Maps.Google.com.", true},
		{"google", "notgoogle.com", false},
		{"google", "www.gstatic.com", true},
		{"google", "x.www.gstatic.com", false},
		{"google", "r1---sn.googlevideo.com", true},
		{"google", "ads12.example.com", true},
		{"google", "ads.example.com", false},
		{"google", "second.example", false},
		{"google@cn", "www.google.cn", true},
		{"google@cn", "google.com", false},
		{"google@ru", "www.google.cn", false},
		{"category-ads-all", "x.ads.example", true},
		{"youtube", "youtube.com", false},
	} {
		if got, err := b.matchSite(c.name, c.host); err != nil || got != c.want {
			t.Errorf("%s %s: %v %v, want %v", c.name, c.host, got, err, c.want)
		}
	}
}

// A file that does not read whole as a GeoSiteList is no geosite base: cut short, another
// kind of file, a list without a name, a domain of a type the core does not know. Nor is one
// without the list cn, which the core checks a base by and would download another for.
func TestGeositeRefusesBrokenFiles(t *testing.T) {
	good := geositeFile(testSites...)
	unnamed := geositeFile(testList{"", []siteDomain{{kind: domainSuffix, value: "a.example"}}})
	badType := geositeFile(testList{"x", []siteDomain{{kind: 7, value: "a.example"}}})
	noCN := geositeFile(testSites[:len(testSites)-1]...)
	ip := mmdbFile(dbMeta, map[string]any{"198.51.100.0/24": "nl"})
	for name, raw := range map[string][]byte{"cut": good[:len(good)-3], "empty": {}, "text": []byte("<html>not found</html>"),
		"unnamed": unnamed, "type": badType, "no cn": noCN, "mmdb": ip} {
		if _, err := openBase(nodeapi.GeoSite, writeBase(t, "geosite.dat", raw)); !errors.Is(err, errFormat) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The panel reads a geoip base by its type, as the core does: MetaCubeX's code or list of
// codes, sing-box's code, MaxMind's country, all in lower case.
func TestGeoIP(t *testing.T) {
	for _, c := range []struct {
		dbType string
		nets   map[string]any
		codes  []string
	}{
		{dbMeta, map[string]any{"198.51.100.0/24": "nl", "203.0.113.0/24": []string{"ru", "telegram"}}, []string{"nl", "ru", "telegram"}},
		{dbSing, map[string]any{"198.51.100.0/24": "nl", "203.0.113.0/24": "ru"}, []string{"nl", "ru"}},
		{"GeoLite2-Country", map[string]any{"198.51.100.0/24": map[string]any{"country": map[string]any{"iso_code": "NL"}},
			"203.0.113.0/24": map[string]any{"country": map[string]any{"iso_code": "RU", "names": map[string]any{"en": "Russia"}}}}, []string{"nl", "ru"}},
	} {
		b, err := openBase(nodeapi.GeoIP, writeBase(t, "geoip.metadb", mmdbFile(c.dbType, c.nets)))
		if err != nil {
			t.Fatalf("%s: %v", c.dbType, err)
		}
		if !reflect.DeepEqual(b.names, c.codes) {
			t.Errorf("%s: codes %v, want %v", c.dbType, b.names, c.codes)
		}
		if got := b.ip.codesOf(netip.MustParseAddr("203.0.113.9")); len(got) == 0 || got[0] != "ru" {
			t.Errorf("%s: 203.0.113.9 is %v", c.dbType, got)
		}
		for _, ip := range []string{"192.0.2.1", "2001:db8::1", "::ffff:198.51.100.1"} {
			if got := b.ip.codesOf(netip.MustParseAddr(ip)); (ip == "::ffff:198.51.100.1") != (len(got) == 1 && got[0] == "nl") {
				t.Errorf("%s: %s is %v", c.dbType, ip, got)
			}
		}
		if err := b.close(); err != nil {
			t.Fatal(err)
		}
	}
	for name, raw := range map[string][]byte{"text": []byte("<html>not found</html>"), "geosite": geositeFile(testSites...),
		"no codes": mmdbFile(dbMeta, map[string]any{"198.51.100.0/24": ""})} {
		if _, err := openBase(nodeapi.GeoIP, writeBase(t, "geoip.metadb", raw)); !errors.Is(err, errFormat) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A list is read from the file and parsed once for as long as its base is in force: the
// next match of it reads nothing, and a base keeps so many lists parsed at most.
func TestGeositeListIsParsedOnce(t *testing.T) {
	lists := slices.Clone(testSites)
	for i := range maxParsedLists + 8 {
		lists = append(lists, testList{fmt.Sprintf("list-%d", i), []siteDomain{{kind: domainFull, value: fmt.Sprintf("site-%d.example", i)}}})
	}
	raw := geositeFile(lists...)
	path := writeBase(t, "geosite.dat", raw)
	b, err := openBase(nodeapi.GeoSite, path)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := b.matchSite("google", "ads7.example.com"); err != nil || !ok {
		t.Fatalf("first match: %v %v", ok, err)
	}
	// The list's bytes no longer read as a list: a match that read them again would fail.
	sp := b.sites["google"]
	broken := slices.Clone(raw)
	clear(broken[sp.off : sp.off+sp.size])
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		host string
		want bool
	}{{"ads7.example.com", true}, {"Maps.Google.com.", true}, {"notgoogle.com", false}} {
		if ok, err := b.matchSite("google", c.host); err != nil || ok != c.want {
			t.Fatalf("%s from the parsed list: %v %v, want %v", c.host, ok, err, c.want)
		}
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range maxParsedLists + 8 {
		if ok, err := b.matchSite(fmt.Sprintf("list-%d", i), fmt.Sprintf("site-%d.example", i)); err != nil || !ok {
			t.Fatalf("list-%d: %v %v", i, ok, err)
		}
	}
	if n := len(b.parsed); n > maxParsedLists {
		t.Fatalf("%d lists kept parsed, at most %d", n, maxParsedLists)
	}
}

// A new download is a base of its own: what the old one parsed of a list does not answer for it.
func TestGeositeNewBaseParsesAfresh(t *testing.T) {
	k := newGeoKit(t)
	m := k.configured()
	k.refresh(m, nodeapi.GeoSite)
	if !m.MatchSite("google", "google.com") {
		t.Fatal("the first base")
	}
	moved := slices.Clone(testSites)
	moved[0] = testList{"GOOGLE", []siteDomain{{kind: domainSuffix, value: "google.example"}}}
	k.serve("/geosite.dat", geositeFile(moved...))
	k.refresh(m, nodeapi.GeoSite)
	if m.MatchSite("google", "google.com") || !m.MatchSite("google", "www.google.example") {
		t.Fatal("the new base answers by the old one's list")
	}
}
