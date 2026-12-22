package manifest

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func mustParse(t testing.TB, b []byte) *Manifest {
	t.Helper()
	m, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// refusal is the *Error Parse refuses b with.
func refusal(t testing.TB, b []byte) *Error {
	t.Helper()
	m, err := Parse(b)
	var e *Error
	if m != nil || !errors.As(err, &e) {
		t.Fatalf("%.200s: %v, want a refusal", b, err)
	}
	return e
}

// What a manifest says is what the panel reads: one value of each kind, by its field.
func TestParseReads(t *testing.T) {
	m := mustParse(t, readFixture(t, "valid/full.json"))
	engines, err := m.Engines()
	for name, got := range map[string][2]any{
		"ref":          {m.Ref, "acme/everything"},
		"version":      {m.Version, "1.4.0-rc.1+build.7"},
		"name":         {m.Name["ru"], "Всё сразу"},
		"publisher":    {m.Publisher.NS, "acme"},
		"engines":      {fmt.Sprintf("%s (%v)", engines, err), "3.0 (<nil>)"},
		"features":     {m.Requires.Features, []string{"inbox.batch", "ui.bundle"}},
		"mem_mb":       {m.Runtime.MemMB, 256},
		"cpus":         {m.Runtime.CPUs, 0.5},
		"window":       {m.Contacts.WindowDays, 365},
		"limit":        {m.Permissions[0].Limits["rps"], Limit{N: 10}},
		"size limit":   {m.Permissions[1].Limits["egress"], Limit{Size: "1.5GiB"}},
		"refs":         {m.Permissions[2].Refs, []string{"other/rewards", "third/party"}},
		"ports":        {m.Egress[1].Ports, []int{465, 8443}},
		"secret hosts": {m.Secrets["header"].Hosts, []Value{{Const: "api.acme.dev"}, {Setting: "crm_host"}}},
		"inject":       {*m.Secrets["header"].Inject, Inject{Header: "Authorization", Format: "Bearer {}"}},
		"sigv4":        {m.Secrets["sigv4"].Inject.SigV4.Region, Value{Setting: "region"}},
		"delivery":     {m.Secrets["value"].Delivery, DeliveryValue},
		"minimum":      {*m.Settings.Properties["bonus_days"].Minimum, 1.0},
		"default":      {m.Settings.Properties["bonus_days"].Default, json.Number("7")},
		"items":        {m.Settings.Properties["menu_hosts"].Items.Format, FormatHost},
		"nested":       {m.Settings.Properties["quiet"].Required, []string{"from"}},
		"class":        {m.Contributes.Events.Publish[0].Schema.Properties["note"].Class, "pii"},
		"address":      {m.Contributes.Notify.Channels[1].Address, Address{Identity: "discord"}},
		"images":       {m.Contributes.Node.Protocol.Images["arm64"].Image, "ghcr.io/acme/proto"},
	} {
		if !reflect.DeepEqual(got[0], got[1]) {
			t.Errorf("%s: %#v, want %#v", name, got[0], got[1])
		}
	}
}

// Every default of the schema is written out, so nobody who reads a Manifest repeats one.
func TestParseFillsDefaults(t *testing.T) {
	doc := decodeTree(t, readFixture(t, "valid/full.json")).(map[string]any)
	delete(doc, "contacts")
	runtime := doc["runtime"].(map[string]any)
	delete(runtime, "mem_mb")
	delete(runtime, "cpus")
	secret := doc["secrets"].(map[string]any)["header"].(map[string]any)
	delete(secret, "delivery")
	delete(secret["inject"].(map[string]any), "format")
	m := mustParse(t, encode(t, doc))
	if m.Contacts.WindowDays != 30 || m.Runtime.MemMB != 128 || m.Runtime.CPUs != 0.25 {
		t.Errorf("contacts %+v, runtime %+v", m.Contacts, m.Runtime)
	}
	if s := m.Secrets["header"]; s.Delivery != DeliveryRef || s.Inject.Format != "{}" {
		t.Errorf("secret %+v, inject %+v", s, s.Inject)
	}
	if s := m.Secrets["query"]; s.Inject.Format != "" {
		t.Errorf("a format %q beside query", s.Inject.Format)
	}
	form := m.Settings.Properties
	if !slices.Equal(m.Egress[0].Ports, []int{443}) || !slices.Equal(form["status_url"].EgressPorts, []int{443}) ||
		!slices.Equal(form["crm_host"].EgressPorts, []int{443, 8443}) || form["menu_hosts"].EgressPorts != nil {
		t.Errorf("ports: egress %v, status_url %v, crm_host %v, menu_hosts %v", m.Egress[0].Ports, form["status_url"].EgressPorts,
			form["crm_host"].EgressPorts, form["menu_hosts"].EgressPorts)
	}
	m.Egress[0].Ports[0] = 1
	if again := mustParse(t, encode(t, doc)); again.Egress[0].Ports[0] != 443 {
		t.Error("two manifests share the default ports")
	}
	external := mustParse(t, readFixture(t, "valid/local-external.json"))
	if external.Runtime != (Runtime{Type: RuntimeExternal}) {
		t.Errorf("an external runtime got a container's defaults: %+v", external.Runtime)
	}
}

// A number is read as the host reads it. encoding/json keeps five digits of an exponent and
// would read this 0 as 1: a container without a CPU limit, a bound the form does not show.
func TestParseReadsNumbersAsTheHostDoes(t *testing.T) {
	doc := decodeTree(t, readFixture(t, "valid/full.json")).(map[string]any)
	doc["settings"].(map[string]any)["properties"].(map[string]any)["bonus_days"].(map[string]any)["minimum"] = longZero
	if got := *mustParse(t, encode(t, doc)).Settings.Properties["bonus_days"].Minimum; got != 0 {
		t.Errorf("minimum: %v, want 0", got)
	}
	doc["runtime"].(map[string]any)["cpus"] = longZero
	if e := refusal(t, encode(t, doc)); e.Code != CodeInvalid || e.Pointer != "/runtime/cpus" {
		t.Errorf("cpus: %.200s, want a refusal at /runtime/cpus", e)
	}
}

// The panel finds the phase, the tier and the danger of a contribution by its path: each one a
// manifest makes is there, and one it switches off is not.
func TestParseNamesTheContributions(t *testing.T) {
	m := mustParse(t, readFixture(t, "valid/full.json"))
	if !slices.Equal(m.Contributes.Paths, contributionPaths) {
		t.Errorf("full.json makes %v, want every one of %v", m.Contributes.Paths, contributionPaths)
	}
	if got := mustParse(t, readFixture(t, "valid/wasm.json")).Contributes.Paths; got != nil {
		t.Errorf("a manifest without contributes makes %v", got)
	}
	doc := decodeTree(t, readFixture(t, "valid/full.json")).(map[string]any)
	doc["contributes"] = decodeTree(t, []byte(`{
		"events": {"subscribe": [], "publish": []},
		"bot": {"optional": true, "holder": false, "callbacks": false, "input": {}, "links": ["acme.dev"], "commands": []},
		"routes": [], "jobs": [{"id": "a", "every": "1d"}], "hooks": [], "transform": {"policy": false}, "node": {"data": true}}`))
	got := mustParse(t, encode(t, doc)).Contributes.Paths
	if want := []string{"bot.input", "bot.links", "jobs", "node.data"}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// A contribution of a newer panel that the addon does without is named, and nothing of it is read.
func TestParseTakesOutUnsupportedContributions(t *testing.T) {
	doc := decodeTree(t, readFixture(t, "valid/full.json")).(map[string]any)
	contributes := doc["contributes"].(map[string]any)
	contributes["widgets"] = map[string]any{"optional": true, "Anything": []any{number(1), nil}}
	contributes["alerts2"] = map[string]any{"optional": true}
	m := mustParse(t, encode(t, doc))
	if want := []string{"alerts2", "widgets"}; !slices.Equal(m.Contributes.Unsupported, want) {
		t.Errorf("unsupported %v, want %v", m.Contributes.Unsupported, want)
	}
	if len(m.Contributes.Paths) != len(contributionPaths) {
		t.Errorf("paths %v", m.Contributes.Paths)
	}
}

// The checks go in the order of §3.4, whatever else is wrong: the file, manifest, the addon
// API, the keys of contributes, the schema, the rules.
func TestParseOrder(t *testing.T) {
	newer := fmt.Sprintf(`"engines": {"addon-api": ">=%d.%d <4", "new_field": 1}`, protocol, apiMinor+1)
	for _, tc := range []struct{ name, doc, code, pointer string }{
		{"a repeated key before manifest", `{"manifest": 4, "x": 1, "x": 2}`, CodeInvalid, "/x"},
		{"manifest before engines", `{"manifest": 4, ` + newer + `}`, CodeInvalid, "/manifest"},
		{"no manifest", `{` + newer + `}`, CodeInvalid, "/manifest"},
		{"manifest with a fraction", `{"manifest": 3.0, ` + newer + `}`, CodeInvalid, "/manifest"},
		{"no engines", `{"manifest": 3}`, CodeInvalid, "/engines"},
		{"engines of another type", `{"manifest": 3, "engines": []}`, CodeInvalid, "/engines"},
		{"no addon-api", `{"manifest": 3, "engines": {"new_field": 1}}`, CodeInvalid, "/engines/addon-api"},
		{"addon-api of another type", `{"manifest": 3, "engines": {"addon-api": 3}}`, CodeInvalid, "/engines/addon-api"},
		{"an upper bound no panel takes, before the lower one", fmt.Sprintf(`{"manifest": 3, "engines": {"addon-api": ">=%d.%d <3.99"}}`, protocol, apiMinor+1), CodeInvalid, "/engines/addon-api"},
		{"a newer panel before unknown fields", `{"manifest": 3, "Ref": 1, "contributes": {"widgets": 1}, ` + newer + `}`, CodePanelOutdated, "/engines/addon-api"},
		{"an unknown contribution before the schema", `{"manifest": 3, "Ref": 1, "engines": {"addon-api": ">=3.0"}, "contributes": {"widgets": {}}}`, CodePanelOutdated, "/contributes/widgets"},
		{"the schema after an optional contribution", `{"manifest": 3, "Ref": 1, "engines": {"addon-api": ">=3.0"}, "contributes": {"widgets": {"optional": true}}}`, CodeInvalid, "/Ref"},
		{"contributes of another type is the schema's", `{"manifest": 3, "engines": {"addon-api": ">=3.0"}, "contributes": [], "ref": "local/a1"}`, CodeInvalid, "/version"},
		{"not an object", `[]`, CodeInvalid, ""},
		{"null", `null`, CodeInvalid, ""},
	} {
		if e := refusal(t, []byte(tc.doc)); e.Code != tc.code || e.Pointer != tc.pointer {
			t.Errorf("%s: %s at %q (%s), want %s at %q", tc.name, e.Code, e.Pointer, e.Reason, tc.code, tc.pointer)
		}
	}
}

// What the panel lacks is named: errors.yaml puts it into the text of panel_outdated.
func TestParseNamesWhatThePanelLacks(t *testing.T) {
	newer := fmt.Sprintf(`{"manifest": 3, "engines": {"addon-api": ">=%d.%d <4"}}`, protocol, apiMinor+4)
	if e := refusal(t, []byte(newer)); e.Feature != fmt.Sprintf("addon-api %d.%d", protocol, apiMinor+4) {
		t.Errorf("%+v", e)
	}
	if e := refusal(t, []byte(`{"manifest": 3, "engines": {"addon-api": ">=3.0"}, "contributes": {"widgets": {}}}`)); e.Feature != "contributes.widgets" {
		t.Errorf("%+v", e)
	}
	if e := refusal(t, []byte(`{"manifest": 4}`)); e.Feature != "" {
		t.Errorf("%+v names a feature", e)
	}
}

// A manifest without publisher goes unsigned, which only local/<name> does.
func TestParseUnsigned(t *testing.T) {
	doc := decodeTree(t, readFixture(t, "valid/local-external.json")).(map[string]any)
	if m := mustParse(t, encode(t, doc)); m.Publisher != nil {
		t.Errorf("publisher %+v", m.Publisher)
	}
	for _, ref := range []string{"acme/my-bot", "getmikan/telegram", "locals/my-bot"} {
		doc["ref"] = ref
		if e := refusal(t, encode(t, doc)); e.Code != CodeSignature || e.Pointer != "/publisher" {
			t.Errorf("%s: %+v, want %s", ref, e, CodeSignature)
		}
	}
}

func TestParseSize(t *testing.T) {
	doc := readFixture(t, "valid/local-external.json")
	doc = append(doc, bytes.Repeat([]byte(" "), MaxBytes-len(doc))...)
	mustParse(t, doc)
	if e := refusal(t, append(doc, ' ')); e.Code != CodeInvalid || e.Pointer != "" {
		t.Errorf("%d bytes: %+v", MaxBytes+1, e)
	}
}

// strictCase is a case of strict-json.json, the strict JSON the panel and the host share.
type strictCase struct {
	Name    string  `json:"name"`
	Target  string  `json:"target"`
	Max     int     `json:"max"`
	Doc     *string `json:"doc"`
	DocHex  string  `json:"doc_hex"`
	Error   bool    `json:"error"`
	Pointer *string `json:"pointer"`
}

func readStrictCases(t testing.TB) []strictCase {
	t.Helper()
	raw, err := os.ReadFile("../../../testdata/addons-v3/strict-json.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []strictCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) == 0 {
		t.Fatalf("strict-json.json: %d cases (%v)", len(table.Cases), err)
	}
	return table.Cases
}

func (c strictCase) bytes(t testing.TB) []byte {
	t.Helper()
	if c.Doc != nil {
		return []byte(*c.Doc)
	}
	b, err := hex.DecodeString(c.DocHex)
	if err != nil {
		t.Fatalf("%s: %v", c.Name, err)
	}
	return b
}

// The strict JSON of a manifest is that of every signed document: what the shared table
// refuses for its syntax, Parse refuses at the same place, and refuses deep inside a manifest
// too; what it takes, Parse refuses for no syntax, but for the version it lacks.
func TestParseStrictJSONVectors(t *testing.T) {
	for _, c := range readStrictCases(t) {
		if c.Target != "any" || c.Max < MaxBytes {
			continue // the types of another document, and limits of a few bytes
		}
		e := refusal(t, c.bytes(t))
		if c.Error && (e.Code != CodeInvalid || e.Pointer != *c.Pointer) {
			t.Errorf("%s: %s at %q, want %s at %q", c.Name, e.Code, e.Pointer, CodeInvalid, *c.Pointer)
		}
		if !c.Error && e.Pointer != "" && e.Pointer != "/manifest" {
			t.Errorf("%s: refused at %q (%s), not for its version", c.Name, e.Pointer, e.Reason)
		}
		if strings.Contains(c.Name, "levels") || strings.TrimSpace(string(c.bytes(t))) == "" {
			continue // a value inside a file nests deeper, and an array may hold none
		}
		e = refusal(t, slices.Concat([]byte(`{"settings": {"properties": {"x": {"default": [`), c.bytes(t), []byte(`]}}}}`)))
		if syntax := e.Pointer != "/manifest"; syntax != c.Error {
			t.Errorf("%s inside a manifest: refused at %q (%s), want a fault of its syntax: %t", c.Name, e.Pointer, e.Reason, c.Error)
		}
	}
}

// The form is drawn in the author's order, which only the bytes of the file keep.
func TestParseKeepsTheFormAsWritten(t *testing.T) {
	doc := readFixture(t, "valid/full.json")
	m := mustParse(t, doc)
	if !bytes.Contains(doc, m.Settings.Raw) || !bytes.HasPrefix(m.Settings.Raw, []byte("{")) {
		t.Fatalf("not the bytes of settings: %.80s…", m.Settings.Raw)
	}
	first, second := bytes.Index(m.Settings.Raw, []byte(`"bonus_days"`)), bytes.Index(m.Settings.Raw, []byte(`"account_sid"`))
	if first < 0 || second < first {
		t.Error("the fields lost the order of the file")
	}
	var raw, typed any
	if err := json.Unmarshal(m.Settings.Raw, &raw); err != nil {
		t.Fatal(err)
	}
	for _, f := range m.Settings.All() {
		f.EgressPorts = nil // a default Parse fills in
	}
	m.Settings.Properties["crm_host"].EgressPorts = []int{443, 8443}
	if err := json.Unmarshal(encode(t, m.Settings), &typed); err != nil {
		t.Fatal(err)
	}
	dropFalse(raw)
	if !reflect.DeepEqual(raw, typed) {
		t.Errorf("the form written again:\n%v\nin the file:\n%v", typed, raw)
	}
}

// dropFalse takes the extensions set to false out: the types leave them out too.
func dropFalse(v any) {
	switch v := v.(type) {
	case map[string]any:
		for name, value := range v {
			if strings.HasPrefix(name, "x-mikan-") && value == false {
				delete(v, name)
			}
			dropFalse(value)
		}
	case []any:
		for _, item := range v {
			dropFalse(item)
		}
	}
}

// A manifest written again reads the same: no type of the package drops a part of it.
func TestManifestRoundTrip(t *testing.T) {
	for _, name := range []string{"full", "referrals", "local-external", "wasm"} {
		checkRoundTrip(t, mustParse(t, readFixture(t, "valid/"+name+".json")))
	}
}

func checkRoundTrip(t testing.TB, m *Manifest) {
	t.Helper()
	written := encode(t, m)
	if len(written) > MaxBytes {
		return // the defaults written out made it too long to read
	}
	again, err := Parse(written)
	if err != nil {
		t.Fatalf("%s: %v", written, err)
	}
	if got := encode(t, again); !bytes.Equal(got, written) {
		t.Fatalf("read again:\n%s\nwritten:\n%s", got, written)
	}
}

// Keys come from the file: a refusal quotes them, so a line break cannot forge a log line,
// and cuts them, so a key as long as the file does not go into a log or a table.
func TestErrorText(t *testing.T) {
	doc := `{"manifest": 3, "engines": {"addon-api": ">=3.0"}, "a\nlevel=ERROR \u202e": 1}`
	e := refusal(t, []byte(doc))
	if e.Pointer != "/a\nlevel=ERROR \u202e" || strings.ContainsAny(e.Error(), "\n\u202e") {
		t.Errorf("%q: %s", e.Pointer, e)
	}
	long := strings.Repeat("я", 5000)
	e = refusal(t, []byte(`{"manifest": 3, "engines": {"addon-api": ">=3.0"}, "`+long+`": 1}`))
	if len(e.Pointer) > textMax+len(textCut) || !strings.HasSuffix(e.Pointer, textCut) || !utf8.ValidString(e.Pointer) {
		t.Errorf("a key of %d bytes gives a pointer of %d: %.40s…", len(long), len(e.Pointer), e.Pointer)
	}
	e = refusal(t, []byte(`{"`+long+`": 1, "`+long+`": 1}`))
	if len(e.Error()) > 4*textMax {
		t.Errorf("an error of %d bytes", len(e.Error()))
	}
	// The reason has the key as well when it repeats in another case.
	e = refusal(t, []byte(`{"a`+long+`": 1, "A`+long+`": 1}`))
	if len(e.Reason) > textMax+len(textCut) || !strings.HasSuffix(e.Reason, textCut) {
		t.Errorf("a reason of %d bytes: %.80s…", len(e.Reason), e.Reason)
	}
}

// A text is measured in characters, not in bytes.
func TestTextOfTheLongestLength(t *testing.T) {
	const longest = 2000 // maxLength of a text of i18n
	doc := decodeTree(t, readFixture(t, "valid/full.json")).(map[string]any)
	description := doc["description"].(map[string]any)
	description["ru"] = strings.Repeat("я", longest)
	mustParse(t, encode(t, doc))
	description["ru"] = strings.Repeat("я", longest+1)
	if e := refusal(t, encode(t, doc)); e.Pointer != "/description/ru" {
		t.Errorf("%+v", e)
	}
}

// A minus zero is an integer to JSON Schema and none to every reader of a signed document
// (trust.yaml, strict_json), so no vector of the schema has it.
func TestIntegerOfMinusZero(t *testing.T) {
	doc := decodeTree(t, readFixture(t, "valid/full.json")).(map[string]any)
	doc["settings"].(map[string]any)["properties"].(map[string]any)["contact"].(map[string]any)["maxLength"] = json.Number("-0")
	if e := refusal(t, encode(t, doc)); e.Pointer != "/settings/properties/contact/maxLength" {
		t.Errorf("%+v", e)
	}
}
