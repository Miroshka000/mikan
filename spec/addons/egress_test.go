package addonspec

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/netaddr"
)

// nodeTelegramNetworks is where the node keeps the same list, for the payments of its clients.
const nodeTelegramNetworks = "../../internal/node/payment_access.go"

// quotedPrefix is a network written as a string of Go.
var quotedPrefix = regexp.MustCompile(`"([0-9a-f.:]+/[0-9]+)"`)

// Telegram's networks are what Telegram publishes: each a network of the internet written one
// way, none twice, and the same ones the node lets its clients' payments through to, so a new
// list is taken in both places.
func TestEgressTelegramNetworks(t *testing.T) {
	tg := load(t).Egress.Telegram
	seen := map[netip.Prefix]bool{}
	for _, s := range tg.Networks {
		p, err := netip.ParsePrefix(s)
		if err != nil || p != p.Masked() || p.String() != s {
			t.Errorf("telegram.networks: %q is no network in its own form (%v)", s, err)
			continue
		}
		if !netaddr.Global(p.Addr()) || p.Bits() < 16 {
			t.Errorf("telegram.networks: %s is no network of a host on the internet", s)
		}
		if seen[p] {
			t.Errorf("telegram.networks: %s twice", s)
		}
		seen[p] = true
	}
	var node []string
	for _, m := range quotedPrefix.FindAllStringSubmatch(string(readFile(t, nodeTelegramNetworks)), -1) {
		node = append(node, m[1])
	}
	if !slices.Equal(slices.Sorted(slices.Values(node)), slices.Sorted(slices.Values(tg.Networks))) {
		t.Errorf("telegram.networks %v, the node has %v (%s)", tg.Networks, node, nodeTelegramNetworks)
	}
}

// Telegram's names are written as a normalized host is, by the manifest's own pattern, and none
// lies under another: a suffix covers all below it.
func TestEgressTelegramSuffixes(t *testing.T) {
	c := load(t)
	host := manifestPattern(t, c, "/$defs/hostname/pattern")
	suffixes := c.Egress.Telegram.Suffixes
	if !slices.Contains(suffixes, "telegram.org") {
		t.Errorf("telegram.suffixes %v: no telegram.org, which api.telegram.org is under", suffixes)
	}
	for i, s := range suffixes {
		if !host.MatchString(s) {
			t.Errorf("telegram.suffixes: %q is no normalized host", s)
		}
		for j, other := range suffixes {
			if i != j && (s == other || strings.HasSuffix(s, "."+other)) {
				t.Errorf("telegram.suffixes: %s is under %s", s, other)
			}
		}
	}
}

// manifestPattern is a pattern of manifest.schema.json, compiled.
func manifestPattern(t *testing.T, c *Contract, pointer string) *regexp.Regexp {
	t.Helper()
	p, err := parseSchema(t, manifestSchemaFile, c.ManifestSchema).resolve(pointer)
	if err != nil {
		t.Fatal(err)
	}
	return regexp.MustCompile(p.(string))
}

// manifestNumber is a whole number of manifest.schema.json.
func manifestNumber(t *testing.T, c *Contract, pointer string) int {
	t.Helper()
	v, err := parseSchema(t, manifestSchemaFile, c.ManifestSchema).resolve(pointer)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(v.(json.Number).String())
	if err != nil {
		t.Fatalf("manifest.schema.json %s: %v", pointer, err)
	}
	return n
}

// A mask is one label over its base, as the manifest's schema writes it; only official and
// verified have masks, and the hosts of a tier stay within what the schema takes.
func TestEgressHosts(t *testing.T) {
	c := load(t)
	h := c.Egress.Hosts
	form := manifestPattern(t, c, "/$defs/hostnameOrMask/pattern")
	if h.Mask.Labels != 1 || !form.MatchString(h.Mask.Prefix+"example.com") || form.MatchString(h.Mask.Prefix+h.Mask.Prefix+"example.com") {
		t.Errorf("hosts.mask %+v does not read as the schema's hostnameOrMask", h.Mask)
	}
	if !slices.Equal(h.MaskTiers, []string{"official", "verified"}) {
		t.Errorf("hosts.mask_tiers %v", h.MaskTiers)
	}
	most := manifestNumber(t, c, "/properties/egress/maxItems")
	for tier, n := range h.Max {
		if !slices.Contains(c.Points.Tiers, tier) || n <= 0 || n > most {
			t.Errorf("hosts.max.%s %d: a tier and at most the schema's %d", tier, n, most)
		}
	}
	if h.Max["community"] != 16 {
		t.Errorf("hosts.max %v: community has 16 hosts (§10.4)", h.Max)
	}
	if port := manifestNumber(t, c, "/$defs/egressRule/properties/ports/default/0"); h.DefaultPort != port {
		t.Errorf("hosts.default_port %d, the schema's default is %d", h.DefaultPort, port)
	}
	if h.Note["ru"] == "" || h.Note["en"] == "" {
		t.Error("hosts.note needs ru and en")
	}
	for _, port := range []int{25, 110, 143, 587, 6379, 11211} { // text without TLS, line by line
		if !slices.Contains(h.ClosedPorts, port) {
			t.Errorf("hosts.closed_ports %v: no %d", h.ClosedPorts, port)
		}
	}
	for _, port := range []int{h.DefaultPort, 465, 993} { // TLS from the first byte
		if slices.Contains(h.ClosedPorts, port) {
			t.Errorf("hosts.closed_ports has %d", port)
		}
	}
}

