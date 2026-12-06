package node

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/metacubex/mihomo/component/mmdb"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel"

	"mikan/internal/nodeapi"
)

// protoField is a length-delimited protobuf field.
func protoField(field int, b []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(field<<3|2))
	out = binary.AppendUvarint(out, uint64(len(b)))
	return append(out, b...)
}

// geositeBase is a geosite base in v2ray's format: categories (in the order given) with their
// domains and subdomains.
func geositeBase(cats ...[]string) []byte {
	var out []byte
	for _, c := range cats {
		site := protoField(1, []byte(c[0]))
		for _, d := range c[1:] {
			domain := append([]byte{0x08, 2}, protoField(2, []byte(d))...) // type Domain: the name and its subdomains
			site = append(site, protoField(2, domain)...)
		}
		out = append(out, protoField(1, site)...)
	}
	return out
}

// geoipBase is a MaxMind DB of the sing-geoip kind: the addresses from 128.0.0.0 have code,
// the others none.
func geoipBase(code string) []byte {
	str := func(s string) []byte { return append([]byte{0x40 | byte(len(s))}, s...) }
	var b bytes.Buffer
	b.Write([]byte{0x00, 0x00, 0x01, 0x00, 0x00, 0x11}) // one node: left no data, right the data
	b.Write(make([]byte, 16))
	b.Write(str(code))
	b.WriteString("\xAB\xCD\xEFMaxMind.com")
	b.WriteByte(0xE0 | 6)
	for _, kv := range [][2][]byte{
		{str("node_count"), {0xC1, 0x01}}, {str("record_size"), {0xA1, 24}}, {str("ip_version"), {0xA1, 4}},
		{str("database_type"), str("sing-geoip")}, {str("binary_format_major_version"), {0xA1, 2}}, {str("binary_format_minor_version"), {0xA0}},
	} {
		b.Write(kv[0])
		b.Write(kv[1])
	}
	return b.Bytes()
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestGeositeNames(t *testing.T) {
	base := geositeBase([]string{"CN", "cn.example"}, []string{"GOOGLE", "google.com", "youtube.com"}, []string{"geolocation-!cn"})
	names, err := geositeNames(bufio.NewReader(bytes.NewReader(base)))
	if err != nil || len(names) != 3 || !names["cn"] || !names["google"] || !names["geolocation-!cn"] {
		t.Fatalf("%v %v", names, err)
	}
	for name, bad := range map[string][]byte{
		"empty":           nil,
		"cut short":       base[:len(base)-3],
		"another tag":     append([]byte{0x12}, base[1:]...),
		"a name past":     protoField(1, protoField(1, bytes.Repeat([]byte("a"), 300))),
		"junk":            []byte("not a geosite base at all"),
		"record too long": append(binary.AppendUvarint([]byte{0x0a}, 1<<40), protoField(1, []byte("CN"))...),
	} {
		if _, err := geositeNames(bufio.NewReader(bytes.NewReader(bad))); err == nil {
			t.Errorf("%s passed", name)
		}
	}
}

func geoCode(err error) string {
	var ne *nodeapi.Error
	if errors.As(err, &ne) {
		return ne.Code
	}
	return ""
}

// zeros reads as many zero bytes as asked.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// A base is taken only whole, as its hash says and in its format, and never past the limit.
func TestPutGeoRefuses(t *testing.T) {
	e := startNode(t, true)
	site := geositeBase([]string{"CN", "cn.example"})
	noCN := geositeBase([]string{"GOOGLE", "google.com"})
	junk := []byte("junk")
	for name, tc := range map[string]struct {
		kind, sum string
		body      io.Reader
		code      string
	}{
		"a kind of none":   {"asn", sha(site), bytes.NewReader(site), "bad_geo_kind"},
		"no hash":          {nodeapi.GeoSite, "", bytes.NewReader(site), "bad_geo_sha256"},
		"another hash":     {nodeapi.GeoSite, sha(junk), bytes.NewReader(site), "geo_sha256_mismatch"},
		"not a base":       {nodeapi.GeoSite, sha(junk), bytes.NewReader(junk), "geo_invalid"},
		"no cn":            {nodeapi.GeoSite, sha(noCN), bytes.NewReader(noCN), "geo_invalid"},
		"not a MaxMind DB": {nodeapi.GeoIP, sha(site), bytes.NewReader(site), "geo_invalid"},
		"too big":          {nodeapi.GeoSite, sha(site), io.LimitReader(zeros{}, nodeapi.MaxGeoSize+1), "geo_too_big"},
	} {
		t.Run(name, func(t *testing.T) {
			if code := geoCode(e.PutGeo(tc.kind, tc.sum, tc.body)); code != tc.code {
				t.Fatalf("%q, want %q", code, tc.code)
			}
		})
	}
	if r := e.Health().Routing; r.Geo != nil {
		t.Fatalf("a refused base is held: %v", r.Geo)
	}
	if left, _ := filepath.Glob(filepath.Join(e.home, "*.tmp")); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
}

// A rule waits for its base, and runs once the panel sent it: the node applies the state
// again, and the core reads the base from the file. The node keeps the base over a restart.
func TestGeositeRuleWaitsForItsBase(t *testing.T) {
	dir := t.TempDir()
	e, err := Start(Options{DataDir: dir, Version: "test", AllowPrivate: true, Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.Apply(nodeapi.DesiredState{Revision: 99}) })
	site := geositeBase([]string{"CN", "cn.example"}, []string{"GOOGLE", "google.com"})
	st := nodeapi.DesiredState{Revision: 1, Geo: &nodeapi.GeoAssets{Geosite: &nodeapi.GeoAsset{SHA256: sha(site), Size: int64(len(site))}},
		RoutingRules: []nodeapi.RoutingRule{{ID: 7, Geosites: []string{"google"}, Target: nodeapi.RouteReject}}}
	mustApply(t, e, st)
	if r := e.Health().Routing; r.Rules != 0 || !slices.Equal(r.Skipped, []nodeapi.RoutingSkip{{Rule: 7, Reason: nodeapi.SkipGeoMissing}}) {
		t.Fatalf("without its base: %+v", r)
	}
	if err := e.PutGeo(nodeapi.GeoSite, sha(site), bytes.NewReader(site)); err != nil {
		t.Fatal(err)
	}
	if r := e.Health().Routing; r.Rules != 1 || len(r.Skipped) != 0 || r.Geo[nodeapi.GeoSite] != sha(site) {
		t.Fatalf("with its base: %+v", r)
	}
	for host, want := range map[string]string{"www.google.com": "REJECT", "else.example": "DIRECT"} {
		if got := firstMatch(t, tunnel.Rules(), &C.Metadata{NetWork: C.TCP, Host: host, DstPort: 443}); got != want {
			t.Errorf("%s goes to %s, want %s", host, got, want)
		}
	}
	again, err := Start(Options{DataDir: dir, Version: "test", AllowPrivate: true, Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Health().Routing.Geo; got[nodeapi.GeoSite] != sha(site) {
		t.Fatalf("after a restart: %v", got)
	}
}

// A base the state does not name yet is taken without applying the state again: the rules of
// the base before keep running, now on the new one, until the state that names it comes.
func TestNewBaseBeforeItsState(t *testing.T) {
	e := startNode(t, true)
	old := geositeBase([]string{"CN", "cn.example"}, []string{"GOOGLE", "google.com"})
	if err := e.PutGeo(nodeapi.GeoSite, sha(old), bytes.NewReader(old)); err != nil {
		t.Fatal(err)
	}
	mustApply(t, e, nodeapi.DesiredState{Revision: 1, Geo: &nodeapi.GeoAssets{Geosite: &nodeapi.GeoAsset{SHA256: sha(old)}},
		RoutingRules: []nodeapi.RoutingRule{{ID: 7, Geosites: []string{"google"}, Target: nodeapi.RouteReject}}})
	next := geositeBase([]string{"CN", "cn.example"}, []string{"GOOGLE", "google.com", "google.example"})
	if err := e.PutGeo(nodeapi.GeoSite, sha(next), bytes.NewReader(next)); err != nil {
		t.Fatal(err)
	}
	if r := e.Health().Routing; r.Rules != 1 || len(r.Skipped) != 0 {
		t.Fatalf("the rule went: %+v", r)
	}
	if got := firstMatch(t, tunnel.Rules(), &C.Metadata{NetWork: C.TCP, Host: "www.google.example", DstPort: 443}); got != "REJECT" {
		t.Fatalf("the rule does not read the new base: %s", got)
	}
}

// A GEOIP rule runs on the MMDB the panel sent, which the core finds in place of any other.
func TestGeoIPRule(t *testing.T) {
	e := startNode(t, true)
	// The reader maps the file: closed before the test's directory goes.
	t.Cleanup(func() { _ = mmdb.ReplaceIP(func() error { return nil }) })
	stray := filepath.Join(e.home, "Country.mmdb")
	if err := os.WriteFile(stray, []byte("an older base"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := geoipBase("ru")
	mustApply(t, e, nodeapi.DesiredState{Revision: 1, Geo: &nodeapi.GeoAssets{GeoIP: &nodeapi.GeoAsset{SHA256: sha(base)}},
		RoutingRules: []nodeapi.RoutingRule{{ID: 3, GeoIPs: []string{"RU"}, Target: nodeapi.RouteReject}}})
	if err := e.PutGeo(nodeapi.GeoIP, sha(base), bytes.NewReader(base)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stray); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the core would read %s: %v", stray, err)
	}
	if r := e.Health().Routing; r.Rules != 1 || len(r.Skipped) != 0 || r.Geo[nodeapi.GeoIP] != sha(base) {
		t.Fatalf("%+v", r)
	}
	for addr, want := range map[string]string{"200.1.1.1": "REJECT", "1.1.1.1": "DIRECT"} {
		if got := firstMatch(t, tunnel.Rules(), &C.Metadata{NetWork: C.TCP, DstIP: mustAddr(addr), DstPort: 443}); got != want {
			t.Errorf("%s goes to %s, want %s", addr, got, want)
		}
	}
}

// A base downloaded anew may have dropped a category or a code a rule names, its hash the one
// the state names: the rule is left out (geo_missing), and the rest of the state applies. The
// core would refuse the whole config over a category it cannot load.
func TestUnknownGeoNamesLeaveTheirRuleOut(t *testing.T) {
	e := startNode(t, true)
	t.Cleanup(func() { _ = mmdb.ReplaceIP(func() error { return nil }) })
	site := geositeBase([]string{"CN", "cn.example"}, []string{"GOOGLE", "google.com"})
	ip := geoipBase("ru")
	for kind, b := range map[string][]byte{nodeapi.GeoSite: site, nodeapi.GeoIP: ip} {
		if err := e.PutGeo(kind, sha(b), bytes.NewReader(b)); err != nil {
			t.Fatal(err)
		}
	}
	mustApply(t, e, nodeapi.DesiredState{Revision: 1,
		Geo: &nodeapi.GeoAssets{Geosite: &nodeapi.GeoAsset{SHA256: sha(site)}, GeoIP: &nodeapi.GeoAsset{SHA256: sha(ip)}},
		RoutingRules: []nodeapi.RoutingRule{
			{ID: 1, Geosites: []string{"youtube"}, Target: nodeapi.RouteReject},
			{ID: 2, Geosites: []string{"google", "youtube@ads"}, Target: nodeapi.RouteReject},
			{ID: 3, GeoIPs: []string{"us"}, Target: nodeapi.RouteReject},
			{ID: 4, Geosites: []string{"google"}, Target: nodeapi.RouteReject},
			{ID: 5, GeoIPs: []string{"ru"}, Target: nodeapi.RouteReject},
			{ID: 6, DomainSuffixes: []string{"a.example"}, Target: nodeapi.RouteReject},
		}})
	want := []nodeapi.RoutingSkip{{Rule: 1, Reason: nodeapi.SkipGeoMissing}, {Rule: 2, Reason: nodeapi.SkipGeoMissing}, {Rule: 3, Reason: nodeapi.SkipGeoMissing}}
	if r := e.Health().Routing; r.Rules != 3 || !slices.Equal(r.Skipped, want) {
		t.Fatalf("%+v", r)
	}
	for _, m := range []C.Metadata{{Host: "www.google.com"}, {Host: "a.example"}, {DstIP: mustAddr("200.1.1.1")}} {
		m.NetWork, m.DstPort = C.TCP, 443
		if got := firstMatch(t, tunnel.Rules(), &m); got != "REJECT" {
			t.Errorf("%s%s goes to %s", m.Host, m.DstIP, got)
		}
	}
}

// The codes of a geoip base are read as the core reads each type of base.
func TestGeoIPCodes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "geoip.metadb")
	if err := os.WriteFile(path, geoipBase("ru"), 0o600); err != nil {
		t.Fatal(err)
	}
	if codes, err := geoipCodes(path); err != nil || len(codes) != 1 || !codes["ru"] {
		t.Fatalf("%v %v", codes, err)
	}
	if err := os.WriteFile(path, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := geoipCodes(path); err == nil {
		t.Fatal("junk passed")
	}
}
