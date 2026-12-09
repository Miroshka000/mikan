package domain

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// wantRoutingErr fails t unless err is a *RoutingError with code on field, and value when
// value is not nil.
func wantRoutingErr(t *testing.T, err error, field, code string, value any) {
	t.Helper()
	var re *RoutingError
	if !errors.As(err, &re) {
		t.Fatalf("%v, want %s on %s", err, code, field)
	}
	if re.Field != field || re.Code != code || value != nil && !reflect.DeepEqual(re.Value, value) {
		t.Fatalf("%s on %s (%v), want %s on %s (%v)", re.Code, re.Field, re.Value, code, field, value)
	}
}

// Every list of a rule takes only what the nodes read as one value of it: an entry that
// would close a rule of the core's and open another, or break its line, is refused with the
// entry as the admin typed it.
func TestRuleMatchRefusesInjection(t *testing.T) {
	for _, c := range []struct {
		m     RuleMatch
		field string
		code  string
		value string
	}{
		{RuleMatch{Domains: []string{"example.com,DIRECT"}}, "match.domains", codeMatchDomain, "example.com,DIRECT"},
		{RuleMatch{Domains: []string{"*.example.com"}}, "match.domains", codeMatchDomain, "*.example.com"},
		{RuleMatch{DomainSuffixes: []string{"a.com),(MATCH"}}, "match.domain_suffixes", codeMatchDomain, "a.com),(MATCH"},
		{RuleMatch{DomainSuffixes: []string{"a.com\nMATCH,DIRECT"}}, "match.domain_suffixes", codeMatchDomain, "a.com\nMATCH,DIRECT"},
		{RuleMatch{DomainKeywords: []string{"goo gle"}}, "match.domain_keywords", codeMatchKeyword, "goo gle"},
		{RuleMatch{DomainKeywords: []string{"google,REJECT"}}, "match.domain_keywords", codeMatchKeyword, "google,REJECT"},
		{RuleMatch{Geosites: []string{"!cn"}}, "match.geosites", codeMatchGeosite, "!cn"},
		{RuleMatch{Geosites: []string{"google,DIRECT"}}, "match.geosites", codeMatchGeosite, "google,DIRECT"},
		{RuleMatch{IPCIDRs: []string{"10.0.0.0/33"}}, "match.ip_cidrs", codeMatchCIDR, "10.0.0.0/33"},
		{RuleMatch{IPCIDRs: []string{"1.2.3.4,no-resolve"}}, "match.ip_cidrs", codeMatchCIDR, "1.2.3.4,no-resolve"},
		{RuleMatch{GeoIPs: []string{"ru)"}}, "match.geoips", codeMatchGeoIP, "ru)"},
		{RuleMatch{DstPorts: []string{"+443"}}, "match.dst_ports", codeMatchPort, "+443"},
		{RuleMatch{DstPorts: []string{"443/80"}}, "match.dst_ports", codeMatchPort, "443/80"},
		{RuleMatch{DstPorts: []string{"2000-1000"}}, "match.dst_ports", codeMatchPort, "2000-1000"},
	} {
		_, err := canonMatch(c.m)
		wantRoutingErr(t, err, c.field, c.code, c.value)
	}
	_, err := canonMatch(RuleMatch{Network: "icmp"})
	wantRoutingErr(t, err, "match.network", codeMatchNetwork, nil)
	_, err = canonMatch(RuleMatch{UserIDs: []int64{3, 0}})
	wantRoutingErr(t, err, "match.user_ids", codeMatchUser, int64(0))
	_, err = canonMatch(RuleMatch{InboundIDs: []int64{-1}})
	wantRoutingErr(t, err, "match.inbound_ids", codeMatchInbound, int64(-1))
}

// A refusal names a long entry by its start: a pasted page is not sent back whole.
func TestRuleMatchRefusalIsShort(t *testing.T) {
	_, err := canonMatch(RuleMatch{Domains: []string{strings.Repeat("я", 300)}})
	var re *RoutingError
	if !errors.As(err, &re) || len([]rune(re.Value.(string))) != maxRefusedValue {
		t.Fatalf("%v", err)
	}
}