// The limits the spec names (§6.5, §9.3, §10.4) and the owner's numbers for the rest: a change
// here is a change of what authors were promised.
func TestEgressLimits(t *testing.T) {
	e := load(t).Egress
	size := func(s string) int64 {
		v, err := ParseSize(s)
		if err != nil {
			t.Error(err)
		}
		return v.Bytes()
	}
	for name, got := range map[string][2]int64{
		"dns.addrs_max":               {int64(e.DNS.AddrsMax), 8},
		"dns.hold_ms":                 {int64(e.DNS.HoldMS), 300000},
		"dns.refusals_max":            {int64(e.DNS.RefusalsMax), 3},
		"proxy.conns":                 {int64(e.Proxy.Conns), 32},
		"proxy.conns_total":           {int64(e.Proxy.ConnsTotal), 1024},
		"proxy.connects_per_s":        {int64(e.Proxy.ConnectsPerS), 20},
		"proxy.mib_per_s":             {int64(e.Proxy.MiBPerS), 2},
		"proxy.connect.max":           {size(e.Proxy.Connect.Max), 8 << 10},
		"proxy.connect.timeout_ms":    {int64(e.Proxy.Connect.TimeoutMS), 5000},
		"proxy.hello.max":             {size(e.Proxy.Hello.Max), 16 << 10},
		"proxy.hello.timeout_ms":      {int64(e.Proxy.Hello.TimeoutMS), 5000},
		"proxy.dial_timeout_ms":       {int64(e.Proxy.DialTimeoutMS), 10000},
		"proxy.idle_timeout_ms":       {int64(e.Proxy.IdleTimeoutMS), 600000},
		"gateway.conns_per_address":   {int64(e.Gateway.ConnsPerAddress), 128},
		"gateway.listener_new_per_s":  {int64(e.Gateway.ListenerNewPerS), 50},
		"gateway.listener_new_burst":  {int64(e.Gateway.ListenerNewBurst), 100},
		"fetch.response_max":          {size(e.Fetch.ResponseMax), 1 << 20},
		"fetch.timeout_ms.min":        {int64(e.Fetch.TimeoutMS.Min), 1},
		"fetch.timeout_ms.max":        {int64(e.Fetch.TimeoutMS.Max), 30000},
		"fetch.timeout_ms.default":    {int64(e.Fetch.TimeoutMS.Default), 10000},
		"fetch.concurrent.install":    {int64(e.Fetch.Concurrent.Install), 8},
		"fetch.concurrent.panel":      {int64(e.Fetch.Concurrent.Panel), 64},
		"fetch.secrets_max":           {int64(e.Fetch.SecretsMax), 4},
		"fetch.sigv4_max":             {int64(e.Fetch.Sigv4Max), 1},
		"secret_value.max":            {int64(e.SecretValue.Max), 8192},
		"secret_value.min_with_hosts": {int64(e.SecretValue.MinWithHosts), 8},
		"secret_value.min_digits":     {int64(e.SecretValue.MinDigits), 12},
		"secret_value.min_hex":        {int64(e.SecretValue.MinHex), 10},
		"redaction.part_min":          {int64(e.Redaction.PartMin), 8},
		"verify.failures.max":         {int64(e.Verify.Failures.Max), 10},
		"journal.keep_days":           {int64(e.Journal.KeepDays), 30},
		"journal.hosts_per_hour":      {int64(e.Journal.HostsPerHour), 256},
	} {
		if got[0] != got[1] {
			t.Errorf("egress.yaml %s: %d, want %d", name, got[0], got[1])
		}
	}
	// Every connection of an installation at the proxy comes from its one address, so the
	// gateway's limit must leave room for them.
	if e.Gateway.ConnsPerAddress < e.Proxy.Conns || e.Proxy.ConnsTotal < e.Proxy.Conns {
		t.Errorf("gateway %+v and conns_total %d are below proxy.conns %d", e.Gateway, e.Proxy.ConnsTotal, e.Proxy.Conns)
	}
	if w, err := time.ParseDuration(e.Verify.Failures.Window); err != nil || w != time.Hour {
		t.Errorf("verify.failures.window %q (%v)", e.Verify.Failures.Window, err)
	}
}

// Every reason has its texts and one meaning: the journal's result is a name of any of the three
// lists. A refusal that comes with 429 says when to try again.
func TestEgressCodes(t *testing.T) {
	e := load(t).Egress
	if !slices.Equal(e.Proxy.Refusals.Keys, []string{"method", "source", "limit", "budget", "host", "port", "telegram", "panel", "address"}) {
		t.Errorf("proxy.refusals %v: the order they are checked in; host comes before any code that would name a closed name", e.Proxy.Refusals.Keys)
	}
	if http.CanonicalHeaderKey(e.Proxy.RefusedHeader) != e.Proxy.RefusedHeader {
		t.Errorf("proxy.refused_header %q is not canonical", e.Proxy.RefusedHeader)
	}
	for _, code := range e.Proxy.Refusals.Keys {
		r := e.Proxy.Refusals.Items[code]
		want := map[int][]string{http.StatusForbidden: nil, http.StatusMethodNotAllowed: {"Allow"}, http.StatusTooManyRequests: {"Retry-After"}}
		if headers, ok := want[r.Status]; !ok || !slices.Equal(r.Headers, headers) {
			t.Errorf("proxy.refusals.%s: status %d with headers %v", code, r.Status, r.Headers)
		}
		checkEgressTexts(t, "proxy.refusals."+code, r.Ru, r.En)
	}
	for _, code := range e.Proxy.HelloRefusals.Keys {
		text := e.Proxy.HelloRefusals.Items[code]
		checkEgressTexts(t, "proxy.hello_refusals."+code, text["ru"], text["en"])
	}
	for _, code := range e.Failures.Keys {
		f := e.Failures.Items[code]
		if f.Status != 0 && f.Status != http.StatusBadGateway && f.Status != http.StatusGatewayTimeout || len(f.Headers) > 0 {
			t.Errorf("failures.%s: status %d with headers %v", code, f.Status, f.Headers)
		}
		checkEgressTexts(t, "failures."+code, f.Ru, f.En)
	}
	seen := map[string]bool{}
	for _, r := range e.Results() {
		if seen[r] || !errorValueName.MatchString(r) {
			t.Errorf("result %q: a name of its own", r)
		}
		seen[r] = true
	}
}

func checkEgressTexts(t *testing.T, where, ru, en string) {
	t.Helper()
	if ru == "" || en == "" {
		t.Errorf("egress.yaml %s: ru and en", where)
	}
}

// net/fetch refuses and fails by the proxy's names: what an author learns of one holds for the
// other. The panel answers them as codes of errors.yaml with these values.
func TestEgressErrorsMatchTheCodes(t *testing.T) {
	c := load(t)
	denied, _ := c.Errors.Errors.Get("egress_denied")
	scheme := c.Egress.Fetch.SchemeRefusal
	if want := []string{"host", "port", "address", "telegram", "panel", scheme}; !slices.Equal(denied.Values.Keys, want) {
		t.Errorf("egress_denied values %v, want %v", denied.Values.Keys, want)
	}
	for _, v := range without(denied.Values.Keys, scheme) {
		if r, ok := c.Egress.Proxy.Refusals.Get(v); !ok || r.Status != denied.Status {
			t.Errorf("egress_denied %s: %d, the proxy refuses with %+v", v, denied.Status, r)
		}
	}
	if slices.Contains(c.Egress.Results(), scheme) {
		t.Errorf("fetch.scheme_refusal %q is a result of the journal too", scheme)
	}
	failed, _ := c.Errors.Errors.Get("fetch_failed")
	if want := without(c.Egress.Failures.Keys, "timeout"); !slices.Equal(failed.Values.Keys, want) {
		t.Errorf("fetch_failed values %v, want %v", failed.Values.Keys, want)
	}
	for _, v := range []string{"dns", "connect"} {
		if f := c.Egress.Failures.Items[v]; f.Status != failed.Status {
			t.Errorf("failures.%s: status %d, fetch_failed has %d", v, f.Status, failed.Status)
		}
	}
	timeout, _ := c.Errors.Errors.Get("fetch_timeout")
	if f := c.Egress.Failures.Items["timeout"]; f.Status != timeout.Status {
		t.Errorf("failures.timeout: status %d, fetch_timeout has %d", f.Status, timeout.Status)
	}
	limited, _ := c.Errors.Errors.Get("rate_limited")
	for _, limit := range []string{c.Egress.Fetch.LimitName, c.Egress.Verify.LimitName} {
		if !errorValueName.MatchString(limit) || !strings.Contains(limited.Note["ru"], limit) || !strings.Contains(limited.Note["en"], limit) {
			t.Errorf("rate_limited: the note does not name the limit %q", limit)
		}
		if _, budget := c.Budgets.Budgets.Get(limit); budget {
			t.Errorf("%s is a budget too", limit)
		}
	}
}