// The stored match is the nodes' form: lower case, networks masked, ports in digits, each
// entry once where the admin first put it.
func TestRuleMatchCanonical(t *testing.T) {
	got, err := canonMatch(RuleMatch{
		Domains:        []string{"WWW.Example.com", "www.example.com."},
		DomainSuffixes: []string{"*.Example.org", ".example.org", "пример.рф"},
		DomainKeywords: []string{" Google "},
		Geosites:       []string{"YouTube", "google@CN"},
		IPCIDRs:        []string{"203.0.113.7/24", "2001:db8::1", "::ffff:198.51.100.1"},
		GeoIPs:         []string{"RU", "ru"},
		DstPorts:       []string{" 443 ", "1000 - 2000", "443"},
		InboundIDs:     []int64{5, 3, 5},
		UserIDs:        []int64{9},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := RuleMatch{
		Domains:        []string{"www.example.com"},
		DomainSuffixes: []string{"example.org", "xn--e1afmkfd.xn--p1ai"},
		DomainKeywords: []string{"google"},
		Geosites:       []string{"youtube", "google@cn"},
		IPCIDRs:        []string{"203.0.113.0/24", "2001:db8::1/128", "198.51.100.1/32"},
		GeoIPs:         []string{"ru"},
		DstPorts:       []string{"443", "1000-2000"},
		InboundIDs:     []int64{5, 3},
		UserIDs:        []int64{9},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

// A rule holds at most MaxRuleEntries entries in all its lists together, and a turned
// around match needs something to turn around: "not everything" is nothing.
func TestRuleMatchBounds(t *testing.T) {
	half := make([]string, MaxRuleEntries/2+1)
	for i := range half {
		half[i] = "443"
	}
	_, err := canonMatch(RuleMatch{DstPorts: half, DomainKeywords: half})
	wantRoutingErr(t, err, "match", codeMatchEntries, MaxRuleEntries)
	_, err = canonMatch(RuleMatch{Invert: true})
	wantRoutingErr(t, err, "match.invert", codeMatchInvert, nil)
	// invert turns the traffic around; the inbounds and the clients narrow a rule either way.
	_, err = canonMatch(RuleMatch{Invert: true, UserIDs: []int64{1}, InboundIDs: []int64{2}})
	wantRoutingErr(t, err, "match.invert", codeMatchInvert, nil)
	if _, err := canonMatch(RuleMatch{Invert: true, Network: "udp"}); err != nil {
		t.Fatalf("not UDP: %v", err)
	}
	if _, err := canonMatch(RuleMatch{}); err != nil {
		t.Fatalf("a rule for every connection: %v", err)
	}
}

// A way out of the node itself has no id; a node, an external proxy or a group has one.
func TestRuleTarget(t *testing.T) {
	for _, c := range []struct {
		kind  string
		id    int64
		field string
	}{
		{TargetDirect, 3, "target_id"}, {TargetReject, 1, "target_id"}, {TargetNode, 0, "target_id"},
		{TargetGroup, -2, "target_id"}, {"proxy", 1, "target_kind"}, {"", 0, "target_kind"},
	} {
		wantRoutingErr(t, checkTarget(c.kind, c.id), c.field, codeTarget, nil)
	}
	for _, c := range []struct {
		kind string
		id   int64
	}{{TargetDirect, 0}, {TargetWarp, 0}, {TargetReject, 0}, {TargetNode, 1}, {TargetExt, 7}, {TargetGroup, 2}} {
		if err := checkTarget(c.kind, c.id); err != nil {
			t.Errorf("%s %d: %v", c.kind, c.id, err)
		}
	}
}

// A group's members are node:<id>, ext:<id>, warp and direct, each once, written one way.
func TestGroupMembers(t *testing.T) {
	ms, err := parseMembers([]string{"node:2", " ext:5 ", "warp", "direct"})
	if err != nil || !reflect.DeepEqual(memberStrings(ms), []string{"node:2", "ext:5", "warp", "direct"}) {
		t.Fatalf("%v %v", ms, err)
	}
	for _, bad := range []string{"node:02", "node:0", "node:-1", "ext:", "grp:1", "NODE:1", "node:1,DIRECT", "warp:1", ""} {
		_, err := parseMembers([]string{bad})
		wantRoutingErr(t, err, "members", codeGroupMember, bad)
	}
	_, err = parseMembers([]string{"node:1", "node:1"})
	wantRoutingErr(t, err, "members", codeGroupMember, "node:1")
	_, err = parseMembers(nil)
	wantRoutingErr(t, err, "members", codeGroupEmpty, nil)
	many := make([]string, MaxGroupMembers+1)
	for i := range many {
		many[i] = member{kind: TargetNode, id: int64(i + 1)}.String()
	}
	_, err = parseMembers(many)
	wantRoutingErr(t, err, "members", codeTooMany, MaxGroupMembers)
}

// A group's checks the API leaves out are the nodes' defaults; an interval below the least
// one is raised to it.
func TestGroupSettings(t *testing.T) {
	s, lb, interval, tolerance, ok := groupSettings(EgressGroupInput{Strategy: "url-test"})
	if !ok || s != "url-test" || lb != "consistent-hashing" || interval != defaultGroupInterval || tolerance != defaultGroupTolerance {
		t.Fatalf("%s %s %d %d %v", s, lb, interval, tolerance, ok)
	}
	if _, _, interval, _, ok := groupSettings(EgressGroupInput{Strategy: "fallback", IntervalSec: 5}); !ok || interval != minGroupInterval {
		t.Fatalf("an interval of 5 s: %d %v", interval, ok)
	}
	for _, in := range []EgressGroupInput{{Strategy: "select"}, {Strategy: "fallback", LBStrategy: "random"},
		{Strategy: "fallback", IntervalSec: maxGroupInterval + 1}, {Strategy: "fallback", ToleranceMs: -1}} {
		if _, _, _, _, ok := groupSettings(in); ok {
			t.Errorf("%+v taken", in)
		}
	}
}

// Names are one printable line of 1 to 64 characters; notes have no control characters.
func TestRoutingNames(t *testing.T) {
	if n, err := routingName("name", "  Нидерланды-1 ", false); err != nil || n != "Нидерланды-1" {
		t.Fatalf("%q %v", n, err)
	}
	if n, err := routingName("name", " ", true); err != nil || n != "" {
		t.Fatalf("an optional empty name: %q %v", n, err)
	}
	for _, bad := range []string{"", "a\nb", "a‮b", strings.Repeat("x", MaxRoutingName+1), "\xff"} {
		_, err := routingName("name", bad, false)
		wantRoutingErr(t, err, "name", codeName, nil)
	}
	if _, err := routingName("name", strings.Repeat("я", MaxRoutingName), false); err != nil {
		t.Fatalf("64 letters: %v", err)
	}
	_, err := routingNote("note", "a\tb")
	wantRoutingErr(t, err, "note", codeNote, nil)
	_, err = routingNote("description", strings.Repeat("x", MaxRoutingNote+1))
	wantRoutingErr(t, err, "description", codeNote, nil)
}