// The headers an addon does not set are those that frame a request or speak to a proxy; a closed
// one is never dropped silently, and the names are written as they go on the wire.
func TestEgressFetch(t *testing.T) {
	f := load(t).Egress.Fetch
	if !slices.Equal(f.Methods, []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}) {
		t.Errorf("fetch.methods %v", f.Methods)
	}
	for _, h := range []string{"Host", "Content-Length", "Transfer-Encoding", "Connection", "Upgrade", "TE", "Trailer", "Keep-Alive"} {
		if !slices.Contains(f.DeniedHeaders, h) {
			t.Errorf("fetch.denied_headers: no %s", h)
		}
	}
	if !slices.Equal(f.DeniedHeaderPrefixes, []string{"Proxy-"}) || !slices.Equal(f.DroppedHeaders, []string{"Accept-Encoding", "Accept-Charset"}) || !slices.Equal(f.RangeHeaders, []string{"Range", "Request-Range"}) {
		t.Errorf("fetch: denied_header_prefixes %v, dropped_headers %v, range_headers %v", f.DeniedHeaderPrefixes, f.DroppedHeaders, f.RangeHeaders)
	}
	for _, h := range f.DroppedHeaders {
		if slices.Contains(f.DeniedHeaders, h) {
			t.Errorf("fetch: %s is denied and dropped", h)
		}
	}
	if !slices.Equal(f.Unpacks, []string{"gzip", "deflate"}) || f.Note["ru"] == "" || f.Note["en"] == "" {
		t.Errorf("fetch: unpacks %v or no note", f.Unpacks)
	}
}

// The forms a secret's value is cut out in, the algorithms of a check and the fields of the
// journal: each is named to authors with both texts, and the journal has no path of a request.
func TestEgressRedactionVerifyJournal(t *testing.T) {
	e := load(t).Egress
	for name, list := range map[string]Ordered[Text]{
		"redaction.forms": e.Redaction.Forms, "verify.algs": e.Verify.Algs, "journal.fields": e.Journal.Fields,
	} {
		for _, k := range list.Keys {
			checkEgressTexts(t, name+"."+k, list.Items[k]["ru"], list.Items[k]["en"])
		}
	}
	if want := []string{"verbatim", "url_parts", "header_parts", "uuid", "base64", "hex", "percent", "json", "wide"}; !slices.Equal(e.Redaction.Forms.Keys, want) {
		t.Errorf("redaction.forms %v, want %v", e.Redaction.Forms.Keys, want)
	}
	if want := []string{"hmac-sha256", "hmac-sha1", "hmac-sha512", VerifyEqual}; !slices.Equal(e.Verify.Algs.Keys, want) {
		t.Errorf("verify.algs %v, want %v", e.Verify.Algs.Keys, want)
	}
	if want := []string{"hex", "base64"}; !slices.Equal(e.Verify.MACEncodings, want) {
		t.Errorf("verify.mac_encodings %v, want %v with the default first", e.Verify.MACEncodings, want)
	}
	if want := []string{"hour", "host", "port", "kind", "result", "conns", "up", "down", "with_secret"}; !slices.Equal(e.Journal.Fields.Keys, want) {
		t.Errorf("journal.fields %v, want %v", e.Journal.Fields.Keys, want)
	}
	if !slices.Equal(e.Journal.Kinds, []string{"proxy", "fetch"}) || e.Journal.OK == "" || e.Journal.Other == "" || strings.Contains(e.Journal.Other, ".") {
		t.Errorf("journal: kinds %v, ok %q, other %q, which must not read as a host", e.Journal.Kinds, e.Journal.OK, e.Journal.Other)
	}
}
